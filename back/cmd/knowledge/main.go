package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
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
	if err := governanceStore.RequireVectorProfile(startup, vectorProfileHash); err != nil {
		return safeStartupError("核对知识库向量 Profile 与部署配置", err)
	}
	governanceService, err := governance.NewServiceWithVectorProfile(governanceStore, vectorProfileHash)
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
	fileMiB, err := readMiBLimit("KNOWLEDGE_MAX_FILE_MIB", 64, 128)
	if err != nil {
		return err
	}
	htmlMiB, err := readMiBLimit("KNOWLEDGE_URL_HTML_MIB", 4, 16)
	if err != nil {
		return err
	}
	documents := &governance.DocumentService{Auth: governanceService, Objects: objects,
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
	var search *governance.SearchService
	var mcpRuntime *mcpserver.Runtime
	var vectorIndex opensearch.VectorChannel
	var vectorSearch governance.VectorSearchIndex
	var reportVector func() []registry.Report
	if embeddingConfigured && sink == nil {
		return errors.New("配置向量 Embedding 前，必须先配置正式 OpenSearch BM25 发布索引")
	}
	if embeddingConfigured {
		vectorIndex, reportVector, err = configureVector(ctx, embeddingProfile, embeddingProvider)
		if err != nil {
			return safeStartupError("连接并校验 OpenSearch 向量索引", err)
		}
		vectorSearch = retrieval.VectorRetriever{Index: vectorIndex, Embedder: embeddingProvider, Profile: embeddingProfile}
	}
	if sink != nil {
		strategies, err := retrieval.NewFusionRegistry()
		if err != nil {
			return safeStartupError("注册检索排序策略", err)
		}
		fusion, err := strategies.Build(ctx, retrieval.RRFV1, struct{}{})
		if err != nil {
			return safeStartupError("装配检索排序策略", err)
		}
		reports = append(reports, reportBM25, strategies.Reports)
		if reportVector != nil {
			reports = append(reports, reportVector)
		}
		documents.RestoreTarget = sink.Destination()
		publisher = &governance.PublicationWorker{Auth: governanceService, Index: sink, Vector: vectorIndex, Logger: factory.Logger("publication.worker")}
		cleanup = &governance.WithdrawalCleanupWorker{Auth: governanceService, Index: sink, Vector: vectorIndex, Logger: factory.Logger("withdrawal.cleanup")}
		chunkProjector = &governance.ChunkProjectionWorker{Auth: governanceService, Index: sink, Vector: vectorIndex, Logger: factory.Logger("chunk.projection")}
		search = &governance.SearchService{Auth: governanceService, Index: sink, Vector: vectorSearch, Fusion: fusion}
		if vectorIndex != nil {
			documents.VectorRestoreTarget = vectorIndex.Destination()
			documents.VectorProfileHash = vectorIndex.ProfileHash()
		}
		mcpRuntime, err = mcpserver.New(governanceService, documents, search, factory.Logger("mcp"))
		if err != nil {
			return safeStartupError("初始化只读 MCP 服务", err)
		}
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
	if publisher != nil {
		queueNames = append(queueNames, governance.PublicationQueue)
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
	healthStatus := healthcheck.NewReporter(healthcheck.Dependencies{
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
		ParserLight: func(ctx context.Context) (string, error) { return "", grpcParser.Check(ctx) },
		WorkerReady: workerReady.Load,
		Inspector:   inspector,
		QueueNames:  queueNames,
	})
	runtimeConfig := httpapi.RuntimeConfig{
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
			GraphEnabled:      false,
		},
		MCP: httpapi.RuntimeMCPConfig{Configured: mcpRuntime != nil, EndpointURL: "/mcp", Tools: append([]string(nil), governance.MCPReadOnlyTools...),
			MaxRateLimitPerMinute: governance.MCPMaxRateLimit, MaxResponseTokens: governance.MCPMaxResponseTokens},
		ObjectStorage: httpapi.RuntimeObjectStorageConfig{
			Configured: true,
			TLS:        s3TLS,
			Bucket:     objects.Bucket,
			Region:     os.Getenv("KNOWLEDGE_S3_REGION"),
		},
		Queue: httpapi.RuntimeQueueConfig{
			Concurrency: 2,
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
	if publisher != nil {
		queues[governance.PublicationQueue] = 1
	}
	tasks := asynq.NewServer(redis, asynq.Config{
		Concurrency: 2, Queues: queues, ShutdownTimeout: 30 * time.Second,
		Logger: queueLogger{factory.Logger("queue")}, ErrorHandler: asynq.ErrorHandlerFunc(func(ctx context.Context, task *asynq.Task, err error) {
			if task.Type() == governance.PublicationTask || task.Type() == governance.WithdrawalCleanupTask || task.Type() == governance.ChunkProjectionTask {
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
	}
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return safeStartupError("绑定 HTTP 监听地址", err)
	}
	defer listener.Close()
	if err := tasks.Start(mux); err != nil {
		return safeStartupError("启动入库队列", err)
	}
	workerReady.Store(true)
	defer func() {
		workerReady.Store(false)
		tasks.Shutdown()
	}()
	dispatcherContext, stopDispatcher := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		repository.Dispatch(dispatcherContext, queue, factory.Logger("ingest.dispatcher"))
	}()
	defer func() { stopDispatcher(); <-stopped }()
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
	}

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
func configurePublisher(ctx context.Context) (retrieval.BM25Channel, func() []registry.Report, error) {
	cfg := opensearch.Config{Endpoint: os.Getenv("KNOWLEDGE_OPENSEARCH_URL"), Index: os.Getenv("KNOWLEDGE_OPENSEARCH_BM25_INDEX"),
		Username: os.Getenv("KNOWLEDGE_OPENSEARCH_USER"), Password: os.Getenv("KNOWLEDGE_OPENSEARCH_PASSWORD")}
	if cfg == (opensearch.Config{}) {
		return nil, nil, nil
	}
	factories, err := retrieval.NewChannelFactories()
	if err != nil {
		return nil, nil, err
	}
	connect, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	sink, err := factories.BM25.Build(connect, retrieval.BM25OpenSearch, cfg)
	return sink, factories.BM25.Reports, err
}

// configureVector 校验向量物理索引及完整 Profile，不创建或接管既有生产索引。
func configureVector(ctx context.Context, profile opensearch.VectorProfile, embedder modelprovider.EmbeddingProvider) (opensearch.VectorChannel, func() []registry.Report, error) {
	// 1. 物理目标必须按 Profile 哈希命名，完整 mapping 由 OpenSearch 明确预建。
	hash, err := profile.Hash()
	if err != nil {
		return nil, nil, err
	}
	indexName := getEnv("KNOWLEDGE_OPENSEARCH_VECTOR_INDEX", "vec_chunks_"+hash)
	cfg := opensearch.VectorConfig{Index: opensearch.Config{Endpoint: os.Getenv("KNOWLEDGE_OPENSEARCH_URL"), Index: indexName,
		Username: os.Getenv("KNOWLEDGE_OPENSEARCH_USER"), Password: os.Getenv("KNOWLEDGE_OPENSEARCH_PASSWORD")}, Profile: profile, Embedder: embedder}
	factories, err := retrieval.NewChannelFactories()
	if err != nil {
		return nil, nil, err
	}
	connect, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	channel, err := factories.Vector.Build(connect, opensearch.VectorOpenSearch, cfg)
	return channel, factories.Vector.Reports, err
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
func embeddingSettingsFromEnv() (opensearch.VectorProfile, modelruntime.Binding, string, bool, error) {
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
		return opensearch.VectorProfile{}, modelruntime.Binding{}, "", false, nil
	}
	if configured != len(keys) {
		return opensearch.VectorProfile{}, modelruntime.Binding{}, "", false, errors.New("Embedding 配置必须完整提供 Base URL、模型、版本、维度和 API Key")
	}
	dimensions, err := strconv.Atoi(values[3])
	if err != nil || dimensions < 1 || dimensions > 4096 {
		return opensearch.VectorProfile{}, modelruntime.Binding{}, "", false, errors.New("KNOWLEDGE_EMBEDDING_DIMENSIONS 必须为 1–4096 的整数")
	}
	base := strings.TrimSuffix(values[0], "/")
	profile := opensearch.VectorProfile{Provider: modelprovider.OpenAIEmbeddings, Endpoint: base + "#deployment-v1", Model: values[1], ModelVersion: values[2],
		Preprocessing: "index_prefix+chunk_text_v1", Dimensions: dimensions, Distance: "cosinesimil", Normalization: "unit_l2"}
	endpointDigest := sha256.Sum256([]byte(base))
	endpointID := hex.EncodeToString(endpointDigest[:16])
	binding := modelruntime.Binding{SpaceID: "platform", EndpointID: endpointID, Version: 1, CredentialID: "deployment_embedding_key",
		Adapter: modelprovider.OpenAIEmbeddings, BaseURL: base, Model: values[1], Dimensions: dimensions}
	return profile, binding, values[4], true, nil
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
