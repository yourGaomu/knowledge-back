package opensearch

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"myai-knowledge/internal/registry"
)

var metadataKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

const (
	MaxBatch       = 200      // 单批最多写入的切片数。
	maxTextBytes   = 16 << 10 // 单个切片检索文本的字节上限。
	maxResponse    = 2 << 20  // Bulk/Search/管理响应的字节读取上限。
	requestTimeout = 15 * time.Second
)

var indexName = regexp.MustCompile(`^bm25_chunks_[a-z0-9_]{1,96}$`)

// Config 是运维提供的服务端连接配置，不能由搜索请求指定。
type Config struct {
	Endpoint  string // OpenSearch 服务根地址；非回环地址必须使用 HTTPS。
	Index     string // 预先确定的具体 BM25 物理索引名称。
	Username  string // 可选 Basic Auth 用户名；使用认证时必须与密码同时提供。
	Password  string // 可选 Basic Auth 密码；使用认证时必须与用户名同时提供。
	CACertPEM []byte // 可选的额外 PEM 根 CA；用于验证内部 HTTPS 证书，空值使用系统根证书。
}

// BM25 管理一个确定的 Analyzer Profile 池，不拥有业务权限及发布状态。
type BM25 struct {
	*indexClient
}

// indexClient 共享物理索引传输和响应校验，不绑定任何一种召回策略。
type indexClient struct {
	config Config
	client *http.Client
}

// Projection 是一个待写入的检索投影。正文引用仍从权威存储回查。
type Projection struct {
	WriteVersion          int64               `json:"-"`                                 // 正式发布的单调写版本；评测投影为零。
	ID                    string              `json:"-"`                                 // 切片标识，对应 OpenSearch _id。
	SpaceID               string              `json:"space_id"`                          // 所属空间。
	KBID                  string              `json:"kb_id"`                             // 所属知识库。
	VersionID             string              `json:"version_id"`                        // 所属文档版本。
	Text                  string              `json:"text,omitempty"`                    // 切片检索文本；撤下屏障不含正文。
	Revision              int                 `json:"chunk_revision,omitempty"`          // 正式人工修订号，初始切片可省略。
	Tags                  []string            `json:"tags,omitempty"`                    // 文档标签精确过滤字段。
	MetadataAttributes    []MetadataAttribute `json:"metadata_attributes,omitempty"`     // 有界 nested 类型化元数据筛选字段。
	MetadataVersion       int                 `json:"metadata_version,omitempty"`        // 与过滤值一致的权威文档版本。
	MetadataSchemaVersion int                 `json:"metadata_schema_version,omitempty"` // 与类型化字段一致的知识库 Schema 版本。
	VisibleFrom           int64               `json:"visible_from,omitempty"`            // 开始可见的发布序号；撤下屏障缺省。
	VisibleTo             int64               `json:"visible_to,omitempty"`              // 结束可见的发布序号，不含此值；0 表示无上界。
	tombstone             bool                // 仅限清理适配器使用，禁止记录进入任何可见区间。
}

// MetadataAttribute 是固定索引 mapping 中的一个有类型自定义筛选值。
type MetadataAttribute struct {
	Key     string   `json:"key"`                     // Schema 或内置元数据中的稳定字段键。
	Type    string   `json:"type"`                    // keyword、number、date 或 boolean。
	Keyword *string  `json:"value_keyword,omitempty"` // keyword 类型的精确匹配值。
	Number  *float64 `json:"value_number,omitempty"`  // number 类型的有限数值。
	Date    *string  `json:"value_date,omitempty"`    // date 类型的 YYYY-MM-DD 值。
	Boolean *bool    `json:"value_boolean,omitempty"` // boolean 类型的值。
}

// Query 限定一次单库 BM25 召回，空间、库和序号应由调用方受信状态提供。
type Query struct {
	SpaceID string // 已授权空间标识。
	KBID    string // 已授权知识库标识。
	Seq     int64  // PostgreSQL 发布序号或评测快照序号。
	Text    string // 需要分析的检索文本，不接受查询 DSL。
	Limit   int    // 最多返回的候选数，1 至 100。
}

// Hit 只返回候选标识及原始 BM25 得分，不能直接用作用户可见引用。
type Hit struct {
	ID       string  // 切片标识。
	Score    float64 // OpenSearch 返回的得分。
	Revision int     // 0 表示未标注修订号的原始切片。
}

// NewBM25 校验配置并创建带超时的连接；不访问网络或创建索引。
func NewBM25(cfg Config) (*BM25, error) {
	client, err := newIndexClient(cfg, indexName)
	if err != nil {
		return nil, err
	}
	return &BM25{indexClient: client}, nil
}

func newIndexClient(cfg Config, names *regexp.Regexp) (*indexClient, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(cfg.Endpoint, "#") ||
		(u.Scheme == "http" && (!net.ParseIP(u.Hostname()).IsLoopback() || len(cfg.CACertPEM) > 0)) || !names.MatchString(cfg.Index) ||
		(cfg.Username == "") != (cfg.Password == "") {
		return nil, errors.New("OpenSearch 连接或索引配置无效")
	}
	cfg.Endpoint = strings.TrimSuffix(u.String(), "/")
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if len(cfg.CACertPEM) > 0 {
		// 1. 在系统信任链基础上追加受控部署 CA，保留证书主机名校验。
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(cfg.CACertPEM) {
			return nil, errors.New("OpenSearch CA 证书格式无效")
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	return &indexClient{config: cfg, client: &http.Client{
		Transport: transport, Timeout: requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// CreateIndex 创建 CJK v1 物理索引；只有全部主分片就绪才返回成功，不接管同名旧索引。
func (b *BM25) CreateIndex(ctx context.Context) error {
	const mapping = `{"settings":{"number_of_shards":1,"number_of_replicas":0},"mappings":{"dynamic":"strict","properties":{"space_id":{"type":"keyword"},"kb_id":{"type":"keyword"},"version_id":{"type":"keyword"},"text":{"type":"text","analyzer":"cjk","similarity":"BM25"},"chunk_revision":{"type":"integer"},"visible_from":{"type":"long"},"visible_to":{"type":"long"},"tags":{"type":"keyword"},"metadata_version":{"type":"integer"},"metadata_schema_version":{"type":"integer"},"metadata_attributes":{"type":"nested","properties":{"key":{"type":"keyword"},"type":{"type":"keyword"},"value_keyword":{"type":"keyword"},"value_number":{"type":"double"},"value_date":{"type":"date","format":"strict_date"},"value_boolean":{"type":"boolean"}}}}}}`
	var result struct {
		Acknowledged       bool   `json:"acknowledged"`        // 集群已确认创建。
		ShardsAcknowledged bool   `json:"shards_acknowledged"` // 分片已就绪。
		Index              string `json:"index"`               // 创建的具体索引名。
	}
	if err := b.request(ctx, http.MethodPut, "/"+b.config.Index, "application/json", strings.NewReader(mapping), &result); err != nil {
		return err
	}
	if !result.Acknowledged || !result.ShardsAcknowledged || result.Index != b.config.Index {
		return errors.New("OpenSearch 未确认 BM25 索引就绪")
	}
	return nil
}

// BulkIndex 以切片 ID 覆盖同一投影，等待刷新并逐项验收；不推进任何发布序号。
func (b *BM25) BulkIndex(ctx context.Context, rows []Projection) error {
	// 1. 校验本批全部数据后再发请求，避免输入错误造成部分写入。
	if len(rows) == 0 || len(rows) > MaxBatch {
		return errors.New("BM25 投影批次大小无效")
	}
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		validContent := row.VisibleFrom > 0 && (row.VisibleTo == 0 || row.VisibleTo > row.VisibleFrom) &&
			len(row.Text) <= maxTextBytes && utf8.ValidString(row.Text) && strings.TrimSpace(row.Text) != ""
		if row.tombstone {
			validContent = row.WriteVersion > 0 && row.VisibleFrom == 0 && row.VisibleTo == 0 && row.Text == ""
		}
		if !validIndexMetadata(row.Tags, row.MetadataAttributes, row.MetadataVersion, row.MetadataSchemaVersion) ||
			!validID(row.ID) || !validID(row.SpaceID) || !validID(row.KBID) || !validID(row.VersionID) || seen[row.ID] || !validContent {
			return errors.New("BM25 投影字段无效")
		}
		seen[row.ID] = true
		meta := map[string]any{"_id": row.ID}
		if row.WriteVersion > 0 {
			meta["version"], meta["version_type"] = row.WriteVersion, "external_gte"
		}
		if err := encoder.Encode(map[string]any{"index": meta}); err != nil {
			return errors.New("无法编码 BM25 投影操作")
		}
		if err := encoder.Encode(row); err != nil {
			return errors.New("无法编码 BM25 投影正文")
		}
	}
	// 2. Bulk HTTP 成功不代表项目成功；核对 ID、索引、状态及分片失败。
	var result bulkResponse
	if err := b.request(ctx, http.MethodPost, "/"+b.config.Index+"/_bulk?refresh=wait_for", "application/x-ndjson", &body, &result); err != nil {
		return err
	}
	if result.Errors == nil || len(result.Items) != len(rows) {
		return errors.New("OpenSearch Bulk 返回的项目不完整")
	}
	for i, item := range result.Items {
		action := item.Index
		if action.ID != rows[i].ID || action.Index != b.config.Index || (action.Status != 200 && action.Status != 201) || action.Shards == nil || action.Shards.Failed != 0 || action.Shards.Successful < 1 {
			return fmt.Errorf("OpenSearch Bulk 第 %d 项未确认成功（状态 %d）", i+1, action.Status)
		}
	}
	if *result.Errors {
		return errors.New("OpenSearch 报告 Bulk 存在失败")
	}
	return nil
}

func writeMetadataUpdates(ctx context.Context, index *indexClient, rows []Projection) error {
	if len(rows) < 1 || len(rows) > MaxBatch {
		return errors.New("文档元数据投影批次大小无效")
	}
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if !validID(row.ID) || seen[row.ID] || row.MetadataVersion < 1 || row.MetadataSchemaVersion < 1 || !validIndexMetadata(row.Tags, row.MetadataAttributes, row.MetadataVersion, row.MetadataSchemaVersion) {
			return errors.New("文档元数据投影字段无效")
		}
		seen[row.ID] = true
		if err := encoder.Encode(map[string]any{"update": map[string]any{"_id": row.ID, "retry_on_conflict": 3}}); err != nil {
			return errors.New("无法编码文档元数据投影操作")
		}
		if row.MetadataSchemaVersion < 1 {
			return errors.New("文档元数据投影缺少 Schema 版本")
		}
		script := map[string]any{"lang": "painless", "source": `if (ctx._source.metadata_schema_version == null || params.schema_version > ctx._source.metadata_schema_version || (params.schema_version == ctx._source.metadata_schema_version && (ctx._source.metadata_version == null || params.metadata_version >= ctx._source.metadata_version))) { ctx._source.tags=params.tags; ctx._source.metadata_attributes=params.metadata_attributes; ctx._source.metadata_version=params.metadata_version; ctx._source.metadata_schema_version=params.schema_version; } else { ctx.op='none'; }`,
			"params": map[string]any{"tags": row.Tags, "metadata_attributes": row.MetadataAttributes, "metadata_version": row.MetadataVersion, "schema_version": row.MetadataSchemaVersion}}
		if err := encoder.Encode(map[string]any{"script": script}); err != nil {
			return errors.New("无法编码文档元数据投影字段")
		}
	}
	var result bulkResponse
	if err := index.request(ctx, http.MethodPost, "/"+index.config.Index+"/_bulk?refresh=wait_for", "application/x-ndjson", &body, &result); err != nil {
		return err
	}
	if result.Errors == nil || len(result.Items) != len(rows) || *result.Errors {
		return errors.New("OpenSearch 未确认全部文档元数据投影")
	}
	for i, item := range result.Items {
		receipt := item.Update
		if receipt.ID != rows[i].ID || receipt.Index != index.config.Index || receipt.Status != http.StatusOK || receipt.Shards == nil || receipt.Shards.Failed != 0 ||
			(receipt.Shards.Successful < 1 && receipt.Result != "noop") {
			return fmt.Errorf("OpenSearch 第 %d 项元数据投影未确认", i+1)
		}
	}
	return nil
}

func validIndexMetadata(tags []string, attributes []MetadataAttribute, version, schemaVersion int) bool {
	if version < 0 || schemaVersion < 0 || len(tags) > 30 || len(attributes) > 24 || ((version == 0) != (schemaVersion == 0)) {
		return false
	}
	for _, tag := range tags {
		if strings.TrimSpace(tag) == "" || !utf8.ValidString(tag) || utf8.RuneCountInString(tag) > 64 {
			return false
		}
	}
	seen := make(map[string]bool, len(attributes))
	for _, attribute := range attributes {
		if !metadataKeyPattern.MatchString(attribute.Key) || seen[attribute.Key] {
			return false
		}
		seen[attribute.Key] = true
		values := 0
		if attribute.Keyword != nil {
			values++
		}
		if attribute.Number != nil {
			values++
		}
		if attribute.Date != nil {
			values++
		}
		if attribute.Boolean != nil {
			values++
		}
		if values != 1 {
			return false
		}
		switch attribute.Type {
		case "keyword":
			if attribute.Keyword == nil || strings.TrimSpace(*attribute.Keyword) == "" || !utf8.ValidString(*attribute.Keyword) || utf8.RuneCountInString(*attribute.Keyword) > 64 {
				return false
			}
		case "number":
			if attribute.Number == nil || math.IsNaN(*attribute.Number) || math.IsInf(*attribute.Number, 0) {
				return false
			}
		case "date":
			if attribute.Date == nil {
				return false
			}
			if _, err := time.Parse("2006-01-02", *attribute.Date); err != nil {
				return false
			}
		case "boolean":
			if attribute.Boolean == nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}

type shardStatus struct {
	Successful int `json:"successful"` // 成功分片数。
	Failed     int `json:"failed"`     // 失败分片数。
}

type bulkItem struct {
	ID     string       `json:"_id"`     // 回执的切片标识。
	Index  string       `json:"_index"`  // 写入的具体索引名。
	Status int          `json:"status"`  // 单项 HTTP 状态。
	Result string       `json:"result"`  // update 操作结果：updated 或 noop。
	Shards *shardStatus `json:"_shards"` // 成功写项的分片回执。
}

type bulkResponse struct {
	Errors *bool `json:"errors"` // 必须明确返回批量错误状态。
	Items  []struct {
		Index  bulkItem `json:"index"`  // 单项 index 回执。
		Update bulkItem `json:"update"` // 单项 update 回执。
	} `json:"items"` // 与提交顺序对应的所有项目。
}

// Search 按空间、库和可见区间召回候选；拒绝超时及部分分片结果。
func (b *BM25) Search(ctx context.Context, q Query) ([]Hit, error) {
	// 1. 参数作为 JSON 字面量传入，只允许应用层固定查询结构。
	if !validID(q.SpaceID) || !validID(q.KBID) || q.Seq < 0 || q.Limit < 1 || q.Limit > 100 ||
		!utf8.ValidString(q.Text) || utf8.RuneCountInString(q.Text) > 1000 || strings.TrimSpace(q.Text) == "" {
		return nil, errors.New("BM25 查询参数无效")
	}
	if q.Seq == 0 {
		return []Hit{}, nil
	}
	return b.search(ctx, q.Text, q.Limit, append([]any{map[string]any{"term": map[string]string{"space_id": q.SpaceID}}}, kbSnapshotFilter(q.KBID, q.Seq)...))
}

// kbSnapshotFilter 把库 ID 与对应的可见区间绑定，供单库和多库查询复用。
func kbSnapshotFilter(id string, seq int64) []any {
	end := map[string]any{"bool": map[string]any{"minimum_should_match": 1, "should": []any{
		map[string]any{"range": map[string]any{"visible_to": map[string]int64{"gt": seq}}},
		map[string]any{"bool": map[string]any{"must_not": map[string]any{"exists": map[string]string{"field": "visible_to"}}}},
	}}}
	return []any{map[string]any{"term": map[string]string{"kb_id": id}}, map[string]any{"range": map[string]any{"visible_from": map[string]int64{"lte": seq}}}, end}
}

// search 执行应用层构造的过滤条件，仅返回物理索引的候选 ID 及得分。
func (b *BM25) search(ctx context.Context, text string, limit int, filters []any) ([]Hit, error) {
	return b.searchQuery(ctx, limit, map[string]any{"bool": map[string]any{
		"must": map[string]any{"match": map[string]string{"text": text}}, "filter": filters,
	}})
}

// searchQuery 仅返回来自已绑定物理索引的标识、得分和修订号，不返回索引正文。
func (b *indexClient) searchQuery(ctx context.Context, limit int, query any) ([]Hit, error) {
	body, err := json.Marshal(map[string]any{"_source": []string{"chunk_revision"}, "size": limit, "track_total_hits": false, "timeout": "5s",
		"query": query,
	})
	if err != nil {
		return nil, errors.New("无法编码 OpenSearch 查询")
	}
	var result searchResponse
	if err := b.request(ctx, http.MethodPost, "/"+b.config.Index+"/_search?allow_partial_search_results=false", "application/json", bytes.NewReader(body), &result); err != nil {
		return nil, err
	}
	// 2. 只接收指定索引的候选标识，正文及权限必须在权威存储再检查。
	if result.TimedOut == nil || *result.TimedOut || result.Shards == nil || result.Shards.Failed != 0 ||
		result.Shards.Successful < 1 || result.Hits == nil || result.Hits.Items == nil || len(*result.Hits.Items) > limit {
		return nil, errors.New("OpenSearch 未返回完整检索结果")
	}
	out := make([]Hit, 0, len(*result.Hits.Items))
	seen := make(map[string]bool, len(*result.Hits.Items))
	for _, hit := range *result.Hits.Items {
		if hit.Index != b.config.Index || !validID(hit.ID) || seen[hit.ID] || hit.Source.Revision < 0 || hit.Score == nil || math.IsNaN(*hit.Score) || math.IsInf(*hit.Score, 0) {
			return nil, errors.New("OpenSearch 返回无效检索候选")
		}
		seen[hit.ID] = true
		out = append(out, Hit{ID: hit.ID, Score: *hit.Score, Revision: hit.Source.Revision})
	}
	return out, nil
}

type searchHit struct {
	ID     string   `json:"_id"`    // 候选切片标识。
	Index  string   `json:"_index"` // 候选所属物理索引。
	Score  *float64 `json:"_score"` // BM25 得分，空值不是有效候选。
	Source struct {
		Revision int `json:"chunk_revision"` // 候选正文代次，不读取索引正文。
	} `json:"_source"`
}

type searchResponse struct {
	TimedOut *bool        `json:"timed_out"` // 查询是否超时。
	Shards   *shardStatus `json:"_shards"`   // 查询分片状态。
	Hits     *struct {
		Items *[]searchHit `json:"hits"` // 排序后的候选数组，必须存在。
	} `json:"hits"` // 搜索结果容器。
}

// DropEvaluationIndex 清理本次评测专用索引，禁止用它删除常规索引。
func (b *BM25) DropEvaluationIndex(ctx context.Context) error {
	if !strings.HasPrefix(b.config.Index, "bm25_chunks_eval_cjk_v1_") {
		return errors.New("仅允许清理评测索引")
	}
	var result struct {
		Acknowledged bool `json:"acknowledged"` // 集群已确认删除。
	}
	if err := b.request(ctx, http.MethodDelete, "/"+b.config.Index, "", nil, &result); err != nil {
		return err
	}
	if !result.Acknowledged {
		return errors.New("OpenSearch 未确认清理评测索引")
	}
	return nil
}

// request 将错误归约为脱敏状态，不返回依赖响应正文、查询或连接凭证。
func (b *indexClient) request(ctx context.Context, method, path, contentType string, body io.Reader, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, b.config.Endpoint+path, body)
	if err != nil {
		return errors.New("无法创建 OpenSearch 请求")
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if b.config.Username != "" {
		req.SetBasicAuth(b.config.Username, b.config.Password)
	}
	response, err := b.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("OpenSearch 连接失败或请求超时")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		return registry.ErrLimited
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("OpenSearch 请求失败（状态 %d）", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse || json.Unmarshal(data, result) != nil {
		return errors.New("OpenSearch 响应无效或超限")
	}
	return nil
}

// validID 限定投影标识的大小及字符范围，接受 UUID 及评测用 ID。
func validID(id string) bool {
	if id == "" || len(id) > 96 {
		return false
	}
	for _, ch := range id {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
			return false
		}
	}
	return true
}
