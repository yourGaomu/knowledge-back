package opensearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/registry"
)

const VectorOpenSearch = "opensearch_vector"

var vectorIndexName = regexp.MustCompile(`^vec_chunks_[a-f0-9]{64}(?:_g[1-9][0-9]{0,9}|_r[a-f0-9]{32})?$`)

type VectorConfig struct {
	Index    Config                          // 运维预建的具体向量索引连线；与 BM25 分开。
	Profile  embeddingprofile.Profile        // 显式选择的完整向量空间配置。
	Embedder modelprovider.EmbeddingProvider // 由统一出站 Gate 装配的 Embedding Provider。
}

// VectorChannel 仅接收预计算完成且具有相同向量空间身份的查询，不读取正文或调用模型。
type VectorChannel interface {
	governance.VectorPublicationIndex
	governance.VectorMetadataProjectionIndex
	// Check 验证已绑定向量索引仍存在且 UUID 未变。
	Check(context.Context) error
	// Destination 返回物理索引名与 UUID，可与发布绑定比较。
	Destination() string
	// ProfileHash 返回绑定的完整向量 Profile 摘要。
	ProfileHash() string
	// Recall 对权威批准的各库序号检索向量，只返回待回查的候选标识。
	Recall(context.Context, VectorQuery) ([]governance.SearchCandidate, error)
}

type VectorQuery struct {
	Space       string                   // 已获权的空间。
	Sequences   map[string]int64         // 各库的正发布序号。
	Withdrawn   []string                 // 应当排除的文档版本 UUID。
	ProfileHash string                   // 计算查询向量时绑定的完整 Profile 哈希。
	Vector      []float32                // 该 Profile 对应的查询向量，不写日志。
	Limit       int                      // 候选上限。
	Filters     governance.SearchFilters // 已按知识库 Schema 校验的检索过滤。
}

// NewVectorRegistry 注册正式向量适配器，不默认开启任何查询或发布。
func NewVectorRegistry() (*registry.Registry[VectorConfig, VectorChannel], error) {
	return registry.New(registry.Entry[VectorConfig, VectorChannel]{ID: VectorOpenSearch, Build: bindVector,
		Spec: RecallSpec("vector_recall", "向量维数 1–4096，候选受召回上限约束", "与 Profile 哈希匹配的具体物理索引",
			[]registry.Field{{Name: "profile", Type: "object", Required: true, Rule: "完整模型标识、预处理、维度、距离及归一化配置"}})})
}

// RecallSpec 描述两种物理索引适配器共用的连接配置和在线保护。
func RecallSpec(capability, budget, indexRule string, extra []registry.Field) registry.Spec {
	return registry.Spec{Version: 1, Capability: capability, Health: registry.DependencyProbe,
		Fields: append([]registry.Field{{Name: "endpoint", Type: "string", Required: true, Rule: "服务根地址，非回环必须 HTTPS"},
			{Name: "index", Type: "string", Required: true, Rule: indexRule},
			{Name: "username", Type: "string", Rule: "与 password 同时填写"},
			{Name: "password", Type: "string", Secret: true, Rule: "与 username 同时填写"}}, extra...),
		Limits: registry.Limits{Timeout: 15 * time.Second, MaxInFlight: 16, PerSecond: 32, Burst: 32, InputBudget: budget}}
}

type vectorIndex struct {
	index    *indexClient
	uuid     string
	profile  embeddingprofile.Profile
	hash     string
	monitor  *registry.Monitor               // 已注册通道内共享的运行边界。
	embedder modelprovider.EmbeddingProvider // 经授权的向量生成端口。
}

type vectorMapping struct {
	Mappings struct {
		Meta struct {
			Hash string `json:"profile_hash"` // 运维创建时绑定的不可变 Profile 标识。
		} `json:"_meta"` // 索引扩展元数据。
		Properties struct {
			Vector struct {
				Type      string `json:"type"`      // 必须是 knn_vector。
				Dimension int    `json:"dimension"` // 必须等于绑定的 Profile 长度。
				Method    struct {
					Name     string `json:"name"`       // HNSW 方法。
					Engine   string `json:"engine"`     // Lucene 引擎，用于原生过滤。
					Distance string `json:"space_type"` // 绑定的距离度量。
				} `json:"method"` // 受支持的算法选项。
			} `json:"vector"` // 只读取所需字段定义。
			SpaceID struct {
				Type string `json:"type"`
			} `json:"space_id"` // 空间精确过滤字段。
			KBID struct {
				Type string `json:"type"`
			} `json:"kb_id"` // 知识库精确过滤字段。
			VersionID struct {
				Type string `json:"type"`
			} `json:"version_id"` // 文档版本排除字段。
			VisibleFrom struct {
				Type string `json:"type"`
			} `json:"visible_from"` // 可见区间起点。
			VisibleTo struct {
				Type string `json:"type"`
			} `json:"visible_to"` // 可见区间终点。
			Revision struct {
				Type string `json:"type"`
			} `json:"chunk_revision"` // 正文修订号。
			Tags struct {
				Type string `json:"type"`
			} `json:"tags"` // 文档标签过滤字段。
			MetadataVersion struct {
				Type string `json:"type"`
			} `json:"metadata_version"` // 权威元数据版本。
			MetadataSchemaVersion struct {
				Type string `json:"type"`
			} `json:"metadata_schema_version"` // 知识库 Schema 版本。
			MetadataAttributes struct {
				Type string `json:"type"`
			} `json:"metadata_attributes"` // 固定 nested 过滤字段。
		} `json:"properties"` // 向量索引字段。
	} `json:"mappings"` // 具体物理索引 mapping。
}

func bindVector(ctx context.Context, cfg VectorConfig, monitor *registry.Monitor) (VectorChannel, error) {
	hash, err := cfg.Profile.Hash()
	if err != nil {
		return nil, err
	}
	base := "vec_chunks_" + hash
	if cfg.Index.Index != base && !strings.HasPrefix(cfg.Index.Index, base+"_") {
		return nil, errors.New("向量索引名与空间配置不一致")
	}
	index, err := newIndexClient(cfg.Index, vectorIndexName)
	if err != nil {
		return nil, err
	}
	// 1. UUID 排除别名并确认 mapping 查询期间没有索引被重建。
	id, err := index.physicalUUID(ctx)
	if err != nil {
		return nil, err
	}
	var mappings map[string]vectorMapping
	if err := index.request(ctx, "GET", "/"+cfg.Index.Index+"/_mapping", "", nil, &mappings); err != nil {
		return nil, err
	}
	m, ok := mappings[cfg.Index.Index]
	field := m.Mappings.Properties.Vector
	p := m.Mappings.Properties
	if len(mappings) != 1 || !ok || m.Mappings.Meta.Hash != hash || field.Type != "knn_vector" || field.Dimension != cfg.Profile.Dimensions ||
		field.Method.Name != "hnsw" || field.Method.Engine != "lucene" || field.Method.Distance != cfg.Profile.Distance {
		return nil, errors.New("向量索引映射不符合绑定空间")
	}
	if p.SpaceID.Type != "keyword" || p.KBID.Type != "keyword" || p.VersionID.Type != "keyword" ||
		p.VisibleFrom.Type != "long" || p.VisibleTo.Type != "long" || p.Revision.Type != "integer" ||
		p.Tags.Type != "keyword" || p.MetadataVersion.Type != "integer" || p.MetadataSchemaVersion.Type != "integer" || p.MetadataAttributes.Type != "nested" {
		return nil, errors.New("向量索引过滤字段或嵌入适配器未就绪")
	}
	v := &vectorIndex{index: index, uuid: id, profile: cfg.Profile, hash: hash, monitor: monitor, embedder: cfg.Embedder}
	if err := v.verify(ctx); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *vectorIndex) Destination() string { return v.index.config.Index + ":" + v.uuid }

// ProfileHash 返回绑定索引的完整向量空间身份。
func (v *vectorIndex) ProfileHash() string { return v.hash }

func (v *vectorIndex) verify(ctx context.Context) error {
	uuid, err := v.index.physicalUUID(ctx)
	if err != nil {
		return err
	}
	if uuid != v.uuid {
		return errors.New("向量物理索引身份已改变")
	}
	return nil
}

type vectorProjection struct {
	SpaceID               string              `json:"space_id"`                          // 所属空间 UUID。
	KBID                  string              `json:"kb_id"`                             // 所属知识库 UUID。
	VersionID             string              `json:"version_id"`                        // 所属文档版本 UUID。
	Vector                []float32           `json:"vector,omitempty"`                  // 完整 Profile 生成的向量；撤下屏障不含向量。
	Revision              int                 `json:"chunk_revision,omitempty"`          // 权威切片修订号。
	VisibleFrom           int64               `json:"visible_from,omitempty"`            // 可见发布序号起点。
	VisibleTo             int64               `json:"visible_to,omitempty"`              // 可见发布序号终点；0 表示无上界。
	Tags                  []string            `json:"tags,omitempty"`                    // 文档标签精确过滤字段。
	MetadataAttributes    []MetadataAttribute `json:"metadata_attributes,omitempty"`     // 固定 nested 类型化元数据筛选。
	MetadataVersion       int                 `json:"metadata_version,omitempty"`        // 与筛选值一致的权威文档元数据版本。
	MetadataSchemaVersion int                 `json:"metadata_schema_version,omitempty"` // 与类型化字段一致的知识库 Schema 版本。
}

// WritePublication 按完整 Profile 嵌入一批正式 Chunk，并刷新向量投影后才返回成功。
func (v *vectorIndex) WritePublication(ctx context.Context, version governance.DocumentVersion, seq int64, chunks []governance.PublicationChunk) error {
	if version.WriteEpoch < 1 || seq < 1 || len(chunks) < 1 || len(chunks) > MaxBatch {
		return errors.New("向量发布批次参数无效")
	}
	rows := make([]Projection, 0, len(chunks))
	for _, chunk := range chunks {
		row := publicationRow(version, chunk, seq)
		if version.PublishedSeq > 0 {
			row.VisibleFrom, row.VisibleTo = version.PublishedSeq, seq
		}
		if chunk.Disabled {
			row.Text, row.VisibleFrom, row.VisibleTo, row.tombstone = "", 0, 0, true
		}
		rows = append(rows, row)
	}
	return v.writeRows(ctx, rows)
}

// WriteChunkProjection 刷新当前生效版本的切片修订或停用屏障。
func (v *vectorIndex) WriteChunkProjection(ctx context.Context, job governance.ChunkProjection) error {
	if job.VectorTarget != v.Destination() || job.Version.WriteEpoch < 1 || job.Chunk.Revision < 2 || job.VectorProfileHash != v.hash {
		return errors.New("向量切片投影目标、Profile 或修订号无效")
	}
	row := publicationRow(job.Version, job.Chunk, job.Version.PublishedSeq)
	if job.Chunk.Disabled {
		row.Text, row.VisibleFrom, row.tombstone = "", 0, true
	}
	return v.writeRows(ctx, []Projection{row})
}

// WriteDocumentMetadataProjection 只更新向量条目的标签和类型化过滤字段，不重新嵌入或替换向量。
func (v *vectorIndex) WriteDocumentMetadataProjection(ctx context.Context, job governance.DocumentMetadataProjection) error {
	if job.VectorTarget != v.Destination() || job.VectorProfileHash != v.hash || job.Epoch < 1 || job.MetadataVersion < 1 || job.MetadataSchemaVersion < 1 || len(job.Chunks) < 1 || len(job.Chunks) > MaxBatch {
		return errors.New("向量文档元数据投影目标或 Profile 无效")
	}
	if err := v.verify(ctx); err != nil {
		return err
	}
	rows := make([]Projection, 0, len(job.Chunks))
	for _, chunk := range job.Chunks {
		if chunk.MetadataVersion != job.MetadataVersion || chunk.MetadataSchemaVersion != job.MetadataSchemaVersion {
			return errors.New("向量文档元数据投影批次版本不一致")
		}
		rows = append(rows, Projection{ID: chunk.ID, Tags: chunk.Tags, MetadataAttributes: convertMetadataAttributes(chunk.MetadataAttributes),
			MetadataVersion: chunk.MetadataVersion, MetadataSchemaVersion: chunk.MetadataSchemaVersion})
	}
	if err := writeMetadataUpdates(ctx, v.index, rows); err != nil {
		return err
	}
	return v.verify(ctx)
}

// CleanWithdrawal 以更高写版本清除撤下切片的向量和可见区间。
func (v *vectorIndex) CleanWithdrawal(ctx context.Context, cleanup governance.WithdrawalCleanup, chunks []governance.CleanupChunk) error {
	if cleanup.VectorTarget != "" && cleanup.VectorTarget != v.Destination() || cleanup.VectorProfileHash != "" && cleanup.VectorProfileHash != v.hash || cleanup.Epoch < 1 || len(chunks) < 1 || len(chunks) > MaxBatch {
		return errors.New("向量撤下清理目标或写版本无效")
	}
	rows := make([]Projection, 0, len(chunks))
	for _, chunk := range chunks {
		rows = append(rows, Projection{ID: chunk.ID, SpaceID: cleanup.Scope.Space, KBID: cleanup.Scope.KB, VersionID: chunk.Version, WriteVersion: cleanup.Epoch, tombstone: true})
	}
	return v.writeRows(ctx, rows)
}

func (v *vectorIndex) writeRows(ctx context.Context, rows []Projection) error {
	if len(rows) < 1 || len(rows) > MaxBatch {
		return errors.New("向量投影批次大小无效")
	}
	if err := v.verify(ctx); err != nil {
		return err
	}
	texts := make([]string, 0, len(rows))
	positions := make([]int, 0, len(rows))
	for i, row := range rows {
		content := row.VisibleFrom > 0 && (row.VisibleTo == 0 || row.VisibleTo > row.VisibleFrom) && len(row.Text) <= maxTextBytes && utf8.ValidString(row.Text) && strings.TrimSpace(row.Text) != ""
		if row.tombstone {
			content = row.WriteVersion > 0 && row.VisibleFrom == 0 && row.VisibleTo == 0 && row.Text == ""
		}
		if !validID(row.ID) || !validID(row.SpaceID) || !validID(row.KBID) || !validID(row.VersionID) || !content || row.WriteVersion < 1 {
			return errors.New("向量投影字段无效")
		}
		if !row.tombstone {
			positions = append(positions, i)
			texts = append(texts, row.Text)
		}
	}
	// 1. 纯屏障只包含切片标识，不依赖 Embedding 服务或当前外发许可。
	if len(texts) > 0 && v.embedder == nil {
		return errors.New("向量发布所需的 Embedding Provider 未装配")
	}
	vectors := make([][]float32, len(rows))
	for start := 0; start < len(texts); start += 32 {
		end := min(start+32, len(texts))
		batch, err := modelprovider.GenerateEmbeddings(ctx, v.embedder, texts[start:end])
		if err != nil || len(batch) != end-start {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("生成文档向量失败或返回数量不符")
		}
		for offset, vector := range batch {
			vector, err = v.profile.PrepareVector(vector)
			if err != nil {
				return err
			}
			vectors[positions[start+offset]] = vector
		}
	}
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	for i, row := range rows {
		meta := map[string]any{"_id": row.ID}
		if row.WriteVersion > 0 {
			meta["version"], meta["version_type"] = row.WriteVersion, "external_gte"
		}
		if err := encoder.Encode(map[string]any{"index": meta}); err != nil {
			return errors.New("无法编码向量投影操作")
		}
		if !validIndexMetadata(row.Tags, row.MetadataAttributes, row.MetadataVersion, row.MetadataSchemaVersion) {
			return errors.New("向量文档元数据筛选字段无效")
		}
		doc := vectorProjection{SpaceID: row.SpaceID, KBID: row.KBID, VersionID: row.VersionID, Revision: row.Revision, VisibleFrom: row.VisibleFrom, VisibleTo: row.VisibleTo,
			Tags: row.Tags, MetadataAttributes: row.MetadataAttributes, MetadataVersion: row.MetadataVersion, MetadataSchemaVersion: row.MetadataSchemaVersion}
		if !row.tombstone {
			doc.Vector = vectors[i]
		}
		if err := encoder.Encode(doc); err != nil {
			return errors.New("无法编码向量投影正文")
		}
	}
	var result bulkResponse
	if err := v.index.request(ctx, http.MethodPost, "/"+v.index.config.Index+"/_bulk?refresh=wait_for", "application/x-ndjson", &body, &result); err != nil {
		return err
	}
	if result.Errors == nil || len(result.Items) != len(rows) || *result.Errors {
		return errors.New("OpenSearch 未确认全部向量投影")
	}
	for i, item := range result.Items {
		receipt := item.Index
		if receipt.ID != rows[i].ID || receipt.Index != v.index.config.Index || (receipt.Status != http.StatusOK && receipt.Status != http.StatusCreated) || receipt.Shards == nil || receipt.Shards.Failed != 0 || receipt.Shards.Successful < 1 {
			return fmt.Errorf("OpenSearch 向量 Bulk 第 %d 项未确认成功", i+1)
		}
	}
	return v.verify(ctx)
}

// CreateVectorIndex 创建带完整 Profile 元数据及原生过滤字段的向量物理索引。
func CreateVectorIndex(ctx context.Context, cfg Config, profile embeddingprofile.Profile, index string) error {
	hash, err := profile.Hash()
	if err != nil || !vectorIndexName.MatchString(index) || !(index == "vec_chunks_"+hash || strings.HasPrefix(index, "vec_chunks_"+hash+"_")) {
		return errors.New("向量索引名称或 Profile 无效")
	}
	cfg.Index = index
	client, err := newIndexClient(cfg, vectorIndexName)
	if err != nil {
		return err
	}
	body := map[string]any{"settings": map[string]any{"index": map[string]any{"knn": true}, "number_of_shards": 1, "number_of_replicas": 0},
		"mappings": map[string]any{"dynamic": "strict", "_meta": map[string]any{"profile_hash": hash}, "properties": map[string]any{
			"space_id": map[string]any{"type": "keyword"}, "kb_id": map[string]any{"type": "keyword"}, "version_id": map[string]any{"type": "keyword"},
			"chunk_revision": map[string]any{"type": "integer"}, "visible_from": map[string]any{"type": "long"}, "visible_to": map[string]any{"type": "long"},
			"tags": map[string]any{"type": "keyword"}, "metadata_version": map[string]any{"type": "integer"}, "metadata_schema_version": map[string]any{"type": "integer"},
			"metadata_attributes": map[string]any{"type": "nested", "properties": map[string]any{"key": map[string]any{"type": "keyword"}, "type": map[string]any{"type": "keyword"},
				"value_keyword": map[string]any{"type": "keyword"}, "value_number": map[string]any{"type": "double"}, "value_date": map[string]any{"type": "date", "format": "strict_date"}, "value_boolean": map[string]any{"type": "boolean"}}},
			"vector": map[string]any{"type": "knn_vector", "dimension": profile.Dimensions, "method": map[string]any{"name": "hnsw", "engine": "lucene", "space_type": profile.Distance}},
		}}}
	encoded, err := json.Marshal(body)
	if err != nil {
		return errors.New("无法编码向量索引映射")
	}
	var response struct {
		Acknowledged       bool   `json:"acknowledged"`        // 集群确认创建。
		ShardsAcknowledged bool   `json:"shards_acknowledged"` // 主分片已就绪。
		Index              string `json:"index"`               // 已创建的物理索引名。
	}
	if err := client.request(ctx, http.MethodPut, "/"+index, "application/json", bytes.NewReader(encoded), &response); err != nil {
		return err
	}
	if !response.Acknowledged || !response.ShardsAcknowledged || response.Index != index {
		return errors.New("OpenSearch 未确认向量索引就绪")
	}
	return nil
}

func (v *vectorIndex) Recall(ctx context.Context, q VectorQuery) ([]governance.SearchCandidate, error) {
	return registry.Run(ctx, v.monitor, false, ClassifyRecall, func(ctx context.Context) ([]governance.SearchCandidate, error) {
		return v.recall(ctx, q)
	})
}

func (v *vectorIndex) Check(ctx context.Context) error {
	_, err := registry.Run(ctx, v.monitor, true, nil, func(ctx context.Context) (struct{}, error) { return struct{}{}, v.verify(ctx) })
	return err
}

func (v *vectorIndex) recall(ctx context.Context, q VectorQuery) ([]governance.SearchCandidate, error) {
	// 1. 先校验向量空间和数值预算；等长向量也不能跨 Profile 查询。
	if q.ProfileHash != v.hash || q.Limit < 1 || q.Limit > governance.SearchMaxHits {
		return nil, errRecallInput
	}
	if err := v.profile.ValidateVector(q.Vector); err != nil {
		return nil, errRecallInput
	}
	filters, err := authorizedFiltersWithSearch(q.Space, q.Sequences, q.Withdrawn, q.Filters)
	if err != nil {
		return nil, err
	}
	// 2. 将过滤放在 k-NN 内部，避免未授权条目占满候选后再排除。
	if err := v.verify(ctx); err != nil {
		return nil, err
	}
	query := map[string]any{"knn": map[string]any{"vector": map[string]any{"vector": q.Vector, "k": q.Limit,
		"filter": map[string]any{"bool": map[string]any{"filter": filters}}}}}
	hits, err := v.index.searchQuery(ctx, q.Limit, query)
	if err != nil {
		return nil, err
	}
	if err := v.verify(ctx); err != nil {
		return nil, err
	}
	return candidatesFromHits(hits), nil
}
