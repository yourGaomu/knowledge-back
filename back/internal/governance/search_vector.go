package governance

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"time"

	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

// VectorSearchFactory 打开 PostgreSQL 已绑定的向量物理索引，查询时禁止创建或换绑索引。
type VectorSearchFactory interface {
	// OpenVectorSearch 按物理索引名和 UUID、完整 Profile 与已授权模型构造召回端口。
	OpenVectorSearch(ctx context.Context, target string, profile embeddingprofile.Profile, embedder modelprovider.EmbeddingProvider) (VectorSearchIndex, error)
}

type vectorSearchKey struct {
	target string         // 召回使用的物理索引名及 UUID。
	hash   string         // 召回约束的完整 Profile 摘要。
	model  KBModelBinding // 精确到模型、端点版本及空间凭证。
}

type vectorSearchBinding struct {
	key     vectorSearchKey          // 向量通道分组依据，同组共享一次 Embedding。
	rebuild string                   // 权威活动任务 UUID。部署级 Profile 没有任务 UUID。
	profile embeddingprofile.Profile // 用于校验查询向量及索引映射。
}

func (s *SearchService) vectorSearchBinding(ctx context.Context, r KBReader, kb KnowledgeBase) (vectorSearchBinding, error) {
	// 1. 当前生效的每库绑定必须与知识库的 Profile 及物理索引完全一致。
	active, err := activeVectorBinding(ctx, r, kb)
	if err != nil {
		if errors.Is(err, ErrVectorUnavailable) {
			return vectorSearchBinding{}, ErrSearchUnavailable
		}
		return vectorSearchBinding{}, err
	}
	if active != nil {
		if s.VectorFactory == nil || s.Auth.kbModelRuntime == nil {
			return vectorSearchBinding{}, ErrSearchUnavailable
		}
		return vectorSearchBinding{key: vectorSearchKey{target: active.ShadowTarget, hash: active.ProfileHash, model: active.Binding}, rebuild: active.ID, profile: active.Profile}, nil
	}
	// 2. 尚未设置每库模型的知识库按明确的部署绑定执行。已有每库绑定失效时上面的分支会直接拒绝。
	if s.Vector == nil || kb.VectorProfileHash != s.Vector.ProfileHash() {
		return vectorSearchBinding{}, ErrSearchScope
	}
	if kb.PublishedSeq > 0 && kb.VectorTarget != s.Vector.Destination() {
		return vectorSearchBinding{}, ErrSearchUnavailable
	}
	return vectorSearchBinding{key: vectorSearchKey{target: s.Vector.Destination(), hash: kb.VectorProfileHash}}, nil
}

type searchRecallGroup struct {
	vector bool              // 向量组为 true，关键词组为 false。
	scope  map[string]int64  // 当前组允许召回的知识库及生效序号。
	hits   []SearchCandidate // 索引返回的组内排序候选。
}

type vectorRecallGroup struct {
	key      vectorSearchKey                // 相同物理目标和授权模型才共用查询向量。
	profile  embeddingprofile.Profile       // 该组独有的模型向量契约。
	bindings map[string]vectorSearchBinding // 各库在检索开始时的权威绑定。
	sequence map[string]int64               // 该组的有权发布快照。
}

func groupVectorSearch(ids []string, snapshot searchScopeSnapshot, published map[string]int64) []vectorRecallGroup {
	// 1. 按请求所选库顺序形成分组，同一模型 ID 但凭证或目标不同的库不得共用请求。
	groups := make([]vectorRecallGroup, 0, len(ids))
	byKey := make(map[vectorSearchKey]int, len(ids))
	for _, id := range ids {
		seq := published[id]
		if seq == 0 {
			continue
		}
		binding := snapshot.vectors[id]
		i, exists := byKey[binding.key]
		if !exists {
			i = len(groups)
			byKey[binding.key] = i
			groups = append(groups, vectorRecallGroup{key: binding.key, profile: binding.profile,
				bindings: make(map[string]vectorSearchBinding), sequence: make(map[string]int64)})
		}
		groups[i].bindings[id], groups[i].sequence[id] = binding, seq
	}
	return groups
}

func (s *SearchService) recallVectorGroup(ctx context.Context, secret, space, query string, excluded []string, group vectorRecallGroup, filters SearchFilters, limit int) ([]SearchCandidate, error) {
	// 1. 发起模型调用前重验组内知识库资格、模型和发布快照，空库在分组阶段已排除。
	caller := ""
	call := vectorSearchCall{service: s, secret: secret, space: space, group: group, caller: &caller}
	index := s.Vector
	binding, _, err := call.verify(ctx, nil)
	if err != nil {
		return nil, err
	}
	kbIDs := make([]string, 0, len(group.sequence))
	for id := range group.sequence {
		kbIDs = append(kbIDs, id)
	}
	slices.Sort(kbIDs)
	auditBinding := binding
	if auditBinding.Adapter == "" {
		auditBinding.Adapter, auditBinding.Model = group.profile.Provider, group.profile.Model
	}
	ctx, _ = withEmbeddingUsageAudit(ctx, s.Auth, &caller, space, kbIDs, auditBinding, group.key.hash, "search")
	if group.key.model != (KBModelBinding{}) {
		provider, err := s.Auth.kbModelRuntime.Embedding(ctx, binding)
		if err != nil {
			return nil, err
		}
		// 2. 打开固定目标后才发送查询。真正网络发送仍会进入同一授权复核。
		index, err = s.VectorFactory.OpenVectorSearch(ctx, group.key.target, group.profile, provider)
		if err != nil {
			return nil, err
		}
		ctx = context.WithValue(ctx, vectorSearchCallKey{}, call)
	}
	if index == nil || index.Destination() != group.key.target || index.ProfileHash() != group.key.hash {
		return nil, ErrSearchUnavailable
	}
	var hits []SearchCandidate
	if searchFiltersEmpty(filters) {
		hits, err = index.RecallText(ctx, space, group.sequence, excluded, query, limit)
	} else if filtered, ok := index.(FilteredVectorSearchIndex); ok {
		hits, err = filtered.RecallTextWithFilters(ctx, space, group.sequence, excluded, query, limit, filters)
	} else {
		return nil, ErrSearchUnavailable
	}
	if err != nil && ctx.Err() == nil {
		// 3. 模型适配器只返回稳定错误。查询失败时复核源状态，识别权限变化或需重新召回的切换。
		if _, _, verifyErr := call.verify(ctx, nil); verifyErr != nil {
			err = verifyErr
		}
	}
	if auditErr := recordEmbeddingUsageAudit(ctx, err); auditErr != nil {
		return nil, ErrSearchUnavailable
	}
	return hits, err
}

type vectorSearchCallKey struct{}

type vectorSearchCall struct {
	service *SearchService    // 检索服务和其授权入口。
	secret  string            // 当前有效会话凭证或 MCP Token，不作为模型密钥。
	space   string            // 当前检索的空间 UUID。
	group   vectorRecallGroup // 本组应在实际出站前仍生效的库及绑定。
	caller  *string           // 权威身份快照，只用于知识库模型调用审计。
}

type kbModelGate struct{}

// Authorize 按模型能力验证只在受信用例设置的调用上下文，返回当前完全匹配的模型密钥或拒绝。
func (kbModelGate) Authorize(ctx context.Context, binding modelruntime.Binding, capability modelruntime.Capability) (string, error) {
	switch capability {
	case modelruntime.Rank:
		return (kbRerankGate{}).Authorize(ctx, binding, capability)
	case modelruntime.Graph:
		if call, ok := ctx.Value(graphModelCallKey{}).(graphModelCall); ok {
			_, key, err := call.verify(ctx, &binding)
			return key, err
		}
	case modelruntime.Embed:
		if write, ok := ctx.Value(vectorWriteCallKey{}).(vectorWriteCall); ok {
			_, key, err := write.verify(ctx, &binding)
			return key, err
		}
		call, ok := ctx.Value(vectorSearchCallKey{}).(vectorSearchCall)
		if ok {
			_, key, err := call.verify(ctx, &binding)
			return key, err
		}
	}
	return "", ErrEgressNotAuthorized
}

func (c vectorSearchCall) verify(ctx context.Context, expected *modelruntime.Binding) (binding modelruntime.Binding, key string, err error) {
	err = c.service.Auth.kbRead(ctx, c.secret, c.space, func(r KBReader, actor User, member Membership) error {
		if c.caller != nil {
			*c.caller = actor.ID
		}
		// 1. 模型外发前重查组内每个库的当前可见权限、发布序号及实际物理代次。
		for id, prior := range c.group.bindings {
			kb, err := scopedKB(ctx, r, c.space, id, actor.ID, member.Role, false)
			if err != nil {
				return err
			}
			if kb.Status != Active || !kb.Channels.Vector || kb.PublishedSeq != c.group.sequence[id] {
				return errNewSearchSnapshot
			}
			current, err := c.service.vectorSearchBinding(ctx, r, kb)
			if err != nil {
				return err
			}
			if current != prior {
				return errNewSearchSnapshot
			}
		}
		// 2. 每库 Binding 使用当前空间的端点版本与当前授权。部署配置由独立的启动 Gate 管理。
		model := c.group.key.model
		if model == (KBModelBinding{}) {
			return nil
		}
		endpoint, item, err := resolveKBModel(ctx, r, c.space, model, string(modelruntime.Embed), true, expected != nil)
		if err != nil {
			return err
		}
		if endpoint.Adapter != c.group.profile.Provider {
			return ErrEgressNotAuthorized
		}
		nets, err := validateEndpointNetworks(endpoint.Category, endpoint.InternalCIDRs)
		if err != nil {
			return err
		}
		// 2.1 共享组只发送一次查询。所有库均已复核，组内最小 UUID 用于稳定标记调用。
		kbID := ""
		for id := range c.group.bindings {
			if kbID == "" || id < kbID {
				kbID = id
			}
		}
		binding = modelruntime.Binding{SpaceID: c.space, KBID: kbID, EndpointID: endpoint.ID, Version: endpoint.Version,
			CredentialID: model.CredentialID, Adapter: endpoint.Adapter, BaseURL: endpoint.BaseURL, InternalNets: nets, Model: model.ModelID, Dimensions: c.group.profile.Dimensions}
		if expected == nil {
			return nil
		}
		if item.Envelope == nil || !reflect.DeepEqual(binding, *expected) {
			return ErrEgressNotAuthorized
		}
		// 3. 临时解包当前密钥，不持久化明文、查询文本或模型结果。
		raw, err := c.service.Auth.credentialVault.Open(modelKeyBinding(item), *item.Envelope)
		if err != nil {
			return err
		}
		key = string(raw)
		credentialcrypt.Erase(raw)
		return nil
	})
	if err != nil {
		return modelruntime.Binding{}, "", err
	}
	return binding, key, nil
}

type searchScopeSnapshot struct {
	sequences map[string]int64               // 库的当前发布序号。
	filters   SearchFilters                  // 按当前元数据 Schema 解释的条件。
	vectors   map[string]vectorSearchBinding // 各库当次使用的向量物理索引与模型。
	graph     map[string]GraphSearchScope    // 各库当前的图谱设置版本和发布序号。
}

func (s searchScopeSnapshot) matches(other searchScopeSnapshot) bool {
	return maps.Equal(s.sequences, other.sequences) && reflect.DeepEqual(s.filters, other.filters) && maps.Equal(s.vectors, other.vectors) && maps.Equal(s.graph, other.graph)
}

func (s *SearchService) searchVectorGroups(ctx context.Context, secret, space, query string, ids, excluded []string, snapshot searchScopeSnapshot, published map[string]int64, limit int) (groups []searchRecallGroup, duration time.Duration, err error) {
	started := time.Now()
	for _, group := range groupVectorSearch(ids, snapshot, published) {
		hits, err := s.recallVectorGroup(ctx, secret, space, query, excluded, group, snapshot.filters, limit)
		if err != nil {
			return nil, time.Since(started), err
		}
		groups = append(groups, searchRecallGroup{vector: true, scope: group.sequence, hits: hits})
	}
	return groups, time.Since(started), nil
}
