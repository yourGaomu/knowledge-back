package opensearch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/registry"
)

const VectorOpenSearch = "opensearch_vector"

var vectorIndexName = regexp.MustCompile(`^vec_chunks_[a-f0-9]{64}(?:_g[1-9][0-9]{0,9})?$`)

// VectorProfile 描述一个不可混用的完整向量空间，不含 API Key 等凭证。
type VectorProfile struct {
	Provider      string `json:"provider"`      // 实际提供 Embedding 的协议适配器标识。
	Endpoint      string `json:"endpoint"`      // 平台端点身份和版本；迁移到另一端点会改变空间。
	Model         string `json:"model"`         // 模型 ID。
	ModelVersion  string `json:"model_version"` // 明确的模型版本或部署代次。
	Preprocessing string `json:"preprocessing"` // 输入预处理版本。
	Dimensions    int    `json:"dimensions"`    // 向量长度。
	Distance      string `json:"distance"`      // OpenSearch Lucene 支持的距离定义。
	Normalization string `json:"normalization"` // none 或 unit_l2。
}

// Hash 校验 Profile 后计算稳定身份，同维不同配置不共用索引。
func (p VectorProfile) Hash() (string, error) {
	for _, field := range []string{p.Provider, p.Endpoint, p.Model, p.ModelVersion, p.Preprocessing} {
		if field == "" || field != strings.TrimSpace(field) || len(field) > 256 || !utf8.ValidString(field) || strings.ContainsAny(field, "\x00\r\n\t") {
			return "", errors.New("向量空间配置缺少有效身份")
		}
	}
	if p.Dimensions < 1 || p.Dimensions > 4096 || (p.Distance != "cosinesimil" && p.Distance != "l2") || (p.Normalization != "none" && p.Normalization != "unit_l2") {
		return "", errors.New("向量长度、距离度量或归一化配置无效")
	}
	body, err := json.Marshal(p)
	if err != nil {
		return "", errors.New("无法编码向量空间配置")
	}
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:]), nil
}

type VectorConfig struct {
	Index   Config        // 运维预建的具体向量索引连线；与 BM25 分开。
	Profile VectorProfile // 显式选择的完整向量空间配置。
}

// VectorChannel 仅接收预计算完成且具有相同向量空间身份的查询，不读取正文或调用模型。
type VectorChannel interface {
	// Check 验证已绑定向量索引仍存在且 UUID 未变。
	Check(context.Context) error
	// Destination 返回物理索引名与 UUID，可与发布绑定比较。
	Destination() string
	// Recall 对权威批准的各库序号检索向量，只返回待回查的候选标识。
	Recall(context.Context, VectorQuery) ([]governance.SearchCandidate, error)
}

type VectorQuery struct {
	Space       string           // 已获权的空间。
	Sequences   map[string]int64 // 各库的正发布序号。
	Withdrawn   []string         // 应当排除的文档版本 UUID。
	ProfileHash string           // 计算查询向量时绑定的完整 Profile 哈希。
	Vector      []float32        // 该 Profile 对应的查询向量，不写日志。
	Limit       int              // 候选上限。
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
	index   *indexClient
	uuid    string
	profile VectorProfile
	hash    string
	monitor *registry.Monitor // 已注册通道内共享的运行边界。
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
		} `json:"properties"` // 向量索引字段。
	} `json:"mappings"` // 具体物理索引 mapping。
}

func bindVector(ctx context.Context, cfg VectorConfig, monitor *registry.Monitor) (VectorChannel, error) {
	hash, err := cfg.Profile.Hash()
	if err != nil {
		return nil, err
	}
	base := "vec_chunks_" + hash
	if cfg.Index.Index != base && !strings.HasPrefix(cfg.Index.Index, base+"_g") {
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
	if len(mappings) != 1 || !ok || m.Mappings.Meta.Hash != hash || field.Type != "knn_vector" || field.Dimension != cfg.Profile.Dimensions ||
		field.Method.Name != "hnsw" || field.Method.Engine != "lucene" || field.Method.Distance != cfg.Profile.Distance {
		return nil, errors.New("向量索引映射不符合绑定空间")
	}
	v := &vectorIndex{index: index, uuid: id, profile: cfg.Profile, hash: hash, monitor: monitor}
	if err := v.verify(ctx); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *vectorIndex) Destination() string { return v.index.config.Index + ":" + v.uuid }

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
	if q.ProfileHash != v.hash || len(q.Vector) != v.profile.Dimensions || q.Limit < 1 || q.Limit > governance.SearchMaxHits {
		return nil, errRecallInput
	}
	norm := 0.0
	for _, f := range q.Vector {
		n := float64(f)
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, errRecallInput
		}
		norm += n * n
	}
	if (v.profile.Distance == "cosinesimil" && norm == 0) || (v.profile.Normalization == "unit_l2" && math.Abs(norm-1) > 1e-3) {
		return nil, errRecallInput
	}
	filters, err := authorizedFilters(q.Space, q.Sequences, q.Withdrawn)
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
