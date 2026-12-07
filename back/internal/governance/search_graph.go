package governance

import (
	"context"
	"maps"
	"slices"
	"strings"

	"myai-knowledge/internal/graphlex"
)

// GraphSearchScope 是已授权知识库的当前发布与抽取配置快照。
type GraphSearchScope struct {
	Sequence int64 // 当前知识库发布序号。
	Settings int64 // 当前图谱抽取配置版本。
}

// GraphQuery 限定图谱适配器读取的空间、知识库和证据范围。
type GraphQuery struct {
	Space  string                      // 已授权空间 UUID。
	Scopes map[string]GraphSearchScope // 按授权 KB UUID 保存的快照。
	Text   string                      // 本地匹配实体的问句，禁止发送给 Neo4j 或模型。
	Limit  int                         // 有界关系证据候选数。
}

// GraphEvidenceCandidate 是未经 PostgreSQL 权威复核的单条关系证据。
type GraphEvidenceCandidate struct {
	ID           string // 图谱证据 UUID，供管理端游标分页使用。
	Relation     string // 有向关系 UUID。
	Subject      string // 候选起点实体名称。
	RelationType string // 候选关系名称。
	Object       string // 候选终点实体名称。
	KB           string // 候选知识库 UUID。
	Version      string // 候选文档版本 UUID。
	Chunk        string // 候选切片 UUID。
	Revision     int    // 证据对应的切片修订号。
	Sequence     int64  // 来源文档生效发布序号。
	Settings     int64  // 生成该证据时使用的图谱抽取配置版本。
	SeedMatches  int    // 匹配该证据的种子数，1 至 40。
	Start        int    // 证据在当前切片的起始字符位置（含）。
	End          int    // 证据在当前切片的结束字符位置（不含）。
}

// GraphSearchIndex 提供有界的一跳证据查询，仅返回待复核候选。
type GraphSearchIndex interface {
	// FindGraph 接收已核权快照和问句，返回候选及是否触及查询预算。
	FindGraph(context.Context, GraphQuery) ([]GraphEvidenceCandidate, bool, error)
}

// GraphMatch 是带 PostgreSQL 当前来源的一条有向关系证据。
type GraphMatch struct {
	Relation     string        // 关系 UUID，可用于客户端去重。
	Subject      string        // 证据关联的起点实体。
	RelationType string        // 证据关联的关系名称。
	Object       string        // 证据关联的终点实体。
	Passage      SearchPassage // 权威来源、修订号及定位；Text 仅包含该证据区间。
	Start        int           // 证据在完整切片正文中的起始字符位置。
	End          int           // 证据在完整切片正文中的结束字符位置。
}

// GraphResult 包含按有界一跳搜索顺序返回的有效证据。
type GraphResult struct {
	Matches   []GraphMatch // 已复核的关系证据，允许为空。
	Truncated bool         // 是否触及候选、扩展或响应条数限制。
}

// GraphBrowse 描述按证据 UUID 排序的单库浏览请求。筛选条件均可以留空。
type GraphBrowse struct {
	After    string // 上一页处理的最后一条证据 UUID。
	Document string // 可选的当前文档 UUID，由应用层解析成生效版本。
	Relation string // 可选的关系 UUID，限制为一条关系的来源。
	Entity   string // 可选的实体规范名称，精确匹配任一端点。
	Limit    int    // 每页探测候选数，1–50。
}

// GraphBrowseIndex 提供与查询独立的分页扫描，读取已授权的单库及可选已验证文档版本。
type GraphBrowseIndex interface {
	// ScanEvidence 接收作用域、发布和配置快照、可选来源版本及筛选，按证据 UUID 返回至多 Limit+1 个候选。
	ScanEvidence(context.Context, DocumentScope, GraphSearchScope, string, GraphBrowse) ([]GraphEvidenceCandidate, error)
	// ScanEntities 输入授权库、当前快照、上一实体 UUID、名称过滤及条数，返回实体及有限候选证据。
	ScanEntities(context.Context, DocumentScope, GraphSearchScope, string, string, int) ([]GraphEntityCandidate, error)
}

type GraphEntityCandidate struct {
	ID               string                   // 实体 UUID。
	Name             string                   // 当前规范名。
	Evidence         []GraphEvidenceCandidate // 用于确认该实体当前可见的一小组来源证据。
	Aliases          []GraphAliasCandidate    // 每个模型建议别名及其有界来源证据。
	AliasesTruncated bool                     // Neo4j 返回的别名候选是否触及条数上限。
}

type GraphAliasCandidate struct {
	EntityID string                 // 声称拥有该别名的实体 UUID，返回前复核。
	Name     string                 // 同一来源证据明确支持的别名文本。
	Evidence GraphEvidenceCandidate // 别名出现并与规范名共现的来源候选。
}

type GraphEntityItem struct {
	ID               string   `json:"id"`                // 库内实体 UUID。
	Name             string   `json:"name"`              // 可用于精确浏览关联证据的规范名称。
	Aliases          []string `json:"aliases"`           // 经过来源与权限复核的别名。
	AliasesTruncated bool     `json:"aliases_truncated"` // 别名数超过单实体响应上限时为 true。
}

type GraphEntityPage struct {
	Items []GraphEntityItem `json:"items"`       // 有当前证据的实体。
	Next  *string           `json:"next_cursor"` // 末页为 null。
}

// BrowseGraphEntities 按名称和游标读取已授权库的实体，只返回仍有当前 PostgreSQL 来源的条目。
func (s *SearchService) BrowseGraphEntities(ctx context.Context, secret string, scope DocumentScope, after, query string, limit int) (GraphEntityPage, error) {
	out := GraphEntityPage{Items: []GraphEntityItem{}}
	index, ok := s.Graph.(GraphBrowseIndex)
	if !ok {
		return out, ErrSearchUnavailable
	}
	if !kbUUID(scope.Space) || !kbUUID(scope.KB) || (after != "" && !kbUUID(after)) || !kbText(query, 256) || limit < 1 || limit > SearchMaxHits {
		return out, ErrValidation
	}
	scope.Space, scope.KB, after = strings.ToLower(scope.Space), strings.ToLower(scope.KB), strings.ToLower(after)
	query = graphlex.Normalize(query)
	// 1. 先核对库的内容权限和抽取设置，再请求候选实体。
	var before searchScopeSnapshot
	err := s.readGraphSnapshot(ctx, secret, scope, func(_ KBReader, snapshot searchScopeSnapshot) error { before = snapshot; return nil })
	if err != nil || before.graph[scope.KB].Sequence == 0 {
		return out, err
	}
	rows, err := index.ScanEntities(ctx, scope, before.graph[scope.KB], after, query, limit)
	if err != nil || len(rows) > limit+1 {
		return out, ErrSearchUnavailable
	}
	for _, row := range rows {
		if !kbUUID(row.ID) || row.ID != strings.ToLower(row.ID) || row.ID <= after || len(row.Evidence) > 8 ||
			len(row.Aliases) > 33 {
			return out, ErrSearchUnavailable
		}
		after = row.ID
	}
	if len(rows) > limit {
		next := rows[limit-1].ID
		out.Next = &next
		rows = rows[:limit]
	}
	// 2. 将有界证据批量回查 PostgreSQL。每个实体须至少有一项当前有效证据。
	err = s.readGraphSnapshot(ctx, secret, scope, func(r KBReader, snapshot searchScopeSnapshot) error {
		if !before.matches(snapshot) {
			return ErrSearchChanged
		}
		var candidates []GraphEvidenceCandidate
		for _, row := range rows {
			candidates = append(candidates, row.Evidence...)
			for _, alias := range row.Aliases {
				candidates = append(candidates, alias.Evidence)
			}
		}
		if len(candidates) == 0 {
			return nil
		}
		passages, err := r.SearchPassages(ctx, scope.Space, []string{scope.KB}, graphCandidateIDs(candidates))
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Name == "" || !kbText(row.Name, 256) {
				continue
			}
			entityVisible := false
			for _, candidate := range row.Evidence {
				if candidate.Subject != row.Name && candidate.Object != row.Name {
					continue
				}
				if _, ok := verifiedGraphPassage(snapshot.graph, passages, candidate); ok {
					entityVisible = true
					break
				}
			}
			if !entityVisible {
				continue
			}
			aliases := make([]string, 0, min(len(row.Aliases), 32))
			seenAliases := make(map[string]struct{}, len(row.Aliases))
			matched := query == "" || strings.Contains(graphlex.Normalize(row.Name), query)
			for _, alias := range row.Aliases {
				name := graphlex.Normalize(alias.Name)
				if alias.EntityID != row.ID || !kbText(alias.Name, 256) || name == "" || name == graphlex.Normalize(row.Name) ||
					(alias.Evidence.Subject != row.Name && alias.Evidence.Object != row.Name) {
					continue
				}
				passage, ok := verifiedGraphPassage(snapshot.graph, passages, alias.Evidence)
				if !ok {
					continue
				}
				runes := []rune(passage.Text)
				if alias.Evidence.End > len(runes) || alias.Evidence.Start < 0 ||
					!strings.Contains(graphlex.Normalize(string(runes[alias.Evidence.Start:alias.Evidence.End])), name) {
					continue
				}
				if query != "" && strings.Contains(name, query) {
					matched = true
				}
				if _, duplicate := seenAliases[name]; duplicate {
					continue
				}
				seenAliases[name] = struct{}{}
				if len(aliases) < 32 {
					aliases = append(aliases, name)
				}
			}
			if !matched {
				continue
			}
			slices.Sort(aliases)
			out.Items = append(out.Items, GraphEntityItem{ID: row.ID, Name: row.Name, Aliases: aliases,
				AliasesTruncated: row.AliasesTruncated || len(seenAliases) > 32})
		}
		return nil
	})
	if err != nil {
		return GraphEntityPage{}, err
	}
	return out, nil
}

// GraphEvidencePage 包含经权威复核的关系证据及当前范围可使用的下一页。
type GraphEvidencePage struct {
	Items   []GraphMatch  // 通过权威验证的关系与原文证据，允许为空页。
	Next    *string       // 末页为空；空页仍可能有下一页。
	Version string        // 限定文档时生效版本 UUID，未发布或整库浏览为空。
	Status  string        // 限定文档时的抽取状态，整库浏览为空。
	Failure *GraphFailure // 限定文档且存在未恢复的失败时返回脱敏原因。
}

// BrowseGraph 接收已登录会话、空间/库和浏览参数，返回真实关系证据及游标。
func (s *SearchService) BrowseGraph(ctx context.Context, secret string, scope DocumentScope, f GraphBrowse) (GraphEvidencePage, error) {
	out := GraphEvidencePage{Items: []GraphMatch{}}
	index, ok := s.Graph.(GraphBrowseIndex)
	if !ok {
		return out, ErrSearchUnavailable
	}
	for _, id := range []string{f.After, f.Document, f.Relation} {
		if id != "" && !kbUUID(id) {
			return out, ErrValidation
		}
	}
	if !kbUUID(scope.Space) || !kbUUID(scope.KB) || f.Limit < 1 || f.Limit > SearchMaxHits || !kbText(f.Entity, 256) {
		return out, ErrValidation
	}
	scope.Space, scope.KB = strings.ToLower(scope.Space), strings.ToLower(scope.KB)
	f.After, f.Relation, f.Document = strings.ToLower(f.After), strings.ToLower(f.Relation), strings.ToLower(f.Document)
	f.Entity = graphlex.Normalize(f.Entity)
	// 1. 先查库权限和生效版本，文档撤下时只返回其状态。
	var before searchScopeSnapshot
	err := s.readGraphSnapshot(ctx, secret, scope, func(r KBReader, snapshot searchScopeSnapshot) error {
		before = snapshot
		var err error
		out.Version, out.Status, err = readGraphDocument(ctx, r, scope, f.Document)
		if err != nil {
			return err
		}
		return out.readFailure(ctx, r, scope)
	})
	if err != nil || (f.Document != "" && out.Version == "") || before.graph[scope.KB].Sequence == 0 {
		return out, err
	}
	rows, err := index.ScanEvidence(ctx, scope, before.graph[scope.KB], out.Version, f)
	if err != nil || len(rows) > f.Limit+1 {
		return out, ErrSearchUnavailable
	}
	after := f.After
	for _, row := range rows {
		if !kbUUID(row.ID) || row.ID != strings.ToLower(row.ID) || row.ID <= after {
			return out, ErrSearchUnavailable
		}
		after = row.ID
	}
	if len(rows) > f.Limit {
		next := rows[f.Limit-1].ID
		out.Next = &next
		rows = rows[:f.Limit]
	}
	// 2. 证据和文档状态用返回前的授权快照，过期关系即使仍在图库也不会返回。
	err = s.readGraphSnapshot(ctx, secret, scope, func(r KBReader, snapshot searchScopeSnapshot) error {
		if !before.matches(snapshot) {
			return ErrSearchChanged
		}
		version, status, err := readGraphDocument(ctx, r, scope, f.Document)
		if err != nil {
			return err
		}
		if version != out.Version {
			return ErrSearchChanged
		}
		out.Status = status
		if err := out.readFailure(ctx, r, scope); err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		passages, err := r.SearchPassages(ctx, scope.Space, []string{scope.KB}, graphCandidateIDs(rows))
		if err != nil {
			return err
		}
		for _, row := range rows {
			p, ok := verifiedGraphPassage(snapshot.graph, passages, row)
			if !ok || (version != "" && p.Version != version) ||
				(f.Relation != "" && row.Relation != f.Relation) ||
				(f.Entity != "" && row.Subject != f.Entity && row.Object != f.Entity) {
				continue
			}
			out.Items = append(out.Items, graphMatch(row, p))
		}
		return nil
	})
	if err != nil {
		return GraphEvidencePage{}, err
	}
	return out, nil
}

// readFailure 读取当前已核权文档失败原因，浏览整库或当前状态正常时省略。
func (p *GraphEvidencePage) readFailure(ctx context.Context, r KBReader, scope DocumentScope) error {
	p.Failure = nil
	if p.Version == "" || (p.Status != "failed" && p.Status != "budget_exceeded") {
		return nil
	}
	failure, err := r.GraphFailure(ctx, scope, p.Version)
	if err != nil {
		return err
	}
	if failure.Code != "" {
		p.Failure = &failure
	}
	return nil
}

func readGraphDocument(ctx context.Context, r KBReader, scope DocumentScope, id string) (string, string, error) {
	if id == "" {
		return "", "", nil
	}
	d, err := r.Document(ctx, scope, id)
	if err != nil {
		return "", "", err
	}
	if d.Current == nil || d.Withdrawal != nil {
		return "", "disabled", nil
	}
	return d.Current.ID, d.Current.GraphStatus, nil
}

func (s *SearchService) readGraphSnapshot(ctx context.Context, secret string, scope DocumentScope, fn func(KBReader, searchScopeSnapshot) error) error {
	return s.Auth.kbRead(ctx, secret, scope.Space, func(r KBReader, actor User, m Membership) error {
		snapshot, err := s.searchScopes(ctx, r, scope.Space, actor.ID, m.Role, []string{scope.KB}, SearchChannels{Graph: true}, SearchFilters{})
		if err != nil {
			return err
		}
		return fn(r, snapshot)
	})
}

func graphMatch(candidate GraphEvidenceCandidate, passage SearchPassage) GraphMatch {
	passage.Text = string([]rune(passage.Text)[candidate.Start:candidate.End])
	return GraphMatch{Relation: candidate.Relation, Subject: candidate.Subject, RelationType: candidate.RelationType,
		Object: candidate.Object, Passage: passage, Start: candidate.Start, End: candidate.End}
}

// QueryGraph 以会话或限域 MCP 凭证查询当前空间的单个库。输入自然语言和返回上限，输出可追溯证据。
func (s *SearchService) QueryGraph(ctx context.Context, secret string, scope DocumentScope, query string, limit int) (GraphResult, error) {
	result := GraphResult{Matches: []GraphMatch{}}
	if s.Graph == nil {
		return result, ErrSearchUnavailable
	}
	query = strings.TrimSpace(query)
	if !kbUUID(scope.Space) || !kbUUID(scope.KB) || query == "" || !kbText(query, SearchMaxQuery) || limit < 1 || limit > SearchMaxHits {
		return result, ErrValidation
	}
	scope.Space, scope.KB = strings.ToLower(scope.Space), strings.ToLower(scope.KB)
	// 1. 为授权库读取快照，图数据库调用在事务外完成。
	ids := []string{scope.KB}
	read := func(fn func(KBReader, searchScopeSnapshot) error) error {
		return s.readGraphSnapshot(ctx, secret, scope, fn)
	}
	var before searchScopeSnapshot
	if err := read(func(_ KBReader, snapshot searchScopeSnapshot) error { before = snapshot; return nil }); err != nil {
		return result, err
	}
	if before.graph[scope.KB].Sequence == 0 {
		return result, nil
	}
	candidates, truncated, err := s.Graph.FindGraph(ctx, GraphQuery{Space: scope.Space, Scopes: before.graph, Text: query, Limit: SearchMaxHits})
	if err != nil || len(candidates) > SearchMaxHits {
		return result, ErrSearchUnavailable
	}
	// 2. 在返回事实和正文前重查权限、图谱设置及证据来源。变化时要求重试。
	err = read(func(r KBReader, after searchScopeSnapshot) error {
		if !before.matches(after) {
			return ErrSearchChanged
		}
		keys := graphCandidateIDs(candidates)
		if len(keys) == 0 {
			return nil
		}
		passages, err := r.SearchPassages(ctx, scope.Space, ids, keys)
		if err != nil {
			return err
		}
		seen := make(map[[2]string]bool, len(candidates))
		for _, candidate := range candidates {
			passage, ok := verifiedGraphPassage(after.graph, passages, candidate)
			id := [2]string{candidate.Relation, candidate.Chunk}
			if !ok || seen[id] {
				continue
			}
			seen[id] = true
			if len(result.Matches) == limit {
				truncated = true
				break
			}
			result.Matches = append(result.Matches, graphMatch(candidate, passage))
		}
		return nil
	})
	if err != nil {
		return GraphResult{}, err
	}
	result.Truncated = truncated
	return result, nil
}

func graphCandidateIDs(candidates []GraphEvidenceCandidate) []string {
	set := make(map[string]struct{}, len(candidates))
	for _, row := range candidates {
		if kbUUID(row.Chunk) {
			set[row.Chunk] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(set))
}

func verifiedGraphPassage(scopes map[string]GraphSearchScope, passages map[string]SearchPassage, candidate GraphEvidenceCandidate) (SearchPassage, bool) {
	p, ok := passages[candidate.Chunk]
	scope, scoped := scopes[candidate.KB]
	if !ok || !scoped || p.KB != candidate.KB || p.Version != candidate.Version || p.Revision != candidate.Revision ||
		p.PublishedSeq != candidate.Sequence || candidate.Sequence < 1 || candidate.Sequence > scope.Sequence || candidate.Settings != scope.Settings ||
		!kbUUID(candidate.Relation) || !kbText(candidate.Subject, 256) || !kbText(candidate.Object, 256) || !kbText(candidate.RelationType, 128) ||
		candidate.Subject == "" || candidate.Object == "" || candidate.RelationType == "" || candidate.Start < 0 || candidate.End <= candidate.Start || candidate.SeedMatches < 1 || candidate.SeedMatches > 40 {
		return SearchPassage{}, false
	}
	runes := []rune(p.Text)
	if candidate.End > len(runes) {
		return SearchPassage{}, false
	}
	text := graphlex.Normalize(string(runes[candidate.Start:candidate.End]))
	subject, object := graphlex.Normalize(candidate.Subject), graphlex.Normalize(candidate.Object)
	return p, subject != "" && object != "" && strings.Contains(text, subject) && strings.Contains(text, object)
}
