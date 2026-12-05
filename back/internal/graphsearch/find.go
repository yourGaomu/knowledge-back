package graphsearch

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/registry"
)

const maxDictionaryNames = 4096

type cachedDictionary struct {
	generation int64       // Neo4j 每次接受新来源纪元后增加的库代次。
	settings   int64       // 当前 PostgreSQL 图谱抽取设置版本。
	sequence   int64       // 当前权威知识库发布序号。
	dictionary *Dictionary // 用规范实体名构造的不可变自动机。
	truncated  bool        // 输入名称达到预算。
}

type dictionaryQuery struct {
	Space    string `json:"space"`    // 空间 UUID。
	KB       string `json:"kb"`       // 库 UUID。
	ID       string `json:"id"`       // 确定性的图库范围节点 UUID。
	Settings int64  `json:"settings"` // 此库当前抽取设置版本。
	Sequence int64  `json:"sequence"` // 此库当前可见发布序号。
	Limit    int    `json:"limit"`    // 词典上限加一，用于报告截断。
}

const dictionaryGeneration = `OPTIONAL MATCH (scope:KnowledgeGraphScope {id:$id})
RETURN coalesce(scope.generation,0) AS generation`

const dictionaryNames = `MATCH (n:KnowledgeEntity {space_id:$space,kb_id:$kb,active:true})
MATCH (n)-[:KNOWLEDGE_EDGE]-(fact:KnowledgeFact)-[:KNOWLEDGE_EVIDENCE]->(e:KnowledgeGraphEvidence)
WHERE e.space_id=$space AND e.kb_id=$kb AND e.settings_version=$settings
  AND e.visible_from<=$sequence AND (e.visible_to IS NULL OR e.visible_to>$sequence)
WITH DISTINCT n,fact,e
WITH n,CASE
  WHEN n.id=fact.subject_id AND n.id=fact.object_id THEN coalesce(e.subject_aliases,[])+coalesce(e.object_aliases,[])
  WHEN n.id=fact.subject_id THEN coalesce(e.subject_aliases,[])
  ELSE coalesce(e.object_aliases,[])
END AS aliases
UNWIND [n.normalized_name]+aliases AS name
RETURN DISTINCT n.id AS entity_id,name ORDER BY entity_id,name LIMIT $limit`

func (n *neo4j) dictionary(ctx context.Context, space, kb string, settings, sequence int64) (cachedDictionary, error) {
	p := dictionaryQuery{Space: space, KB: kb, ID: graphID("scope", space, kb), Settings: settings, Sequence: sequence, Limit: maxDictionaryNames + 1}
	// 1. 先读取范围代次，复用未变更词典。写入和清理均在同一 Neo4j 事务内增加代次。
	response, err := execute(ctx, n, graphRequest[dictionaryQuery]{Statement: dictionaryGeneration, Parameters: &p, AccessMode: "Read"})
	if err != nil {
		return cachedDictionary{}, err
	}
	var generation int64
	if !slices.Equal(response.Data.Fields, []string{"generation"}) || len(response.Data.Values) != 1 || len(response.Data.Values[0]) != 1 ||
		json.Unmarshal(response.Data.Values[0][0], &generation) != nil || generation < 0 {
		return cachedDictionary{}, errRemote
	}
	flightKey := p.ID + ":" + strconv.FormatInt(settings, 10) + ":" + strconv.FormatInt(sequence, 10) + ":" + strconv.FormatInt(generation, 10)
	n.cacheMu.Lock()
	entry, ok := n.cache[p.ID]
	if ok && entry.generation == generation && entry.settings == settings && entry.sequence == sequence {
		n.touchDictionaryCacheLocked(p.ID)
		n.cacheMu.Unlock()
		return entry, nil
	}
	if flight := n.flights[flightKey]; flight != nil {
		n.cacheMu.Unlock()
		select {
		case <-ctx.Done():
			return cachedDictionary{}, ctx.Err()
		case <-flight.done:
			return flight.entry, flight.err
		}
	}
	flight := &dictionaryFlight{done: make(chan struct{})}
	n.flights[flightKey] = flight
	n.cacheMu.Unlock()

	// 2. 同一库代次只允许一个请求加载词典，其他并发查询等待并复用不可变结果。
	entry, loadErr := n.loadDictionary(ctx, p, generation)
	n.cacheMu.Lock()
	if loadErr == nil {
		n.putDictionaryCacheLocked(p.ID, entry)
	}
	flight.entry, flight.err = entry, loadErr
	delete(n.flights, flightKey)
	close(flight.done)
	n.cacheMu.Unlock()
	return entry, loadErr
}

// touchDictionaryCacheLocked 将命中项移至 LRU 队尾；调用者必须持有 cacheMu。
func (n *neo4j) touchDictionaryCacheLocked(id string) {
	// 1. 缓存容量固定较小，线性调整最近使用顺序可避免引入第二种可变索引状态。
	for index, cachedID := range n.cacheOrder {
		if cachedID == id {
			copy(n.cacheOrder[index:], n.cacheOrder[index+1:])
			n.cacheOrder[len(n.cacheOrder)-1] = id
			return
		}
	}
}

// putDictionaryCacheLocked 有界写入字典并拒绝迟到旧快照覆盖新代次；调用者必须持有 cacheMu。
func (n *neo4j) putDictionaryCacheLocked(id string, entry cachedDictionary) {
	// 1. 已有新设置、更新代次或更新发布序号时保留该缓存，仅刷新访问顺序。
	if current, exists := n.cache[id]; exists {
		// 并发加载期间若已有更新代次完成，旧请求不得覆盖新缓存。
		if current.settings > entry.settings ||
			(current.settings == entry.settings && current.generation > entry.generation) ||
			(current.settings == entry.settings && current.generation == entry.generation && current.sequence > entry.sequence) {
			n.touchDictionaryCacheLocked(id)
			return
		}
		n.cache[id] = entry
		n.touchDictionaryCacheLocked(id)
		return
	}
	// 2. 达到固定容量时仅淘汰最久未访问项，再插入当前不可变快照。
	if len(n.cache) >= maxDictionaryCaches && len(n.cacheOrder) > 0 {
		evicted := n.cacheOrder[0]
		n.cacheOrder = n.cacheOrder[1:]
		delete(n.cache, evicted)
	}
	n.cache[id] = entry
	n.cacheOrder = append(n.cacheOrder, id)
}

func (n *neo4j) loadDictionary(ctx context.Context, p dictionaryQuery, generation int64) (cachedDictionary, error) {
	// 1. 只取当前发布序号和抽取配置可见的词典名称，远端响应体及名称数量均有限。
	response, err := executeBounded(ctx, n, graphRequest[dictionaryQuery]{Statement: dictionaryNames, Parameters: &p, AccessMode: "Read"}, 4<<20)
	if err != nil {
		return cachedDictionary{}, err
	}
	if !slices.Equal(response.Data.Fields, []string{"entity_id", "name"}) || len(response.Data.Values) > p.Limit {
		return cachedDictionary{}, errRemote
	}
	rows := response.Data.Values
	names := make([]Name, 0, min(len(rows), maxDictionaryNames))
	for _, row := range rows[:min(len(rows), maxDictionaryNames)] {
		var name Name
		if len(row) != 2 || json.Unmarshal(row[0], &name.Entity) != nil || json.Unmarshal(row[1], &name.Text) != nil {
			return cachedDictionary{}, errRemote
		}
		names = append(names, name)
	}
	// 2. 自动机按节点预算构造，超限明确失败，不缓存半截词典。
	dictionary, err := NewDictionary(names)
	if err != nil {
		return cachedDictionary{}, err
	}
	return cachedDictionary{generation: generation, settings: p.Settings, sequence: p.Sequence,
		dictionary: dictionary, truncated: len(rows) > maxDictionaryNames}, nil
}

type findScope struct {
	KB       string   `json:"kb"`       // 已授权知识库 UUID。
	Seq      int64    `json:"seq"`      // 当前知识库发布序号。
	Settings int64    `json:"settings"` // 当前抽取配置版本。
	Seeds    []string `json:"seeds"`    // 本地词典命中的实体 UUID。
}

type findParams struct {
	Space  string      `json:"space"`  // 已授权空间 UUID。
	Scopes []findScope `json:"scopes"` // 限域的发布和抽取快照。
	Limit  int         `json:"limit"`  // 返回证据上限加一。
}

const findStatement = `UNWIND $scopes AS scope
UNWIND scope.seeds AS seedID
MATCH (seed:KnowledgeEntity {id:seedID,space_id:$space,kb_id:scope.kb,active:true})
WITH scope,seed,COLLECT {
  MATCH (seed)-[:KNOWLEDGE_EDGE]-(fact:KnowledgeFact)
  WHERE fact.space_id=$space AND fact.kb_id=scope.kb AND fact.active=true
  RETURN DISTINCT fact LIMIT 65
} AS facts
WITH scope,seed,CASE WHEN size(facts)>64 THEN [null] ELSE facts END AS facts
UNWIND facts AS fact
CALL (scope,fact) {
  OPTIONAL MATCH (a:KnowledgeEntity)-[:KNOWLEDGE_EDGE]->(fact)-[:KNOWLEDGE_EDGE]->(b:KnowledgeEntity)
  WHERE a.id=fact.subject_id AND b.id=fact.object_id AND a.space_id=$space AND b.space_id=$space
    AND a.kb_id=scope.kb AND b.kb_id=scope.kb
  WITH a,b,fact
  WHERE a IS NOT NULL OR fact IS NULL
  OPTIONAL MATCH (fact)-[:KNOWLEDGE_EVIDENCE]->(e:KnowledgeGraphEvidence)
  WHERE e.space_id=$space AND e.kb_id=scope.kb AND e.settings_version=scope.settings
    AND e.visible_from<=scope.seq AND (e.visible_to IS NULL OR e.visible_to>scope.seq)
  WITH a,b,e,fact WHERE e IS NOT NULL OR fact IS NULL
  RETURN a,b,e LIMIT 9
}
WITH scope,seed,fact,collect({a:a,b:b,e:e}) AS rows
WITH scope,seed,CASE WHEN fact IS NULL OR size(rows)>8 THEN [{a:null,b:null,e:null}] ELSE rows END AS rows,fact
UNWIND rows AS row
WITH scope, fact, row, count(DISTINCT seed) AS hits
RETURN CASE WHEN row.e IS NULL THEN [] ELSE [row.e.id,fact.id,row.a.normalized_name,fact.predicate,row.b.normalized_name,scope.kb,
  row.e.version_id,row.e.chunk_id,row.e.revision,row.e.visible_from,row.e.settings_version,row.e.start_rune,row.e.end_rune,hits] END AS evidence
ORDER BY row.e IS NULL DESC,hits DESC,row.e.id ASC LIMIT $limit`

type findResult struct {
	rows      []governance.GraphEvidenceCandidate // 仍需权威回查的事实证据。
	truncated bool                                // 词典或一跳候选触及预算。
}

// FindGraph 在本地按授权库词典匹配问句，并以固定参数执行 Neo4j 一跳查询。返回有限候选与截断状态。
func (n *neo4j) FindGraph(ctx context.Context, q governance.GraphQuery) ([]governance.GraphEvidenceCandidate, bool, error) {
	res, err := registry.Run(ctx, n.monitor, false, nil, func(ctx context.Context) (findResult, error) {
		return n.find(ctx, q)
	})
	return res.rows, res.truncated, err
}

func (n *neo4j) find(ctx context.Context, q governance.GraphQuery) (res findResult, err error) {
	if !canonicalID(q.Space) || len(q.Scopes) < 1 || len(q.Scopes) > governance.SearchMaxKBs || q.Limit < 1 || q.Limit > governance.SearchMaxHits {
		return res, errInput
	}
	// 1. 查询先在 Go 匹配规范名。分库取种子，最多检查 40 个实体。
	p := findParams{Space: q.Space, Limit: q.Limit + 21}
	remaining := 40
	for _, kb := range slices.Sorted(maps.Keys(q.Scopes)) {
		scope := q.Scopes[kb]
		if !canonicalID(kb) || scope.Sequence < 0 || scope.Settings < 2 {
			return res, errInput
		}
		if scope.Sequence == 0 {
			continue
		}
		if remaining == 0 {
			res.truncated = true
			break
		}
		entry, err := n.dictionary(ctx, q.Space, kb, scope.Settings, scope.Sequence)
		if err != nil {
			return res, err
		}
		res.truncated = res.truncated || entry.truncated
		seeds := entry.dictionary.Match(q.Text, min(remaining, 8))
		if len(seeds) > 0 {
			p.Scopes = append(p.Scopes, findScope{KB: kb, Seq: scope.Sequence, Settings: scope.Settings, Seeds: seeds})
			remaining -= len(seeds)
		}
	}
	if len(p.Scopes) == 0 {
		return res, nil
	}
	// 2. Neo4j 仅接收实体 UUID 和库快照，结果逐字段检查后交给 PostgreSQL 复核。
	response, err := executeBounded(ctx, n, graphRequest[findParams]{Statement: findStatement, Parameters: &p, AccessMode: "Read"}, 256<<10)
	if err != nil || !slices.Equal(response.Data.Fields, []string{"evidence"}) || len(response.Data.Values) > p.Limit {
		return res, errRemote
	}
	for _, row := range response.Data.Values {
		var fields []json.RawMessage
		if len(row) != 1 || json.Unmarshal(row[0], &fields) != nil || fields == nil {
			return findResult{}, errRemote
		}
		if len(fields) == 0 || len(res.rows) == q.Limit {
			res.truncated = true
			continue
		}
		e, err := decodeEvidence(fields)
		if err != nil {
			return findResult{}, err
		}
		res.rows = append(res.rows, e)
	}
	return res, nil
}

func decodeEvidence(fields []json.RawMessage) (e governance.GraphEvidenceCandidate, err error) {
	values := []any{&e.ID, &e.Relation, &e.Subject, &e.RelationType, &e.Object, &e.KB, &e.Version, &e.Chunk, &e.Revision, &e.Sequence, &e.Settings, &e.Start, &e.End, &e.SeedMatches}
	if len(fields) != len(values) {
		return e, errRemote
	}
	for i, value := range values {
		if string(fields[i]) == "null" || json.Unmarshal(fields[i], value) != nil {
			return e, errRemote
		}
	}
	return e, nil
}
