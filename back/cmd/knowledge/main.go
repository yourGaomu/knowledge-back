package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/healthcheck"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
	"myai-knowledge/internal/logfactory"
	"myai-knowledge/internal/mcpserver"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
	"myai-knowledge/internal/multipartstore"
	"myai-knowledge/internal/opensearch"
	"myai-knowledge/internal/postgresdb"
	"myai-knowledge/internal/registry"
	"myai-knowledge/internal/retrieval"
	"myai-knowledge/internal/urlimport"
	parserv1 "myai-knowledge/parser/v1"
)

func main() {
	if err := start(); err != nil {
		// 1. 日志无法初始化时，终端也只输出安全提示。
		fmt.Fprintln(os.Stderr, "知识服务启动失败，请检查 log/log.txt 和日志目录")
		os.Exit(1)
	}
}

func start() error {
	// 1. 服务启动前初始化唯一的 Go 日志写入方。
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	factory, err := logfactory.Open(dir)
	if err != nil {
		return err
	}
	defer factory.Close()
	logger := factory.Logger("knowledge")
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	// 2. 只记录经过脱敏的启动或停止原因。
	if err := run(ctx, factory); err != nil {
		logger.Error("知识服务停止", "event", "knowledge.service_stopped", "reason", err.Error())
		return err
	}
	return nil
}

func run(ctx context.Context, factory *logfactory.Factory) error {
	// 1. 校验开发网络配置与独立凭证。
	required := []string{"KNOWLEDGE_DATABASE_URL", "KNOWLEDGE_REDIS_ADDR", "KNOWLEDGE_REDIS_DB", "KNOWLEDGE_S3_ENDPOINT", "KNOWLEDGE_S3_BUCKET",
		"KNOWLEDGE_S3_ACCESS_KEY", "KNOWLEDGE_S3_SECRET_KEY", "KNOWLEDGE_TEST_TOKEN", "KNOWLEDGE_PARSER_TOKEN"}
	for _, key := range required {
		if os.Getenv(key) == "" {
			return fmt.Errorf("缺少配置 %s", key)
		}
	}
	tokenPattern := regexp.MustCompile(`^[a-zA-Z0-9]{32,256}$`)
	apiToken := os.Getenv("KNOWLEDGE_TEST_TOKEN")
	parserToken := os.Getenv("KNOWLEDGE_PARSER_TOKEN")
	if !tokenPattern.MatchString(apiToken) || !tokenPattern.MatchString(parserToken) || apiToken == parserToken {
		return errors.New("请配置两个不同的令牌，每个包含 32 至 256 个 ASCII 字母或数字")
	}
	parserAddr := getEnv("KNOWLEDGE_PARSER_ADDR", "127.0.0.1:50051")
	listenAddr := getEnv("KNOWLEDGE_HTTP_ADDR", "127.0.0.1:8091")
	if !isLoopback(parserAddr) || !isLoopback(listenAddr) {
		return errors.New("当前开发 API 与解析器仅允许回环地址")
	}
	scopePattern := regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	spaceID := getEnv("KNOWLEDGE_SPACE_ID", "dev-space")
	libraryID := getEnv("KNOWLEDGE_BASE_ID", "dev-library")
	if !scopePattern.MatchString(spaceID) || !scopePattern.MatchString(libraryID) {
		return errors.New("开发空间或知识库标识无效")
	}
	redisDB, err := strconv.Atoi(os.Getenv("KNOWLEDGE_REDIS_DB"))
	if err != nil || redisDB < 0 {
		return errors.New("KNOWLEDGE_REDIS_DB 无效")
	}
	redisTLS, err := strconv.ParseBool(getEnv("KNOWLEDGE_REDIS_TLS", "false"))
	if err != nil {
		return errors.New("KNOWLEDGE_REDIS_TLS 无效")
	}
	var redisTLSConfig *tls.Config
	if redisTLS {
		redisTLSConfig, err = newRedisTLSConfig(os.Getenv("KNOWLEDGE_REDIS_ADDR"), os.Getenv("KNOWLEDGE_REDIS_SERVER_NAME"))
		if err != nil {
			return err
		}
	} else if strings.TrimSpace(os.Getenv("KNOWLEDGE_REDIS_SERVER_NAME")) != "" {
		return errors.New("配置 KNOWLEDGE_REDIS_SERVER_NAME 前必须启用 KNOWLEDGE_REDIS_TLS")
	}
	s3TLS, err := strconv.ParseBool(getEnv("KNOWLEDGE_S3_TLS", "true"))
	if err != nil {
		return errors.New("KNOWLEDGE_S3_TLS 无效")
	}
	bootstrapEmail := os.Getenv("KNOWLEDGE_BOOTSTRAP_ADMIN_EMAIL")
	bootstrapPassword := os.Getenv("KNOWLEDGE_BOOTSTRAP_ADMIN_PASSWORD")
	if (bootstrapEmail == "") != (bootstrapPassword == "") {
		return errors.New("初始化管理员的邮箱与密码必须同时配置")
	}
	embeddingProfile, embeddingBinding, embeddingKey, embeddingConfigured, err := embeddingSettingsFromEnv()
	if err != nil {
		return err
	}
	credentialVault, err := credentialVaultFromEnv()
	if err != nil {
		return err
	}
	if credentialVault != nil {
		defer credentialVault.Close()
	}
	vectorProfileHash := ""
	if embeddingConfigured {
		vectorProfileHash, err = embeddingProfile.Hash()
		if err != nil {
			return errors.New("向量 Profile 配置无效")
		}
	}

	// 2. 使用共享的 GORM 连接池执行迁移并组装治理用例。
	startup, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	database, pool, err := postgresdb.Open(startup, os.Getenv("KNOWLEDGE_DATABASE_URL"))
	if err != nil {
		return safeStartupError("连接 PostgreSQL", err)
	}
	defer pool.Close()
	repository := ingest.Postgres{DB: database}
	if err := repository.Migrate(startup); err != nil {
		return safeStartupError("初始化入库表", err)
	}
	governanceStore := pgstore.Store{DB: database}
	if err := governanceStore.Migrate(startup); err != nil {
		return safeStartupError("执行治理数据库迁移", err)
	}
	perKBVectorConfigured := credentialVault != nil && strings.TrimSpace(os.Getenv("KNOWLEDGE_OPENSEARCH_URL")) != ""
	if err := governanceStore.RequireVectorProfile(startup, vectorProfileHash, perKBVectorConfigured); err != nil {
		return safeStartupError("核对知识库向量 Profile 与部署配置", err)
	}
	graphModelTimeout, err := graphModelTimeoutFromEnv()
	if err != nil {
		return err
	}
	governanceService, err := governance.NewServiceWithGraphTimeout(governanceStore, vectorProfileHash, credentialVault, graphModelTimeout)
	if err != nil {
		return safeStartupError("初始化治理服务", err)
	}
	if bootstrapEmail != "" {
		if err := governanceService.Bootstrap(startup, bootstrapEmail, bootstrapPassword); err != nil {
			return safeStartupError("初始化首位平台管理员（请检查邮箱与密码策略）", err)
		}
	}
	var embeddingProvider modelprovider.EmbeddingProvider
	if embeddingConfigured {
		modelRuntime, runtimeErr := modelruntime.New(embeddingGate{key: embeddingKey, endpointID: embeddingBinding.EndpointID, credentialID: embeddingBinding.CredentialID})
		if runtimeErr != nil {
			return safeStartupError("初始化嵌入模型出站边界", runtimeErr)
		}
		if err := modelRuntime.Preflight(startup, embeddingBinding, modelruntime.Embed); err != nil {
			return safeStartupError("校验 Embedding 出站授权和目标地址", err)
		}
		embeddingProvider, err = modelRuntime.Embedding(startup, embeddingBinding)
		if err != nil {
			return safeStartupError("初始化嵌入模型适配器", err)
		}
	}
	routes := httpserver.New(factory.Logger("http"))

	// 3. 组装固定开发入库链路并注册在独立路径前缀。
	client, err := minio.New(os.Getenv("KNOWLEDGE_S3_ENDPOINT"), &minio.Options{
		Creds:  credentials.NewStaticV4(os.Getenv("KNOWLEDGE_S3_ACCESS_KEY"), os.Getenv("KNOWLEDGE_S3_SECRET_KEY"), ""),
		Secure: s3TLS, Region: os.Getenv("KNOWLEDGE_S3_REGION"),
	})
	if err != nil {
		return safeStartupError("配置对象存储", err)
	}
	objects := ingest.S3{Client: client, Bucket: os.Getenv("KNOWLEDGE_S3_BUCKET")}
	// 3.1 先装配常驻 gRPC 和可选 OpenSandbox 策略，数据库配置只保存当前选择，不保存密钥。
	connection, err := grpc.NewClient(parserAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return safeStartupError("配置解析服务", err)
	}
	defer connection.Close()
	grpcParser := ingest.GRPCParser{Client: parserv1.NewParserClient(connection), Token: parserToken}
	sandboxConfig, sandboxConfigured, err := ingest.OpenSandboxConfigFromEnv()
	if err != nil {
		return safeStartupError("读取 OpenSandbox 配置", err)
	}
	var sandboxParser *ingest.OpenSandboxParser
	if sandboxConfigured {
		sandboxParser, err = ingest.NewOpenSandboxParser(sandboxConfig)
		if err != nil {
			return safeStartupError("配置 OpenSandbox 解析策略", err)
		}
	}
	parserRouter, err := ingest.NewParserRouter(grpcParser, sandboxParser)
	if err != nil {
		return safeStartupError("注册解析策略", err)
	}
	parserController, err := ingest.NewParserController(governanceStore, parserRouter)
	if err != nil {
		return safeStartupError("初始化解析策略控制器", err)
	}
	var sandboxHealthProbe *healthcheck.BackgroundProbe
	if sandboxParser != nil {
		// 3.1.1 低频验证真实沙盒解析往返；管理健康接口只读该探针快照。
		sandboxHealthProbe, err = healthcheck.NewBackgroundProbe("parser_heavy", 5*time.Minute, 45*time.Second,
			func(ctx context.Context) (string, error) { return "", sandboxParser.Check(ctx) }, factory.Logger("health.parser_heavy"))
		if err != nil {
			return safeStartupError("初始化独立解析健康探针", err)
		}
	}
	fileMiB, err := readMiBLimit("KNOWLEDGE_MAX_FILE_MIB", 64, 128)
	if err != nil {
		return err
	}
	htmlMiB, err := readMiBLimit("KNOWLEDGE_URL_HTML_MIB", 4, 16)
	if err != nil {
		return err
	}
	documents := &governance.DocumentService{Auth: governanceService, Objects: objects, PDFRenderer: parserController,
		MaxFileBytes: fileMiB << 20, URLHTMLBytes: htmlMiB << 20,
		Multipart: multipartstore.S3{Client: client, Bucket: objects.Bucket}, URLFetcher: urlimport.New(fileMiB<<20, htmlMiB<<20)}
	// 3.1 正式发布和检索共用同一个经过校验的索引实例；未配置时两项能力均关闭。
	var reports []func() []registry.Report
	sink, reportBM25, err := configurePublisher(ctx)
	if err != nil {
		return err
	}
	var publisher *governance.PublicationWorker
	var cleanup *governance.WithdrawalCleanupWorker
	var chunkProjector *governance.ChunkProjectionWorker
	var metadataProjector *governance.DocumentMetadataProjectionWorker
	var embeddingWorker *governance.EmbeddingBackfillWorker
	var deletionWorker *governance.DocumentDeletionWorker
	var search *governance.SearchService
	var searchMetrics *searchLatencyRecorder
	var mcpRuntime *mcpserver.Runtime
	var vectorIndex opensearch.VectorChannel
	var vectorSearch governance.VectorSearchIndex
	var vectorFactories *registry.Registry[opensearch.VectorConfig, opensearch.VectorChannel]
	if embeddingConfigured && sink == nil {
		return errors.New("配置向量 Embedding 前，必须先配置正式 OpenSearch BM25 发布索引")
	}
	if sink != nil && (embeddingConfigured || governanceService.SpaceModelsEnabled()) {
		vectorFactories, err = opensearch.NewVectorRegistry()
		if err != nil {
			return safeStartupError("注册向量索引工厂", err)
		}
		reports = append(reports, vectorFactories.Reports)
	}
	if embeddingConfigured {
		vectorIndex, err = configureVector(ctx, vectorFactories, embeddingProfile, embeddingProvider)
		if err != nil {
			return safeStartupError("连接并校验 OpenSearch 向量索引", err)
		}
		vectorSearch = retrieval.VectorRetriever{Index: vectorIndex, Embedder: embeddingProvider, Profile: embeddingProfile}
	}
	if sink != nil {
		documents.MetadataFilteringEnabled = true
		strategies, err := retrieval.NewFusionRegistry()
		if err != nil {
			return safeStartupError("注册检索排序策略", err)
		}
		fusion, err := strategies.Build(ctx, retrieval.RRFV1, struct{}{})
		if err != nil {
			return safeStartupError("装配检索排序策略", err)
		}
		reports = append(reports, reportBM25, strategies.Reports)
		documents.RestoreTarget = sink.Destination()
		publisher = &governance.PublicationWorker{Auth: governanceService, Index: sink, Vector: vectorIndex, Logger: factory.Logger("publication.worker")}
		cleanup = &governance.WithdrawalCleanupWorker{Auth: governanceService, Index: sink, Vector: vectorIndex, Logger: factory.Logger("withdrawal.cleanup")}
		chunkProjector = &governance.ChunkProjectionWorker{Auth: governanceService, Index: sink, Vector: vectorIndex, Logger: factory.Logger("chunk.projection")}
		var vectorMetadata governance.VectorMetadataProjectionIndex
		if vectorIndex != nil {
			var ok bool
			vectorMetadata, ok = vectorIndex.(governance.VectorMetadataProjectionIndex)
			if !ok {
				return errors.New("向量索引未实现文档元数据投影接口")
			}
		}
		metadataProjector = &governance.DocumentMetadataProjectionWorker{Auth: governanceService, Index: sink, Vector: vectorMetadata, Logger: factory.Logger("document.metadata_projection")}
		search = &governance.SearchService{Auth: governanceService, Index: sink, Vector: vectorSearch, Fusion: fusion}
		searchMetrics = newSearchLatencyRecorder(governanceStore, factory.Logger("health.metrics"))
		search.ObserveSuccess = searchMetrics.Observe
		if governanceService.SpaceModelsEnabled() {
			// 1. 每库检索工厂只打开已生效的物理目标。模型授权与密钥均从请求时的治理快照读取。
			connection, err := opensearchConnection()
			if err != nil {
				return err
			}
			vectorIndexes, err := opensearch.NewShadowVectorIndexes(connection, vectorFactories)
			if err != nil {
				return safeStartupError("初始化知识库向量索引工厂", err)
			}
			search.VectorFactory = retrieval.BoundVectorSearch{Indexes: vectorIndexes}
			publisher.VectorFactory = vectorIndexes
			documents.VectorFactory = vectorIndexes
			cleanup.VectorFactory = vectorIndexes
			chunkProjector.VectorFactory = vectorIndexes
			metadataProjector.VectorFactory = vectorIndexes
			embeddingWorker, err = governance.NewEmbeddingBackfillWorker(governanceService, vectorIndexes, factory.Logger("embedding.rebuild"))
			if err != nil {
				return safeStartupError("初始化知识库向量重建", err)
			}
			documents.EmbeddingRebuildEnabled = true
			search.Reranker, err = retrieval.NewSearchRerankEngine()
			if err != nil {
				return safeStartupError("初始化知识库重排策略", err)
			}
		}
		if vectorIndex != nil {
			documents.VectorRestoreTarget = vectorIndex.Destination()
			documents.VectorProfileHash = vectorIndex.ProfileHash()
		}
		mcpRuntime, err = mcpserver.New(governanceService, documents, search, factory.Logger("mcp"))
		if err != nil {
			return safeStartupError("初始化只读 MCP 服务", err)
		}
	}
	deletionWorker = &governance.DocumentDeletionWorker{Auth: governanceService, Objects: documents.Objects, Logger: factory.Logger("documents.deletion")}
	graphWorker, neo4jCheck, graphReports, err := configureGraphProjection(ctx, governanceService, publisher != nil, factory.Logger("graph.worker"))
	if err != nil {
		return err
	}
	if graphWorker != nil {
		documents.GraphProjectionEnabled = true
		reports = append(reports, graphReports)
	}
	graphRead, graphReadReports, err := configureGraphRead(ctx, search)
	if err != nil {
		return err
	}
	if graphRead != nil {
		search.Graph = graphRead
		reports = append(reports, graphReadReports)
		writeCheck := neo4jCheck
		neo4jCheck = func(ctx context.Context) (string, error) {
			if writeCheck != nil {
				if _, err := writeCheck(ctx); err != nil {
					return "", err
				}
			}
			return "", graphRead.Check(ctx)
		}
	}
	mcpTools := append([]string(nil), governance.MCPReadOnlyTools...)
	if graphRead != nil {
		mcpTools = append(mcpTools, governance.MCPToolQueryGraph)
	}
	redis := asynq.RedisClientOpt{Addr: os.Getenv("KNOWLEDGE_REDIS_ADDR"), DB: redisDB,
		Username: os.Getenv("KNOWLEDGE_REDIS_USER"), Password: os.Getenv("KNOWLEDGE_REDIS_PASSWORD"), TLSConfig: redisTLSConfig}
	queue := asynq.NewClient(redis)
	defer queue.Close()
	if err := queue.Ping(); err != nil {
		return safeStartupError("连接 Redis", err)
	}
	workerLogger := factory.Logger("ingest.worker")
	chunkers, err := ingest.NewChunkerRegistry()
	if err != nil {
		return safeStartupError("注册切片策略", err)
	}
	chunker, err := chunkers.Build(ctx, ingest.StructuredV1, struct{}{})
	if err != nil {
		return safeStartupError("装配切片策略", err)
	}
	reports = append(reports, chunkers.Reports)
	worker := ingest.Worker{Repo: repository, Objects: objects, Parser: grpcParser, Chunker: chunker, Logger: workerLogger}
	documentWorker := governance.DocumentWorker{Service: documents, Parser: grpcParser, Resolver: parserRouter, Chunker: chunker, Logger: factory.Logger("documents.worker")}
	queueNames := []string{"knowledge-ingest", governance.DocumentQueue}
	if publisher != nil || deletionWorker != nil {
		queueNames = append(queueNames, governance.PublicationQueue)
	}
	workerConcurrency := 2
	if graphWorker != nil {
		queueNames = append(queueNames, governance.GraphProjectionQueue)
		workerConcurrency++
	}
	// 3.2 健康观察使用独立短超时连接，不改变生产队列客户端的读写预算。
	healthRedis := redis
	healthRedis.DialTimeout = 2 * time.Second
	healthRedis.ReadTimeout = time.Second
	healthRedis.WriteTimeout = time.Second
	healthRedis.PoolSize = 2
	healthQueue := asynq.NewClient(healthRedis)
	defer healthQueue.Close()
	inspector := asynq.NewInspector(healthRedis)
	defer func() { _ = inspector.Close() }()
	workerReady := &atomic.Bool{}
	var openSearchCheck healthcheck.CheckFunc
	if sink != nil {
		openSearchCheck = func(ctx context.Context) (string, error) {
			if err := sink.Check(ctx); err != nil {
				return "", err
			}
			if vectorIndex != nil {
				if err := vectorIndex.Check(ctx); err != nil {
					return "", err
				}
			}
			return "", nil
		}
	}
	metricsLogger := factory.Logger("health.metrics")
	healthStatus := healthcheck.NewReporter(healthcheck.Dependencies{
		Metrics: func(ctx context.Context, at time.Time) (healthcheck.Metrics, error) {
			metrics, err := governanceStore.HealthMetrics(ctx, at, mcpRuntime != nil)
			if err != nil {
				metricsLogger.Warn("平台运行统计暂不可读", "event", "health.metrics_read_failed", "cause_type", fmt.Sprintf("%T", err))
			}
			return metrics, err
		},
		Postgres: func(ctx context.Context) (string, error) {
			sqlDB, err := database.DB()
			if err != nil {
				return "", err
			}
			return "", sqlDB.PingContext(ctx)
		},
		Redis: func(ctx context.Context) (string, error) {
			result := make(chan error, 1)
			go func() { result <- healthQueue.Ping() }()
			select {
			case err := <-result:
				return "", err
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
		ObjectStore: func(ctx context.Context) (string, error) {
			exists, err := client.BucketExists(ctx, objects.Bucket)
			if err != nil {
				return "", err
			}
			if !exists {
				return "", errors.New("对象存储 Bucket 不存在")
			}
			return "", nil
		},
		OpenSearch:  openSearchCheck,
		Neo4j:       neo4jCheck,
		ParserLight: func(ctx context.Context) (string, error) { return "", grpcParser.Check(ctx) },
		ParserHeavySnapshot: func() healthcheck.Component {
			if sandboxHealthProbe == nil {
				return healthcheck.Component{Name: "parser_heavy", Status: "unknown", Message: "未配置独立重型解析节点"}
			}
			return sandboxHealthProbe.Snapshot()
		},
		WorkerReady: workerReady.Load,
		Inspector:   inspector,
		QueueNames:  queueNames,
	})
	runtimeConfig := httpapi.RuntimeConfig{
		CredentialEncryptionConfigured: credentialVault != nil,
		Upload: httpapi.RuntimeUploadConfig{
			MaxFileBytes:         documents.FileLimit(),
			LegacyMaxFileBytes:   ingest.LegacyMaxFileBytes,
			Resumable:            documents.Multipart != nil,
			PartBytes:            governance.UploadPartBytes,
			ParallelParts:        governance.UploadParallel,
			SessionTTLHours:      int(governance.UploadSessionTTL.Hours()),
			MaxFilesPerBatch:     governance.BatchLimit,
			MaxConcurrentUploads: 2,
		},
		URLImport: httpapi.RuntimeURLImportConfig{
			Enabled:             documents.URLFetcher != nil,
			MaxFileBytes:        documents.FileLimit(),
			MaxHTMLBytes:        documents.URLHTMLBytes,
			MaxURLLength:        governance.MaxImportURLLength,
			FetchTimeoutSeconds: urlimport.FetchTimeoutSeconds,
			MaxRedirects:        urlimport.MaxRedirects,
			AllowedPorts:        []int{80, 443},
			SSRFProtection:      documents.URLFetcher != nil,
		},
		Parser: httpapi.RuntimeParserConfig{
			GRPCEnabled:           true,
			OpenSandboxConfigured: sandboxConfigured,
		},
		Search: httpapi.RuntimeSearchConfig{
			BM25Enabled:       sink != nil,
			BM25Index:         os.Getenv("KNOWLEDGE_OPENSEARCH_BM25_INDEX"),
			VectorEnabled:     vectorIndex != nil,
			VectorIndex:       os.Getenv("KNOWLEDGE_OPENSEARCH_VECTOR_INDEX"),
			VectorProfileHash: vectorProfileHash,
			GraphEnabled:      graphRead != nil,
		},
		MCP: httpapi.RuntimeMCPConfig{Configured: mcpRuntime != nil, EndpointURL: "/mcp", Tools: mcpTools,
			MaxRateLimitPerMinute: governance.MCPMaxRateLimit, MaxResponseTokens: governance.MCPMaxResponseTokens},
		ObjectStorage: httpapi.RuntimeObjectStorageConfig{
			Configured: true,
			TLS:        s3TLS,
			Bucket:     objects.Bucket,
			Region:     os.Getenv("KNOWLEDGE_S3_REGION"),
		},
		Queue: httpapi.RuntimeQueueConfig{
			Concurrency: workerConcurrency,
			Names:       queueNames,
		},
	}
	if sandboxConfigured {
		runtimeConfig.Parser.OpenSandboxProtocol = sandboxConfig.Protocol
		runtimeConfig.Parser.OpenSandboxImage = sandboxConfig.Image
		runtimeConfig.Parser.OpenSandboxTask = sandboxConfig.Task
		runtimeConfig.Parser.OpenSandboxTimeoutSeconds = int(sandboxConfig.Timeout.Seconds())
		runtimeConfig.Parser.OpenSandboxMemoryMB = sandboxConfig.MemoryMB
		runtimeConfig.Parser.OpenSandboxCPUCount = sandboxConfig.CPUCount
	}
	if vectorIndex != nil {
		runtimeConfig.Search.VectorIndex = strings.SplitN(vectorIndex.Destination(), ":", 2)[0]
	}
	if err := httpapi.RegisterWithHealth(routes, governanceService, getEnv("KNOWLEDGE_CONSOLE_ORIGIN", "http://127.0.0.1:5173"), factory.Logger("governance"), documents, search, runtimeConfig, healthStatus, parserController); err != nil {
		return err
	}
	if mcpRuntime != nil {
		routes.Any("/mcp", gin.WrapH(mcpRuntime.Handler()))
	}
	// 4. 发布默认关闭；仅运维明确指定且验证通过的物理索引才启用。
	queues := map[string]int{"knowledge-ingest": 1, governance.DocumentQueue: 1}
	if publisher != nil || deletionWorker != nil {
		queues[governance.PublicationQueue] = 1
	}
	tasks := asynq.NewServer(redis, asynq.Config{
		Concurrency: 2, Queues: queues, ShutdownTimeout: 30 * time.Second,
		Logger: queueLogger{factory.Logger("queue")}, ErrorHandler: asynq.ErrorHandlerFunc(func(ctx context.Context, task *asynq.Task, err error) {
			if task.Type() == governance.EmbeddingBackfillTask || task.Type() == governance.EmbeddingActivationTask {
				return
			}
			if task.Type() == governance.PublicationTask || task.Type() == governance.WithdrawalCleanupTask || task.Type() == governance.ChunkProjectionTask || task.Type() == governance.DocumentMetadataProjectionTask || task.Type() == governance.DocumentDeletionTask {
				factory.Logger("publication.queue").Warn("发布队列任务未完成", "event", "publication.queue_failed", "cause_type", fmt.Sprintf("%T", err))
				return
			}
			if task.Type() == governance.DocumentTask {
				documentWorker.LogError(ctx, task, err)
				return
			}
			worker.LogError(ctx, task, err)
		}),
	})
	mux := asynq.NewServeMux()
	mux.HandleFunc(ingest.TaskName, worker.Handle)
	mux.HandleFunc(governance.DocumentTask, documentWorker.Handle)
	if publisher != nil {
		mux.HandleFunc(governance.PublicationTask, publisher.Handle)
		mux.HandleFunc(governance.WithdrawalCleanupTask, cleanup.Handle)
		mux.HandleFunc(governance.ChunkProjectionTask, chunkProjector.Handle)
		mux.HandleFunc(governance.DocumentMetadataProjectionTask, metadataProjector.Handle)
	}
	if embeddingWorker != nil {
		mux.HandleFunc(governance.EmbeddingBackfillTask, embeddingWorker.Handle)
		mux.HandleFunc(governance.EmbeddingActivationTask, embeddingWorker.Activate)
	}
	mux.HandleFunc(governance.DocumentDeletionTask, deletionWorker.Handle)
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return safeStartupError("绑定 HTTP 监听地址", err)
	}
	defer listener.Close()
	if err := tasks.Start(mux); err != nil {
		return safeStartupError("启动入库队列", err)
	}
	defer tasks.Shutdown()
	// 4.1 图谱抽取使用独立并发池，耗时模型调用不占用文档发布或解析槽位。
	if graphWorker != nil {
		graphTasks := asynq.NewServer(redis, asynq.Config{Concurrency: 1, Queues: map[string]int{governance.GraphProjectionQueue: 1},
			ShutdownTimeout: 30 * time.Second, Logger: queueLogger{factory.Logger("graph.queue")}})
		if err := graphTasks.Start(asynq.HandlerFunc(graphWorker.Handle)); err != nil {
			return safeStartupError("启动图谱队列", err)
		}
		defer graphTasks.Shutdown()
	}
	workerReady.Store(true)
	defer workerReady.Store(false)
	dispatcherContext, stopDispatcher := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		repository.Dispatch(dispatcherContext, queue, factory.Logger("ingest.dispatcher"))
	}()
	defer func() { stopDispatcher(); <-stopped }()
	if searchMetrics != nil {
		metricsStopped := make(chan struct{})
		go func() {
			defer close(metricsStopped)
			searchMetrics.Run(dispatcherContext)
		}()
		defer func() { stopDispatcher(); <-metricsStopped }()
	}
	if sandboxHealthProbe != nil {
		// 4.2 探针与其他后台任务共用生命周期，退出时等待当前有界检查结束。
		probeStopped := make(chan struct{})
		go func() {
			defer close(probeStopped)
			sandboxHealthProbe.Run(dispatcherContext)
		}()
		defer func() { stopDispatcher(); <-probeStopped }()
	}
	observeStopped := make(chan struct{})
	go func() {
		defer close(observeStopped)
		observeFactories(dispatcherContext, factory.Logger("extensions"), sink, grpcParser, reports)
	}()
	defer func() { stopDispatcher(); <-observeStopped }()
	documentStopped := make(chan struct{})
	go func() {
		defer close(documentStopped)
		documentWorker.Dispatch(dispatcherContext, governanceStore, queue)
	}()
	defer func() { stopDispatcher(); <-documentStopped }()
	uploadStopped := make(chan struct{})
	go func() {
		defer close(uploadStopped)
		documents.SweepUploads(dispatcherContext, governanceStore, factory.Logger("documents.uploads"))
	}()
	defer func() { stopDispatcher(); <-uploadStopped }()
	if embeddingWorker != nil {
		embeddingStopped := make(chan struct{})
		go func() {
			defer close(embeddingStopped)
			embeddingWorker.Dispatch(dispatcherContext, governanceStore, queue)
		}()
		defer func() { stopDispatcher(); <-embeddingStopped }()
	}
	if graphWorker != nil {
		graphStopped := make(chan struct{})
		go func() {
			defer close(graphStopped)
			graphWorker.Dispatch(dispatcherContext, governanceStore, queue)
		}()
		defer func() { stopDispatcher(); <-graphStopped }()
	}
	if publisher != nil {
		publicationStopped := make(chan struct{})
		go func() {
			defer close(publicationStopped)
			publisher.Dispatch(dispatcherContext, governanceStore, queue)
		}()
		defer func() { stopDispatcher(); <-publicationStopped }()
		cleanupStopped := make(chan struct{})
		go func() {
			defer close(cleanupStopped)
			cleanup.Dispatch(dispatcherContext, governanceStore, queue)
		}()
		defer func() { stopDispatcher(); <-cleanupStopped }()
		chunkStopped := make(chan struct{})
		go func() { defer close(chunkStopped); chunkProjector.Dispatch(dispatcherContext, governanceStore, queue) }()
		defer func() { stopDispatcher(); <-chunkStopped }()
		metadataStopped := make(chan struct{})
		go func() {
			defer close(metadataStopped)
			metadataProjector.Dispatch(dispatcherContext, governanceStore, queue)
		}()
		defer func() { stopDispatcher(); <-metadataStopped }()
	}
	deletionStopped := make(chan struct{})
	go func() {
		defer close(deletionStopped)
		deletionWorker.Dispatch(dispatcherContext, governanceStore, queue)
	}()
	defer func() { stopDispatcher(); <-deletionStopped }()

	api := ingest.API{Repo: repository, Objects: objects, Token: apiToken, SpaceID: spaceID, KnowledgeBaseID: libraryID, Logger: factory.Logger("ingest.http")}
	api.Register(routes)
	server := http.Server{Handler: routes, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 85 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	factory.Logger("knowledge").Info("知识服务开始监听", "event", "knowledge.listening", "address", listener.Addr().String(), "space", spaceID, "knowledge_base", libraryID)
	select {
	case err := <-done:
		return safeStartupError("运行 HTTP 服务", err)
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return safeStartupError("停止 HTTP 服务", server.Shutdown(shutdown))
	}
}

// newRedisTLSConfig 为 Redis TLS 连接创建带主机名校验的客户端配置。
// 入参：addr 为 Redis 的 host:port；serverName 为可选的证书校验主机名覆盖值。
// 出参：最低 TLS 版本为 1.2 的配置；地址格式错误时返回不含凭证的配置错误。
func newRedisTLSConfig(addr, serverName string) (*tls.Config, error) {
	// 1. 从 Redis 地址读取默认证书主机名，要求地址包含明确端口。
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || strings.TrimSpace(host) == "" {
		return nil, errors.New("启用 Redis TLS 时 KNOWLEDGE_REDIS_ADDR 必须使用 host:port 格式")
	}
	// 2. 允许托管 Redis 使用独立证书域名，但始终启用系统 CA 和主机名校验。
	name := strings.TrimSpace(serverName)
	if name == "" {
		name = host
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, ServerName: name}, nil
}

// configurePublisher 从运维配置解析一个物理 BM25 适配器；没有配置时不启用发布或检索。
// 入参：ctx 为服务启动上下文，用于限制外部 OpenSearch 连接校验时间。
// 出参：已绑定的 BM25 通道、运行报告读取函数；未配置时通道与报告函数为空，配置错误时返回安全错误。
func configurePublisher(ctx context.Context) (retrieval.BM25Channel, func() []registry.Report, error) {
	// 1. 读取共享连接参数，并显式绑定运维指定的物理 BM25 索引。
	cfg, err := bm25ConnectionFromEnv()
	if err != nil {
		return nil, nil, err
	}
	// 2. 连接、索引、账号和证书全部未配置时保持检索功能关闭。
	if cfg.Endpoint == "" && cfg.Index == "" && cfg.Username == "" && cfg.Password == "" && len(cfg.CACertPEM) == 0 {
		return nil, nil, nil
	}
	// 3. 通过通道工厂执行连接和索引身份校验；失败时不启用部分检索能力。
	factories, err := retrieval.NewChannelFactories()
	if err != nil {
		return nil, nil, err
	}
	connect, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	sink, err := factories.BM25.Build(connect, retrieval.BM25OpenSearch, cfg)
	return sink, factories.BM25.Reports, err
}

// bm25ConnectionFromEnv 读取 BM25 物理索引名及共享 OpenSearch 连接参数。
// 入参：无；索引名、连接地址、认证信息与可选 CA 路径来自部署环境变量。
// 出参：包含明确 BM25 索引名的连接配置；CA 不可读或大小无效时返回安全错误。
func bm25ConnectionFromEnv() (opensearch.Config, error) {
	// 1. 复用 TLS、认证和 CA 校验逻辑，避免 BM25 与向量适配器的连接安全设置分叉。
	cfg, err := opensearchConnection()
	if err != nil {
		return opensearch.Config{}, err
	}
	// 2. 单独设置 BM25 物理索引；向量适配器会按向量 Profile 绑定自己的索引。
	cfg.Index = strings.TrimSpace(os.Getenv("KNOWLEDGE_OPENSEARCH_BM25_INDEX"))
	return cfg, nil
}

// configureVector 根据启动上下文、共享工厂、部署级 Profile 和模型端口校验并返回物理索引，不创建索引。
func configureVector(ctx context.Context, factories *registry.Registry[opensearch.VectorConfig, opensearch.VectorChannel], profile embeddingprofile.Profile, embedder modelprovider.EmbeddingProvider) (opensearch.VectorChannel, error) {
	// 1. 物理目标必须按 Profile 哈希命名，完整 mapping 由 OpenSearch 明确预建。
	hash, err := profile.Hash()
	if err != nil {
		return nil, err
	}
	indexName := getEnv("KNOWLEDGE_OPENSEARCH_VECTOR_INDEX", "vec_chunks_"+hash)
	index, err := opensearchConnection()
	if err != nil {
		return nil, err
	}
	index.Index = indexName
	cfg := opensearch.VectorConfig{Index: index, Profile: profile, Embedder: embedder}
	connect, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return factories.Build(connect, opensearch.VectorOpenSearch, cfg)
}

// opensearchConnection 读取受控 OpenSearch 连接参数及可选的内部 CA 证书。
// 入参：无；连接地址、账号和 CA 文件位置来自部署环境变量。
// 出参：可供 BM25 与向量适配器共用的连接配置；CA 文件缺失、超限或不可读时返回安全错误。
func opensearchConnection() (opensearch.Config, error) {
	// 1. 先读取普通连接字段；绝不把凭证内容写入日志或错误。
	cfg := opensearch.Config{Endpoint: strings.TrimSpace(os.Getenv("KNOWLEDGE_OPENSEARCH_URL")),
		Username: os.Getenv("KNOWLEDGE_OPENSEARCH_USER"), Password: os.Getenv("KNOWLEDGE_OPENSEARCH_PASSWORD")}
	// 2. CA 文件仅作为额外信任根，不关闭 HTTPS 证书和主机名校验。
	caPath := strings.TrimSpace(os.Getenv("KNOWLEDGE_OPENSEARCH_CA_FILE"))
	if caPath == "" {
		return cfg, nil
	}
	info, err := os.Stat(caPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 1<<20 {
		return opensearch.Config{}, errors.New("OpenSearch CA 文件不可读或大小无效")
	}
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return opensearch.Config{}, errors.New("无法读取 OpenSearch CA 文件")
	}
	cfg.CACertPEM = caPEM
	return cfg, nil
}

type embeddingGate struct {
	key          string // 仅保存在进程内；不得返回、记录或传入解析沙盒。
	endpointID   string // 与部署期绑定身份一致的端点标识。
	credentialID string // 部署期凭证引用，不含凭证值。
}

// Authorize 仅为启动时固定的 Embedding 端点与用途返回部署环境中的 Key。
func (g embeddingGate) Authorize(_ context.Context, binding modelruntime.Binding, capability modelruntime.Capability) (string, error) {
	if capability != modelruntime.Embed || binding.EndpointID != g.endpointID || binding.CredentialID != g.credentialID || g.key == "" {
		return "", errors.New("嵌入模型用途或部署绑定不匹配")
	}
	return g.key, nil
}

// embeddingSettingsFromEnv 解析可选的受控 OpenAI-compatible Embedding 配置；字段必须全部填写或全部留空。
func embeddingSettingsFromEnv() (embeddingprofile.Profile, modelruntime.Binding, string, bool, error) {
	keys := []string{"KNOWLEDGE_EMBEDDING_BASE_URL", "KNOWLEDGE_EMBEDDING_MODEL", "KNOWLEDGE_EMBEDDING_MODEL_VERSION", "KNOWLEDGE_EMBEDDING_DIMENSIONS", "KNOWLEDGE_EMBEDDING_API_KEY"}
	values := make([]string, len(keys))
	configured := 0
	for i, key := range keys {
		values[i] = strings.TrimSpace(os.Getenv(key))
		if values[i] != "" {
			configured++
		}
	}
	if configured == 0 {
		return embeddingprofile.Profile{}, modelruntime.Binding{}, "", false, nil
	}
	if configured != len(keys) {
		return embeddingprofile.Profile{}, modelruntime.Binding{}, "", false, errors.New("Embedding 配置必须完整提供 Base URL、模型、版本、维度和 API Key")
	}
	dimensions, err := strconv.Atoi(values[3])
	if err != nil || dimensions < 1 || dimensions > embeddingprofile.MaxDimensions {
		return embeddingprofile.Profile{}, modelruntime.Binding{}, "", false, errors.New("KNOWLEDGE_EMBEDDING_DIMENSIONS 必须为 1–4096 的整数")
	}
	base := strings.TrimSuffix(values[0], "/")
	profile := embeddingprofile.Profile{Provider: modelprovider.OpenAIEmbeddings, Endpoint: base + "#deployment-v1", Model: values[1], ModelVersion: values[2],
		Preprocessing: embeddingprofile.ChunkTextV1, Dimensions: dimensions, Distance: "cosinesimil", Normalization: "unit_l2"}
	endpointDigest := sha256.Sum256([]byte(base))
	endpointID := hex.EncodeToString(endpointDigest[:16])
	binding := modelruntime.Binding{SpaceID: "platform", EndpointID: endpointID, Version: 1, CredentialID: "deployment_embedding_key",
		Adapter: modelprovider.OpenAIEmbeddings, BaseURL: base, Model: values[1], Dimensions: dimensions}
	return profile, binding, values[4], true, nil
}

// credentialVaultFromEnv 解析可选的版本化 KEK 密钥环；两项必须同时配置，且错误不回显密钥内容。
func credentialVaultFromEnv() (*credentialcrypt.Vault, error) {
	version := strings.TrimSpace(os.Getenv("KNOWLEDGE_CREDENTIAL_KEK_CURRENT"))
	inlineKeyring := os.Getenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON")
	keyringFile := strings.TrimSpace(os.Getenv("KNOWLEDGE_CREDENTIAL_KEKS_FILE"))
	if inlineKeyring != "" && keyringFile != "" {
		_ = os.Unsetenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON")
		return nil, errors.New("凭证加密配置冲突，JSON 值与密钥文件路径只能设置其中一个")
	}
	hasInline := strings.TrimSpace(inlineKeyring) != ""
	if version == "" && !hasInline && keyringFile == "" {
		return nil, nil
	}
	if version == "" || (!hasInline && keyringFile == "") {
		_ = os.Unsetenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON")
		return nil, errors.New("凭证加密配置不完整，当前 KEK 版本与 KEK JSON 密钥环必须同时设置")
	}
	var keyring []byte
	if hasInline {
		// 1. 将内联配置复制到可覆写字节，随后从当前进程环境移除原变量。
		if len(inlineKeyring) > credentialcrypt.MaxKeyringJSON {
			_ = os.Unsetenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON")
			return nil, errors.New("凭证加密密钥环超过大小限制")
		}
		keyring = []byte(inlineKeyring)
		_ = os.Unsetenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON")
	} else {
		// 2. 支持容器 secret 文件；读取时最多接受上限加一个探测字节。
		file, err := os.Open(keyringFile)
		if err != nil {
			return nil, errors.New("无法读取凭证加密密钥文件")
		}
		keyring, err = io.ReadAll(io.LimitReader(file, credentialcrypt.MaxKeyringJSON+1))
		closeErr := file.Close()
		if err != nil || closeErr != nil || len(keyring) > credentialcrypt.MaxKeyringJSON {
			credentialcrypt.Erase(keyring)
			return nil, errors.New("凭证加密密钥文件读取失败或超过大小限制")
		}
	}
	defer credentialcrypt.Erase(keyring)
	vault, err := credentialcrypt.ParseKeyringBytes(version, bytes.TrimSpace(keyring))
	if err != nil {
		return nil, errors.New("凭证加密密钥环格式或版本无效")
	}
	return vault, nil
}

func safeStartupError(step string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s失败（%T）", step, err)
}

func readMiBLimit(key string, fallback, max int64) (int64, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	size, err := strconv.ParseInt(value, 10, 64)
	if err != nil || size < 1 || size > max {
		return 0, fmt.Errorf("配置 %s 必须为 1 到 %d MiB 的整数", key, max)
	}
	return size, nil
}

func getEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func isLoopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	return err == nil && net.ParseIP(host).IsLoopback()
}
