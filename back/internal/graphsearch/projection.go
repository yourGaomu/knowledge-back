package graphsearch

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/graphlex"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/registry"
)

const Neo4jProjection = "neo4j_projection"

// Projection 是应用层按权威来源和写入纪元构造的单切片图谱投影。
type Projection struct {
	Space           string               // 所属空间 UUID。
	KB              string               // 所属知识库 UUID。
	Version         string               // 来源文档版本 UUID。
	Chunk           string               // 来源切片 UUID。
	Revision        int                  // 当前切片正文修订号，从 1 开始。
	Epoch           int64                // 应用层为该来源分配的单调递增写入纪元。
	SettingsVersion int64                // 此证据使用的图谱设置版本；适配器独立测试可为 0。
	VisibleFrom     int64                // 证据生效的知识库发布序号；清理时为 0。
	Text            string               // 当前修订原文，仅在 Go 内用于证据复验，最多 16 KiB。
	Facts           []modelprovider.Fact // 抽取候选，最多 32 条。空集合清空该切片旧投影。
}

// Projector 写入有出处且可独立移除的图谱投影。
type Projector interface {
	governance.GraphProjectionTarget
	// Check 输入调用上下文，返回数据库只读探针结果；启动时另行检查部署约束。
	Check(context.Context) error
	// Replace 输入单切片来源、纪元和可选事实。返回是否接受了新纪元；重复和迟到任务返回 false。
	// 无效输入不发请求。远端失败可由调用方用同一纪元重试，授权及任务结算由应用层负责。
	Replace(context.Context, Projection) (bool, error)
}

// WriteGraphSource 将应用层复核后的快照映射成图谱投影。入参为单个来源及事实，返回远端错误或幂等成功。
func (n *neo4j) WriteGraphSource(ctx context.Context, work governance.GraphWork, facts []modelprovider.Fact) error {
	_, err := n.Replace(ctx, Projection{Space: work.Scope.Space, KB: work.Scope.KB, Version: work.Version, Chunk: work.Chunk,
		Revision: work.Revision, Epoch: work.Epoch, SettingsVersion: work.SettingsVersion, VisibleFrom: work.VisibleFrom, Text: work.Text, Facts: facts})
	return err
}

// NewProjectionRegistry 注册使用独立写入账号的图谱适配器。入参无，返回注册表或声明校验错误。
func NewProjectionRegistry() (*registry.Registry[Config, Projector], error) {
	return registry.New(registry.Entry[Config, Projector]{ID: Neo4jProjection, Build: func(_ context.Context, cfg Config, m *registry.Monitor) (Projector, error) {
		return openNeo4j(cfg, m, governance.GraphProjectionWriteTimeout)
	}, Spec: registry.Spec{
		Version: 1, Capability: "graph_projection", Health: registry.DependencyProbe,
		Fields: []registry.Field{
			{Name: "endpoint", Type: "string", Required: true, Rule: "Query API 根地址，非回环必须 HTTPS"},
			{Name: "database", Type: "string", Required: true, Rule: "预先建立约束的目标数据库"},
			{Name: "username", Type: "string", Required: true, Rule: "图谱投影写入账号"},
			{Name: "password", Type: "string", Required: true, Secret: true, Rule: "数据库凭证"},
		},
		Limits: registry.Limits{Timeout: governance.GraphProjectionWriteTimeout, MaxInFlight: 4, PerSecond: 8, Burst: 16,
			InputBudget: "单切片每次最多 32 条事实，只提交实体、关系及来源坐标"},
	}})
}

type projectedFact struct {
	ID             string   `json:"id"`              // 库内有向事实 UUID。
	SubjectID      string   `json:"subject_id"`      // 库内起点实体 UUID。
	Subject        string   `json:"subject"`         // 经过规范化的起点实体名称。
	SubjectAliases []string `json:"subject_aliases"` // 仅属于本条来源证据的起点别名。
	Predicate      string   `json:"predicate"`       // 经过规范化的关系名称。
	ObjectID       string   `json:"object_id"`       // 库内终点实体 UUID。
	Object         string   `json:"object"`          // 经过规范化的终点实体名称。
	ObjectAliases  []string `json:"object_aliases"`  // 仅属于本条来源证据的终点别名。
	Evidence       string   `json:"evidence"`        // 该切片为该事实提供的独立证据 UUID。
	StartRune      int      `json:"start_rune"`      // 包含此位置的零基字符偏移。
	EndRune        int      `json:"end_rune"`        // 不含此位置的零基字符偏移。
}

type projectionParams struct {
	Space           string          `json:"space"`            // 权威空间 UUID。
	KB              string          `json:"kb"`               // 该空间下知识库 UUID。
	Version         string          `json:"version"`          // 原文版本 UUID。
	Chunk           string          `json:"chunk"`            // 来源切片 UUID。
	Scope           string          `json:"scope"`            // 图谱事务串行化使用的库内锁节点 UUID。
	Source          string          `json:"source"`           // 切片来源节点 UUID，保存最近纪元。
	Revision        int             `json:"revision"`         // 源切片修订号。
	Epoch           int64           `json:"epoch"`            // 投影写入纪元。
	SettingsVersion int64           `json:"settings_version"` // 生成证据时使用的图谱配置版本。
	VisibleFrom     int64           `json:"visible_from"`     // 该证据的最低发布序号。
	Facts           []projectedFact `json:"facts"`            // 已复验的事实及证据位置，清理时为空数组。
}

// replaceStatement 在一次 Neo4j 事务内写入一个来源。上线前需要安装 deploy/neo4j-constraints.cypher。
const replaceStatement = `MERGE (scope:KnowledgeGraphScope {id:$scope})
ON CREATE SET scope.space_id = $space, scope.kb_id = $kb, scope.generation = 0
SET scope.write_lock = true
REMOVE scope.write_lock
WITH scope
MERGE (source:KnowledgeGraphSource {id:$source})
ON CREATE SET source.epoch = 0, source.space_id = $space, source.kb_id = $kb,
  source.version_id = $version, source.chunk_id = $chunk
WITH scope, source, source.epoch < $epoch AS applied
CALL (scope, source, applied) {
  WITH scope, source, applied WHERE applied
  SET scope.generation = coalesce(scope.generation,0) + 1
  WITH source
  OPTIONAL MATCH (source)-[:KNOWLEDGE_GRAPH_SOURCE]->(old:KnowledgeGraphEvidence)<-[:KNOWLEDGE_EVIDENCE]-(oldFact:KnowledgeFact)
  WITH source, collect(DISTINCT old) AS oldEvidence, collect(DISTINCT oldFact) AS oldFacts
  FOREACH (item IN oldEvidence | DETACH DELETE item)
  SET source.epoch = $epoch
  WITH source, oldFacts
  CALL (source) {
    UNWIND $facts AS row
    MERGE (subject:KnowledgeEntity {id:row.subject_id})
    ON CREATE SET subject.space_id = $space, subject.kb_id = $kb, subject.normalized_name = row.subject,
      subject.entity_type = 'untyped', subject.active = true
    MERGE (object:KnowledgeEntity {id:row.object_id})
    ON CREATE SET object.space_id = $space, object.kb_id = $kb, object.normalized_name = row.object,
      object.entity_type = 'untyped', object.active = true
    MERGE (fact:KnowledgeFact {id:row.id})
    ON CREATE SET fact.space_id = $space, fact.kb_id = $kb, fact.predicate = row.predicate, fact.active = true,
      fact.subject_id = row.subject_id, fact.object_id = row.object_id
    MERGE (subject)-[:KNOWLEDGE_EDGE]->(fact)
    MERGE (fact)-[:KNOWLEDGE_EDGE]->(object)
    CREATE (e:KnowledgeGraphEvidence {id:row.evidence, space_id:$space, kb_id:$kb, version_id:$version,
      chunk_id:$chunk, revision:$revision, visible_from:$visible_from, settings_version:$settings_version,
      start_rune:row.start_rune, end_rune:row.end_rune,
      subject_aliases:row.subject_aliases, object_aliases:row.object_aliases})
    CREATE (fact)-[:KNOWLEDGE_EVIDENCE]->(e)<-[:KNOWLEDGE_GRAPH_SOURCE]-(source)
  }
  WITH oldFacts
  UNWIND oldFacts AS oldFact
  WITH oldFact WHERE NOT EXISTS { (oldFact)-[:KNOWLEDGE_EVIDENCE]->(:KnowledgeGraphEvidence) }
  OPTIONAL MATCH (oldFact)-[:KNOWLEDGE_EDGE]-(entity:KnowledgeEntity)
  WITH collect(DISTINCT oldFact) AS orphans, collect(DISTINCT entity) AS entities
  FOREACH (orphan IN orphans | DETACH DELETE orphan)
  WITH entities
  UNWIND entities AS entity
  WITH entity WHERE NOT EXISTS { (entity)-[:KNOWLEDGE_EDGE]-(:KnowledgeFact) }
  DELETE entity
}
RETURN applied`

// Replace 执行单个切片的图谱投影；输入必须由应用层绑定到当前来源，结果为是否写入新纪元。
func (n *neo4j) Replace(ctx context.Context, source Projection) (bool, error) {
	return registry.Run(ctx, n.monitor, false, func(err error) registry.Outcome {
		if errors.Is(err, errInput) {
			return registry.Invalid
		}
		return registry.Failed
	}, func(ctx context.Context) (bool, error) {
		// 1. 复验来源标识与证据位置，只发送图谱所需的参数。
		p, err := projectionParameters(source)
		if err != nil {
			return false, err
		}
		// 2. 同库修改在 Neo4j 内串行结算，旧纪元无法恢复已清理证据。
		result, err := execute(ctx, n, graphRequest[projectionParams]{Statement: replaceStatement, Parameters: &p, AccessMode: "Write"})
		if err != nil {
			return false, err
		}
		if !slices.Equal(result.Data.Fields, []string{"applied"}) || len(result.Data.Values) != 1 || len(result.Data.Values[0]) != 1 {
			return false, errRemote
		}
		var applied *bool
		if json.Unmarshal(result.Data.Values[0][0], &applied) != nil || applied == nil {
			return false, errRemote
		}
		return *applied, nil
	})
}

func projectionParameters(source Projection) (projectionParams, error) {
	var p projectionParams
	if !canonicalID(source.Space) || !canonicalID(source.KB) || !canonicalID(source.Version) || !canonicalID(source.Chunk) ||
		source.Epoch < 1 || source.Revision < 1 || source.VisibleFrom < 0 || source.SettingsVersion < 0 || len(source.Facts) > 32 ||
		len(source.Text) > 16<<10 || !utf8.ValidString(source.Text) || (len(source.Facts) != 0 && source.VisibleFrom < 1) {
		return p, errInput
	}
	// 1. 标识按用途及作用域划分，只在同库内合并同名的未分类实体和有向事实。
	scopeID := graphID("scope", source.Space, source.KB)
	sourceID := graphID("source", scopeID, source.Version, source.Chunk)
	p = projectionParams{Space: source.Space, KB: source.KB, Version: source.Version, Chunk: source.Chunk,
		Scope: scopeID, Source: sourceID, Revision: source.Revision, Epoch: source.Epoch, SettingsVersion: source.SettingsVersion,
		VisibleFrom: source.VisibleFrom, Facts: []projectedFact{}}
	text := []rune(source.Text)
	seen := make(map[string]int, len(source.Facts))
	for _, item := range source.Facts {
		// 2. 源切片必须逐字支持摘录和实体，避免接受凭空生成的证据坐标。
		if !validGraphValue(item.Subject, 256) || !validGraphValue(item.Object, 256) || !validGraphValue(item.Predicate, 128) ||
			!validGraphValue(item.Evidence, 4096) || item.StartRune < 0 || item.EndRune > len(text) || item.EndRune <= item.StartRune ||
			string(text[item.StartRune:item.EndRune]) != item.Evidence || !graphlex.ContainsWhitespace(item.Evidence, item.Subject) || !graphlex.ContainsWhitespace(item.Evidence, item.Object) {
			return projectionParams{}, errInput
		}
		subjectAliases, err := projectedAliases(item.SubjectAliases, item.Subject, item.Evidence)
		if err != nil {
			return projectionParams{}, err
		}
		objectAliases, err := projectedAliases(item.ObjectAliases, item.Object, item.Evidence)
		if err != nil {
			return projectionParams{}, err
		}
		subject, object, predicate := graphlex.Normalize(item.Subject), graphlex.Normalize(item.Object), graphlex.Normalize(item.Predicate)
		subjectID := graphID("entity", scopeID, "untyped", subject)
		objectID := graphID("entity", scopeID, "untyped", object)
		factID := graphID("fact", scopeID, subjectID, predicate, objectID)
		// 3. 同一切片对同一事实只写一份证据，保留最靠前的证据区间。
		row := projectedFact{ID: factID, SubjectID: subjectID, Subject: subject, SubjectAliases: subjectAliases,
			Predicate: predicate, ObjectID: objectID, Object: object, ObjectAliases: objectAliases,
			Evidence: graphID("evidence", sourceID, factID), StartRune: item.StartRune, EndRune: item.EndRune}
		if i, exists := seen[factID]; exists {
			old := p.Facts[i]
			if row.StartRune < old.StartRune || (row.StartRune == old.StartRune && row.EndRune < old.EndRune) {
				p.Facts[i] = row
			}
			continue
		}
		seen[factID] = len(p.Facts)
		p.Facts = append(p.Facts, row)
	}
	return p, nil
}

// projectedAliases 校验模型别名有界且由同一证据支持，返回规范化去重后的别名。
func projectedAliases(input []string, entity, evidence string) ([]string, error) {
	// 1. 拒绝超量候选；短词、过长词及与规范名等价的词不进入查询词典。
	if len(input) > 8 {
		return nil, errInput
	}
	normalizedEvidence := graphlex.Normalize(evidence)
	canonical := graphlex.Normalize(entity)
	aliases := make([]string, 0, len(input))
	seen := make(map[string]struct{}, len(input))
	// 2. 逐项验证格式和来源摘录，规范化后去重并确定性排序。
	for _, raw := range input {
		if !validGraphValue(raw, 256) {
			return nil, errInput
		}
		alias := graphlex.Normalize(raw)
		length := utf8.RuneCountInString(alias)
		if length < 2 || length > 64 || alias == canonical {
			continue
		}
		if !graphlex.ContainsWhitespace(normalizedEvidence, alias) {
			return nil, errInput
		}
		if _, exists := seen[alias]; exists {
			continue
		}
		seen[alias] = struct{}{}
		aliases = append(aliases, alias)
	}
	slices.Sort(aliases)
	return aliases, nil
}

func validGraphValue(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && strings.TrimSpace(s) != ""
}

func graphID(kind string, scope ...string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("myai-knowledge/graph/"+kind+"\x00"+strings.Join(scope, "\x00"))).String()
}
