package graphsearch

import (
	"context"
	"encoding/json"
	"slices"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/registry"
)

type browseParams struct {
	Space    string `json:"space"`    // 权威空间 UUID。
	KB       string `json:"kb"`       // 权威知识库 UUID。
	Settings int64  `json:"settings"` // 当前抽取配置版本。
	Seq      int64  `json:"seq"`      // 当前库发布序号。
	Version  string `json:"version"`  // 可选的文档生效版本 UUID。
	After    string `json:"after"`    // 已扫描的最后一个证据 UUID。
	Relation string `json:"relation"` // 可选单条关系 UUID。
	Entity   string `json:"entity"`   // 可选的规范实体名称。
	Limit    int    `json:"limit"`    // 每页返回上限加一。
}

type entityBrowseParams struct {
	Space    string `json:"space"`    // 已核权空间 UUID。
	KB       string `json:"kb"`       // 已核权知识库 UUID。
	Settings int64  `json:"settings"` // 当前抽取配置版本。
	Seq      int64  `json:"seq"`      // 当前发布序号。
	After    string `json:"after"`    // 上一实体 UUID。
	Query    string `json:"query"`    // 可选规范名子串。
	Limit    int    `json:"limit"`    // 页面预算加一。
}

const entityBrowseStatement = `MATCH (n:KnowledgeEntity {space_id:$space,kb_id:$kb,active:true})
WHERE n.id > $after AND (n.normalized_name CONTAINS $query OR EXISTS {
  MATCH (n)-[:KNOWLEDGE_EDGE]-(fact:KnowledgeFact {space_id:$space,kb_id:$kb,active:true})-[:KNOWLEDGE_EVIDENCE]->(e:KnowledgeGraphEvidence)
  WHERE e.space_id=$space AND e.kb_id=$kb AND e.settings_version=$settings
    AND e.visible_from<=$seq AND (e.visible_to IS NULL OR e.visible_to>$seq)
  WITH fact,e,CASE
    WHEN n.id=fact.subject_id AND n.id=fact.object_id THEN coalesce(e.subject_aliases,[])+coalesce(e.object_aliases,[])
    WHEN n.id=fact.subject_id THEN coalesce(e.subject_aliases,[])
    ELSE coalesce(e.object_aliases,[])
  END AS values
  UNWIND values AS alias
  WITH alias
  WHERE alias CONTAINS $query
  RETURN alias LIMIT 1
})
WITH n ORDER BY n.id LIMIT $limit
RETURN n.id AS id,n.normalized_name AS name,COLLECT {
  MATCH (n)-[:KNOWLEDGE_EDGE]-(fact:KnowledgeFact {space_id:$space,kb_id:$kb,active:true})-[:KNOWLEDGE_EVIDENCE]->(e:KnowledgeGraphEvidence)
  WHERE e.space_id=$space AND e.kb_id=$kb AND e.settings_version=$settings
    AND e.visible_from<=$seq AND (e.visible_to IS NULL OR e.visible_to>$seq)
  WITH n,fact,e,CASE
    WHEN n.id=fact.subject_id AND n.id=fact.object_id THEN coalesce(e.subject_aliases,[])+coalesce(e.object_aliases,[])
    WHEN n.id=fact.subject_id THEN coalesce(e.subject_aliases,[])
    ELSE coalesce(e.object_aliases,[])
  END AS values
  UNWIND values AS alias
  MATCH (a:KnowledgeEntity {space_id:$space,kb_id:$kb,id:fact.subject_id}),(b:KnowledgeEntity {space_id:$space,kb_id:$kb,id:fact.object_id})
  WITH DISTINCT n,alias,e,fact,a,b ORDER BY alias,e.id
  WITH n,alias,head(collect([e.id,fact.id,a.normalized_name,fact.predicate,b.normalized_name,e.kb_id,e.version_id,e.chunk_id,
    e.revision,e.visible_from,e.settings_version,e.start_rune,e.end_rune,1])) AS evidence
  RETURN [n.id,alias]+evidence AS alias_evidence ORDER BY alias_evidence[1] LIMIT 33
} AS aliases,COLLECT {
  MATCH (n)-[:KNOWLEDGE_EDGE]-(fact:KnowledgeFact {space_id:$space,kb_id:$kb,active:true})-[:KNOWLEDGE_EVIDENCE]->(e:KnowledgeGraphEvidence)
  WHERE e.space_id=$space AND e.kb_id=$kb AND e.settings_version=$settings
    AND e.visible_from<=$seq AND (e.visible_to IS NULL OR e.visible_to>$seq)
  MATCH (a:KnowledgeEntity {space_id:$space,kb_id:$kb,id:fact.subject_id}),(b:KnowledgeEntity {space_id:$space,kb_id:$kb,id:fact.object_id})
  RETURN DISTINCT [e.id,fact.id,a.normalized_name,fact.predicate,b.normalized_name,e.kb_id,e.version_id,e.chunk_id,
     e.revision,e.visible_from,e.settings_version,e.start_rune,e.end_rune,1] AS evidence LIMIT 8
} AS evidence ORDER BY id`

// ScanEntities 在单库内按名称和标识分页读取候选实体。每项至多携带八份待回查证据。
func (n *neo4j) ScanEntities(ctx context.Context, scope governance.DocumentScope, snapshot governance.GraphSearchScope, after, query string, limit int) ([]governance.GraphEntityCandidate, error) {
	if !canonicalID(scope.Space) || !canonicalID(scope.KB) || snapshot.Sequence < 1 || snapshot.Settings < 2 ||
		(after != "" && !canonicalID(after)) || limit < 1 || limit > governance.SearchMaxHits || len(query) > 1024 {
		return nil, errInput
	}
	p := entityBrowseParams{Space: scope.Space, KB: scope.KB, Settings: snapshot.Settings, Seq: snapshot.Sequence, After: after, Query: query, Limit: limit + 1}
	return registry.Run(ctx, n.monitor, false, nil, func(ctx context.Context) ([]governance.GraphEntityCandidate, error) {
		// 1. 固定语句仅扫描当前作用域并限制返回体积。
		response, err := executeBounded(ctx, n, graphRequest[entityBrowseParams]{Statement: entityBrowseStatement, Parameters: &p, AccessMode: "Read"}, 1<<20)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(response.Data.Fields, []string{"id", "name", "aliases", "evidence"}) || len(response.Data.Values) > p.Limit {
			return nil, errRemote
		}
		out := make([]governance.GraphEntityCandidate, 0, len(response.Data.Values))
		for _, row := range response.Data.Values {
			var item governance.GraphEntityCandidate
			var aliases, facts [][]json.RawMessage
			if len(row) != 4 || json.Unmarshal(row[0], &item.ID) != nil || json.Unmarshal(row[1], &item.Name) != nil ||
				json.Unmarshal(row[2], &aliases) != nil || json.Unmarshal(row[3], &facts) != nil || len(aliases) > 33 || len(facts) > 8 {
				return nil, errRemote
			}
			item.AliasesTruncated = len(aliases) > 32
			for _, fields := range aliases[:min(len(aliases), 32)] {
				var alias governance.GraphAliasCandidate
				if len(fields) != 16 || json.Unmarshal(fields[0], &alias.EntityID) != nil || json.Unmarshal(fields[1], &alias.Name) != nil {
					return nil, errRemote
				}
				evidence, err := decodeEvidence(fields[2:])
				if err != nil {
					return nil, err
				}
				alias.Evidence = evidence
				item.Aliases = append(item.Aliases, alias)
			}
			for _, fact := range facts {
				e, err := decodeEvidence(fact)
				if err != nil {
					return nil, err
				}
				item.Evidence = append(item.Evidence, e)
			}
			out = append(out, item)
		}
		return out, nil
	})
}

const browseStatement = `MATCH (e:KnowledgeGraphEvidence {space_id:$space,kb_id:$kb})
WHERE e.id>$after AND e.settings_version=$settings AND e.visible_from<=$seq
  AND (e.visible_to IS NULL OR e.visible_to>$seq) AND ($version='' OR e.version_id=$version)
MATCH (fact:KnowledgeFact {space_id:$space,kb_id:$kb,active:true})-[:KNOWLEDGE_EVIDENCE]->(e)
WHERE $relation='' OR fact.id=$relation
MATCH (a:KnowledgeEntity {space_id:$space,kb_id:$kb,id:fact.subject_id})-[:KNOWLEDGE_EDGE]->(fact)
      -[:KNOWLEDGE_EDGE]->(b:KnowledgeEntity {space_id:$space,kb_id:$kb,id:fact.object_id})
WHERE $entity='' OR a.normalized_name=$entity OR b.normalized_name=$entity
RETURN [e.id,fact.id,a.normalized_name,fact.predicate,b.normalized_name,$kb,
  e.version_id,e.chunk_id,e.revision,e.visible_from,e.settings_version,e.start_rune,e.end_rune,1] AS evidence
ORDER BY e.id LIMIT $limit`

// ScanEvidence 按作用域和固定排序读取下一页候选，只返回证据定位及关系元数据，正文由调用方回查。
func (n *neo4j) ScanEvidence(ctx context.Context, scope governance.DocumentScope, snapshot governance.GraphSearchScope, version string, f governance.GraphBrowse) ([]governance.GraphEvidenceCandidate, error) {
	// 1. 校验请求范围并把所有过滤条件作为参数传递。
	if !canonicalID(scope.Space) || !canonicalID(scope.KB) || snapshot.Sequence < 1 || snapshot.Settings < 2 ||
		(version != "" && !canonicalID(version)) || (f.After != "" && !canonicalID(f.After)) || (f.Relation != "" && !canonicalID(f.Relation)) ||
		f.Limit < 1 || f.Limit > governance.SearchMaxHits || len(f.Entity) > 1024 {
		return nil, errInput
	}
	p := browseParams{Space: scope.Space, KB: scope.KB, Settings: snapshot.Settings, Seq: snapshot.Sequence, Version: version,
		After: f.After, Relation: f.Relation, Entity: f.Entity, Limit: f.Limit + 1}
	return registry.Run(ctx, n.monitor, false, nil, func(ctx context.Context) ([]governance.GraphEvidenceCandidate, error) {
		// 2. 限定返回预算并严格解码证据行。
		response, err := executeBounded(ctx, n, graphRequest[browseParams]{Statement: browseStatement, Parameters: &p, AccessMode: "Read"}, 256<<10)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(response.Data.Fields, []string{"evidence"}) || len(response.Data.Values) > p.Limit {
			return nil, errRemote
		}
		out := make([]governance.GraphEvidenceCandidate, 0, len(response.Data.Values))
		for _, row := range response.Data.Values {
			var fields []json.RawMessage
			if len(row) != 1 || json.Unmarshal(row[0], &fields) != nil {
				return nil, errRemote
			}
			evidence, err := decodeEvidence(fields)
			if err != nil {
				return nil, err
			}
			out = append(out, evidence)
		}
		return out, nil
	})
}
