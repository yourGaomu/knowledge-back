// Package graphsearch 提供按权威快照限定的 Neo4j 证据召回。
package graphsearch

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/registry"
)

const Neo4jEvidence = "neo4j_evidence"
const maxDictionaryCaches = 12
const graphReadTimeout = 6 * time.Second

var (
	databaseName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	errConfig    = errors.New("图谱连接或配置无效")
	errInput     = errors.New("图谱操作的作用域或输入无效")
	errRemote    = errors.New("图谱数据库响应无效或操作未完成")
)

type Config struct {
	Endpoint  string // 平台配置的 Neo4j Query API 根地址；远端使用 HTTPS。
	Database  string // 平台指定的数据库名，不来自查询参数。
	Username  string // 按调用用途配置的独立账号；实际权限由 Neo4j 版本与账号角色决定。
	Password  string // Neo4j 账号凭证，不进入错误或日志。
	CACertPEM []byte // 可选的额外 PEM 根 CA；用于验证内部 HTTPS 证书。
}

type Query struct {
	Space     string              // 已授权空间 UUID。
	Sequences map[string]int64    // 各已授权 KB 的当前发布序号。
	Seeds     map[string][]string // 按 KB 划分的候选实体 UUID，来自当前活跃词典。
	Withdrawn []string            // 需要立即从召回排除的版本 UUID。
	Limit     int                 // 返回待回查候选数上限。
}

type Channel interface {
	governance.GraphSearchIndex
	governance.GraphBrowseIndex
	// Check 对固定数据库执行只读常量查询，不读取任何知识内容。
	Check(context.Context) error
	// Recall 输入带空间、库和发布快照的已验证种子，只返回证据切片标识及修订号。
	Recall(context.Context, Query) ([]governance.SearchCandidate, error)
}

// NewRegistry 注册 Neo4j 证据通道。仅已启用图谱的应用层才能为已授权快照调用该通道。
func NewRegistry() (*registry.Registry[Config, Channel], error) {
	return registry.New(registry.Entry[Config, Channel]{ID: Neo4jEvidence, Build: newNeo4j, Spec: registry.Spec{
		Version: 1, Capability: "graph_recall", Health: registry.DependencyProbe,
		Fields: []registry.Field{{Name: "endpoint", Type: "string", Required: true, Rule: "Query API 根地址，非回环必须 HTTPS"},
			{Name: "database", Type: "string", Required: true, Rule: "运维指定的数据库名称"},
			{Name: "username", Type: "string", Required: true, Rule: "查询用途账号；数据库权限由 Neo4j 版本和账号角色决定"},
			{Name: "password", Type: "string", Required: true, Secret: true, Rule: "数据库凭证"}},
		Limits: registry.Limits{Timeout: graphReadTimeout, MaxInFlight: 8, PerSecond: 16, Burst: 16,
			InputBudget: "最多 40 个种子、有界一跳扩展，响应最多 64 KiB"}}})
}

type neo4j struct {
	callURL    string                       // 由平台端点与数据库组合的固定 Query API 地址。
	cfg        Config                       // 受信连接配置。
	client     *http.Client                 // 关闭代理和重定向的传输。
	monitor    *registry.Monitor            // 同一图谱工厂的保护与计数。
	cacheMu    sync.Mutex                   // 保护单实例的有界实体词典。
	cache      map[string]cachedDictionary  // 由库作用域和图谱代次隔离。
	cacheOrder []string                     // 最近使用顺序，超过上限时淘汰最久未用词典。
	flights    map[string]*dictionaryFlight // 合并相同库代次的并发词典加载。
}

type dictionaryFlight struct {
	done  chan struct{}    // 词典加载完成通知。
	entry cachedDictionary // 加载成功的不可变词典快照。
	err   error            // 仅包含稳定、脱敏错误类别。
}

func newNeo4j(_ context.Context, cfg Config, monitor *registry.Monitor) (Channel, error) {
	return openNeo4j(cfg, monitor, graphReadTimeout)
}

func openNeo4j(cfg Config, monitor *registry.Monitor, timeout time.Duration) (*neo4j, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && (u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback())) ||
		u.User != nil || u.Opaque != "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(cfg.Endpoint, "#%\\") ||
		(u.Scheme == "http" && len(cfg.CACertPEM) > 0) || !databaseName.MatchString(cfg.Database) || cfg.Username == "" || cfg.Password == "" {
		return nil, errConfig
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if len(cfg.CACertPEM) > 0 {
		// 1. 在系统信任链上追加部署提供的内部根 CA，不关闭证书主机名校验。
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(cfg.CACertPEM) {
			return nil, errConfig
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	return &neo4j{callURL: strings.TrimRight(u.String(), "/") + "/db/" + cfg.Database + "/query/v2", cfg: cfg, monitor: monitor,
		cache: make(map[string]cachedDictionary), flights: make(map[string]*dictionaryFlight),
		client: &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

type graphScope struct {
	KB    string   `json:"kb"`    // 授权库 UUID。
	Seq   int64    `json:"seq"`   // 该库自己的发布序号。
	Seeds []string `json:"seeds"` // 去重后的实体候选，不接受查询表达式。
}

type recallParams struct {
	Space     string       `json:"space"`     // 权威空间作用域。
	Scopes    []graphScope `json:"scopes"`    // 每库独立的实体和发布快照。
	Withdrawn []string     `json:"withdrawn"` // 排除的文档版本。
	Limit     int          `json:"limit"`     // 最终候选截断。
}

type graphRequest[P any] struct {
	Statement  string `json:"statement"`            // 适配器定义的固定 Cypher。
	Parameters *P     `json:"parameters,omitempty"` // 当前固定语句的参数；常量探针不传参数。
	AccessMode string `json:"accessMode"`           // Read 或 Write，按适配器用途固定。
}

type graphResponse struct {
	Data *struct {
		Fields []string            `json:"fields"` // 切片 UUID、修订号和相关种子数。
		Values [][]json.RawMessage `json:"values"` // 每项仅包含固定三个值。
	} `json:"data"` // Neo4j 未使用 Jolt 的结果封装。
	Errors []json.RawMessage `json:"errors"` // 只检查是否失败，不暴露具体错误值。
}

// recallStatement 先取最多 65 个关系探针，超过 64 的 Hub 不扩展；每事实最多回查 8 份证据。
const recallStatement = `UNWIND $scopes AS scope
UNWIND scope.seeds AS seedID
MATCH (seed:KnowledgeEntity {space_id:$space, kb_id:scope.kb, id:seedID, active:true})
WITH scope, seed, COLLECT {
  MATCH (seed)-[:KNOWLEDGE_EDGE]-(fact:KnowledgeFact)
  RETURN fact LIMIT 65
} AS facts
WHERE size(facts) <= 64
UNWIND facts AS fact
WITH scope, seed, fact WHERE fact.space_id = $space AND fact.kb_id = scope.kb AND fact.active = true
WITH scope, seed, COLLECT {
  MATCH (fact)-[:KNOWLEDGE_EVIDENCE]->(e:KnowledgeGraphEvidence)
  RETURN e LIMIT 9
} AS evidenceRows
WHERE size(evidenceRows) <= 8
UNWIND evidenceRows AS evidence
WITH seed, evidence WHERE evidence.space_id = $space AND evidence.kb_id = scope.kb
  AND evidence.visible_from <= scope.seq AND (evidence.visible_to IS NULL OR evidence.visible_to > scope.seq)
  AND NOT evidence.version_id IN $withdrawn
RETURN evidence.chunk_id AS chunk_id, evidence.revision AS revision, count(DISTINCT seed) AS matches
ORDER BY matches DESC, chunk_id ASC LIMIT $limit`

func (n *neo4j) Recall(ctx context.Context, q Query) ([]governance.SearchCandidate, error) {
	return registry.Run(ctx, n.monitor, false, func(err error) registry.Outcome {
		if errors.Is(err, errInput) {
			return registry.Invalid
		}
		return registry.Failed
	}, func(ctx context.Context) ([]governance.SearchCandidate, error) { return n.recall(ctx, q) })
}

func (n *neo4j) Check(ctx context.Context) error {
	_, err := registry.Run(ctx, n.monitor, true, nil, func(ctx context.Context) (struct{}, error) {
		result, err := execute(ctx, n, graphRequest[recallParams]{Statement: "RETURN 1 AS ready", AccessMode: "Read"})
		if err == nil && (!slices.Equal(result.Data.Fields, []string{"ready"}) || len(result.Data.Values) != 1 || len(result.Data.Values[0]) != 1 || string(result.Data.Values[0][0]) != "1") {
			err = errRemote
		}
		return struct{}{}, err
	})
	return err
}

func (n *neo4j) recall(ctx context.Context, q Query) ([]governance.SearchCandidate, error) {
	// 1. 校验作用域、种子及总预算；不允许调用者修改 Cypher 或查询其他数据库。
	p, err := recallParameters(q)
	if err != nil {
		return nil, err
	}
	if len(p.Scopes) == 0 {
		return []governance.SearchCandidate{}, nil
	}
	result, err := execute(ctx, n, graphRequest[recallParams]{Statement: recallStatement, Parameters: &p, AccessMode: "Read"})
	if err != nil {
		return nil, err
	}
	if !slices.Equal(result.Data.Fields, []string{"chunk_id", "revision", "matches"}) || len(result.Data.Values) > q.Limit {
		return nil, errRemote
	}
	// 2. 只返回有界证据标识，不把 Neo4j 当作正文或授权的权威来源。
	out := make([]governance.SearchCandidate, 0, len(result.Data.Values))
	seen := make(map[string]bool, len(result.Data.Values))
	for _, row := range result.Data.Values {
		var id string
		var rev, matches int
		if len(row) != 3 || json.Unmarshal(row[0], &id) != nil || !canonicalID(id) || seen[id] || json.Unmarshal(row[1], &rev) != nil || rev < 1 ||
			json.Unmarshal(row[2], &matches) != nil || matches < 1 || matches > 40 {
			return nil, errRemote
		}
		seen[id] = true
		out = append(out, governance.SearchCandidate{ID: id, Score: float64(matches), Revision: rev})
	}
	return out, nil
}

func execute[P any](ctx context.Context, n *neo4j, query graphRequest[P]) (result graphResponse, err error) {
	return executeBounded(ctx, n, query, 64<<10)
}

func executeBounded[P any](ctx context.Context, n *neo4j, query graphRequest[P], maxBytes int64) (result graphResponse, err error) {
	body, err := json.Marshal(query)
	if err != nil {
		return result, errInput
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.callURL, bytes.NewReader(body))
	if err != nil {
		return result, errConfig
	}
	req.SetBasicAuth(n.cfg.Username, n.cfg.Password)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, errRemote
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return result, registry.ErrLimited
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || resp.StatusCode != http.StatusAccepted || int64(len(data)) > maxBytes || json.Unmarshal(data, &result) != nil ||
		len(result.Errors) != 0 || result.Data == nil || result.Data.Values == nil {
		return result, errRemote
	}
	return result, nil
}

func recallParameters(q Query) (recallParams, error) {
	p := recallParams{Space: q.Space, Withdrawn: append([]string{}, q.Withdrawn...), Limit: q.Limit, Scopes: []graphScope{}}
	if !canonicalID(q.Space) || len(q.Sequences) < 1 || len(q.Sequences) > governance.SearchMaxKBs || len(q.Seeds) > len(q.Sequences) || len(q.Withdrawn) > 2000 ||
		q.Limit < 1 || q.Limit > governance.SearchMaxHits {
		return p, errInput
	}
	for _, id := range q.Withdrawn {
		if !canonicalID(id) {
			return p, errInput
		}
	}
	for kb, sequence := range q.Sequences {
		if !canonicalID(kb) || sequence < 1 {
			return p, errInput
		}
	}
	total := 0
	for _, kb := range slices.Sorted(maps.Keys(q.Seeds)) {
		seq := q.Sequences[kb]
		if seq < 1 || len(q.Seeds[kb]) > 8 {
			return p, errInput
		}
		ids := slices.Compact(slices.Sorted(slices.Values(q.Seeds[kb])))
		for _, id := range ids {
			if !canonicalID(id) {
				return p, errInput
			}
		}
		total += len(ids)
		if total > 40 {
			return p, errInput
		}
		if len(ids) != 0 {
			p.Scopes = append(p.Scopes, graphScope{KB: kb, Seq: seq, Seeds: ids})
		}
	}
	return p, nil
}

func canonicalID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}
