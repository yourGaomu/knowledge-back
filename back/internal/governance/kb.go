package governance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	SpaceMembers = "space_members"
	Restricted   = "restricted"
)

var (
	ErrNameTaken         = errors.New("name_taken")
	ErrSelfGrant         = errors.New("self_grant_confirmation_required")
	ErrVectorUnavailable = errors.New("vector_unavailable")
)

type KBChannels struct {
	BM25   bool // 关键词召回配置。
	Vector bool // 向量召回配置。
	Graph  bool // 图谱召回配置。
}

type KBAccess struct {
	Read     bool // 当前成员可读取内容。
	Download bool // 当前成员可下载原件。
	Manage   bool // 当前成员可管理库及名单。
	Explicit bool // 当前成员拥有显式内容授权。
}

type KnowledgeBase struct {
	ID                string        // 知识库 UUID。
	SpaceID           string        // 所属空间 UUID。
	Name              string        // 空间内唯一名称。
	Description       string        // 管理面描述。
	Tags              []string      // 分类标签，不参与鉴权。
	Status            string        // 生命周期状态。
	Visibility        string        // 空间成员可见或受限。
	Channels          KBChannels    // 召回配置，不等同于通道就绪。
	Creator           User          // 创建者标识与显示名。
	CreatedAt         time.Time     // 创建时间。
	UpdatedAt         time.Time     // 基础资料更新时间。
	Access            KBAccess      // 当前请求者的有效权限。
	Stats             DocumentStats // 仅可读视图使用的聚合统计。
	PublishedSeq      int64         // 当前检索快照序号，0 表示未发布。
	PublicationTarget string        // 已绑定的 BM25 物理索引身份，仅供内部发布校验。
	VectorProfileHash string        // 完整 Embedding Profile 摘要；同维但摘要不同的空间不得混检。
	VectorTarget      string        // 已绑定的向量物理索引身份；首次发布前为空。
	Reindexing        bool          // 存在待应用的向量索引重建，当前索引仍由活动绑定决定。
}

type KBGrant struct {
	Member           Member    // 授权目标的当前成员关系。
	ContentAccess    bool      // 允许读取受限库内容。
	DownloadOriginal bool      // 为有内容权限的 Viewer 单授下载。
	GrantedBy        User      // 最近一次授权操作者。
	GrantedAt        time.Time // 最近一次授权时间。
}

type KBMutation struct {
	Name        *string   // 库名称，创建时必填。
	Description *string   // 描述，nil 表示不改。
	Tags        *[]string // 标签，nil 表示不改。
	Visibility  *string   // 可见性，创建缺省为空间成员可见。
}

type KBFilter struct {
	Query      string // 模糊搜索文本。
	Status     string // 可选生命周期状态。
	After      string // 上一页末尾的库 UUID。
	Sort       string // 排序字段与方向。
	Limit      int    // 每页条数，不含探测下一页的额外条目。
	Management bool   // 是否请求管理视图。
}

// TagCount 描述单个知识库标签及包含该标签的非撤下文档数量。
type TagCount struct {
	Name  string // 标签规范文本，供筛选和自动补全展示。
	Count int    // 当前非撤下文档中包含此标签的文档数。
}

// KBReader 提供同一事务中的会话、库和授权事实。
type KBReader interface {
	DocumentReader
	BatchReader
	ChunkReader
	MetadataSchemaReader
	SpaceModelReader
	KBModelSettingsReader
	KBEmbeddingSettingsReader
	KBGraphSettingsReader
	GraphProjectionReader
	GraphStatusReader
	EmbeddingBackfillReader
	PublicationReader
	// Member 根据空间和用户 UUID 读取当前成员角色及账号状态。
	Member(ctx context.Context, space, user string) (Member, error)
	// Space 根据 UUID 返回权威空间状态。
	Space(ctx context.Context, space string) (Space, error)
	// WithdrawnVersions 返回当前授权库中已撤下文档的版本 UUID，多取一条用于截断检测。
	WithdrawnVersions(ctx context.Context, space string, kbs []string, limit int) ([]string, error)
	// SearchPassages 批量回查限定空间、已授权库内仍生效的候选切片；丢弃越界或未发布的候选。
	SearchPassages(ctx context.Context, space string, kbs, chunks []string) (map[string]SearchPassage, error)
	// AuditLogs 按已由治理服务确定的审计范围读取脱敏事件页；排序为时间和编号倒序。
	AuditLogs(ctx context.Context, filter AuditFilter) ([]AuditEvent, error)
	// MCPCallStats 聚合指定空间内单个 MCP Token 的工具调用，不读取查询或正文。
	MCPCallStats(ctx context.Context, space, tokenID string, from time.Time) (MCPCallStats, error)
	// MCPTokenByDigest 按 Bearer 摘要和有效期，在当前快照中返回已校验空间成员关系的 MCP 凭证。
	MCPTokenByDigest(ctx context.Context, digest []byte, at time.Time) (MCPToken, error)
	// Session 按会话或 API Token 摘要和当前时间返回有效账号及空间关系；此只读快照不更新时间戳。
	Session(ctx context.Context, digest []byte, at time.Time) (Identity, error)
	// KB 按空间及库 UUID 读取库，不存在时返回 ErrNotFound。
	KB(ctx context.Context, space, id string) (KnowledgeBase, error)
	// KBs 按视图及条件查询当前成员的库，返回结果及当前成员的授权。
	KBs(ctx context.Context, space, user, role string, filter KBFilter) ([]KnowledgeBase, error)
	// CountReadableKBs 统计当前成员在空间内可读的库。
	CountReadableKBs(ctx context.Context, space, user string) (int, error)
	// DocumentStats 返回指定库或当前用户可读库的文档汇总。
	DocumentStats(ctx context.Context, space, kb, user string) (DocumentStats, error)
	// Grant 读取指定成员的显式授权；未授予时返回零值。
	Grant(ctx context.Context, space, kb, user string) (KBGrant, error)
	// Grants 返回指定库的有效成员显式授权清单。
	Grants(ctx context.Context, space, kb string) ([]KBGrant, error)
	// ListTags 接收 space/kb UUID、可选子串 query 和 1–100 的 limit；返回标签及包含该标签的非撤下文档数，无匹配返回空数组。
	ListTags(ctx context.Context, space, kb, query string, limit int) ([]TagCount, error)
}

// EffectiveKBAccess 根据当前空间角色、可见性和授权计算有效的读、下载和管理权限。
func EffectiveKBAccess(role, visibility string, grant KBGrant) KBAccess {
	manage := kbManager(role)
	member := manage || role == Editor || role == Viewer
	read := member && (visibility == SpaceMembers || grant.ContentAccess)
	return KBAccess{Read: read, Download: read && (role != Viewer || grant.DownloadOriginal), Manage: manage, Explicit: member && grant.ContentAccess}
}

// ReadableKBCount 验证会话及成员关系，返回用于空间汇总的可读库数。
func (s *Service) ReadableKBCount(ctx context.Context, secret, space string) (int, error) {
	var count int
	err := s.kbRead(ctx, secret, space, func(r KBReader, actor User, _ Membership) (err error) {
		count, err = r.CountReadableKBs(ctx, space, actor.ID)
		return err
	})
	return count, err
}

// ReadableSpaceStats 使用同一授权快照统计可读库及文档，不向管理视图暴露统计。
func (s *Service) ReadableSpaceStats(ctx context.Context, secret, space string) (count int, stats DocumentStats, err error) {
	err = s.kbRead(ctx, secret, space, func(r KBReader, actor User, _ Membership) error {
		count, err = r.CountReadableKBs(ctx, space, actor.ID)
		if err != nil {
			return err
		}
		stats, err = r.DocumentStats(ctx, space, "", actor.ID)
		return err
	})
	return
}

// ListKBs 验证会话和管理视图资格，返回分页结果（多取一条）。
func (s *Service) ListKBs(ctx context.Context, secret, space string, f KBFilter) ([]KnowledgeBase, error) {
	// 1. 显式选库的 MCP 调用逐库读取，避免全空间分页混入凭证范围之外的库。
	if call, ok := ctx.Value(mcpReadKey{}).(mcpReadScope); ok && call.token.Scope.Mode == "selected" {
		return nil, ErrForbidden
	}
	if f.Limit < 1 || f.Limit > 100 || (f.After != "" && !kbUUID(f.After)) || !kbText(f.Query, 200) ||
		(f.Status != "" && f.Status != Active && f.Status != "archived") || (f.Management && strings.HasPrefix(f.Sort, "documents")) {
		return nil, ErrValidation
	}
	switch f.Sort {
	case "", "name", "name:asc", "name:desc", "updated_at", "updated_at:asc", "updated_at:desc", "documents", "documents:asc", "documents:desc":
	default:
		return nil, ErrValidation
	}
	var items []KnowledgeBase
	err := s.kbRead(ctx, secret, space, func(r KBReader, actor User, m Membership) (err error) {
		if f.Management && !kbManager(m.Role) {
			return ErrForbidden
		}
		items, err = r.KBs(ctx, space, actor.ID, m.Role, f)
		if err == nil && !f.Management {
			for i := range items {
				items[i].Stats, err = r.DocumentStats(ctx, space, items[i].ID, actor.ID)
				if err != nil {
					return err
				}
			}
		}
		return err
	})
	return items, err
}

// GetKB 按会话、空间、库及视图验证权限，返回库或安全错误。
func (s *Service) GetKB(ctx context.Context, secret, space, id string, management bool) (KnowledgeBase, error) {
	var kb KnowledgeBase
	err := s.kbRead(ctx, secret, space, func(r KBReader, actor User, m Membership) (err error) {
		kb, err = scopedKB(ctx, r, space, id, actor.ID, m.Role, management)
		if err == nil && !management {
			kb.Stats, err = r.DocumentStats(ctx, space, kb.ID, actor.ID)
		}
		return err
	})
	return kb, err
}

// CreateKB 校验管理角色和资料，在同一事务建库、授予受限库创建者读权并审计。
func (s *Service) CreateKB(ctx context.Context, secret, space, requestID string, in KBMutation, channels KBChannels) (KnowledgeBase, error) {
	at := now()
	kb := KnowledgeBase{ID: uuid.NewString(), SpaceID: space, Status: Active, Visibility: SpaceMembers, Tags: []string{}, Channels: channels, CreatedAt: at, UpdatedAt: at}
	if in.Name == nil {
		return KnowledgeBase{}, ErrValidation
	}
	if err := applyKBMutation(&kb, in); err != nil {
		return KnowledgeBase{}, err
	}
	err := s.memberWrite(ctx, secret, space, func(tx Tx, actor User, m Membership) error {
		// 1. 校验当前管理权限后，建库并初始化受限库创建者的内容授权。
		if channels.Graph || (channels.Vector && !channels.BM25) {
			return ErrValidation
		}
		if channels.Vector && s.vectorProfileHash == "" {
			return ErrVectorUnavailable
		}
		if channels.Vector {
			kb.VectorProfileHash = s.vectorProfileHash
		}
		kb.Creator = actor
		if err := tx.SaveKB(ctx, kb, true); err != nil {
			return err
		}
		g := KBGrant{Member: Member{User: actor}, ContentAccess: kb.Visibility == Restricted, GrantedBy: actor, GrantedAt: at}
		if g.ContentAccess {
			if err := tx.SaveGrant(ctx, space, kb.ID, g); err != nil {
				return err
			}
		}
		kb.Access = EffectiveKBAccess(m.Role, kb.Visibility, g)
		// 2. 库、初始授权和审计原子提交。
		return tx.AuditKB(ctx, actor.ID, space, kb.ID, requestID, "kb.create", kb.ID, map[string]any{"visibility": kb.Visibility, "creator_content_access": g.ContentAccess})
	})
	return kb, err
}

// UpdateKB 更新同空间库基本资料并返回管理信息；切换可见性不隐式更改授权。
func (s *Service) UpdateKB(ctx context.Context, secret, space, id, requestID string, in KBMutation) (KnowledgeBase, error) {
	var kb KnowledgeBase
	err := s.memberWrite(ctx, secret, space, func(tx Tx, actor User, m Membership) (err error) {
		// 1. 读取并验证现有库和权限，保留当前显式名单。
		kb, err = scopedKB(ctx, tx, space, id, actor.ID, m.Role, true)
		if err != nil {
			return err
		}
		before := kb.Visibility
		if err := applyKBMutation(&kb, in); err != nil {
			return err
		}
		kb.Access = EffectiveKBAccess(m.Role, kb.Visibility, KBGrant{ContentAccess: kb.Access.Explicit})
		kb.UpdatedAt = now()
		if err := tx.SaveKB(ctx, kb, false); err != nil {
			return err
		}
		// 2. 可见性变化记录旧值和新值，不记录用户填写的正文或描述。
		if before != kb.Visibility {
			return tx.AuditKB(ctx, actor.ID, space, id, requestID, "kb.visibility.update", id, map[string]any{"before": before, "after": kb.Visibility})
		}
		return nil
	})
	return kb, err
}

// ListKBGrants 仅向同空间管理成员返回该库有效成员的显式授权清单。
func (s *Service) ListKBGrants(ctx context.Context, secret, space, id string) ([]KBGrant, error) {
	var items []KBGrant
	err := s.kbRead(ctx, secret, space, func(r KBReader, actor User, m Membership) (err error) {
		if _, err := scopedKB(ctx, r, space, id, actor.ID, m.Role, true); err != nil {
			return err
		}
		items, err = r.Grants(ctx, space, id)
		return err
	})
	return items, err
}

// ListKBTags 按当前会话的知识库内容读取权限返回标签自动补全候选。
// 入参为会话凭证、空间及知识库 UUID 和可选前缀/子串查询；查询最多 64 字符。
// 出参按文档数倒序返回至多 100 个标签，越权库统一返回 ErrNotFound。
func (s *Service) ListKBTags(ctx context.Context, secret, space, id, query string) ([]TagCount, error) {
	query = strings.TrimSpace(query)
	if !kbText(query, 64) {
		return nil, ErrValidation
	}
	var tags []TagCount
	err := s.kbRead(ctx, secret, space, func(r KBReader, actor User, m Membership) error {
		// 1. 先校验知识库当前可读范围，避免标签目录泄漏受限库元数据。
		if _, err := scopedKB(ctx, r, space, id, actor.ID, m.Role, false); err != nil {
			return err
		}
		// 2. 在同一授权快照查询标签投影，仅对当前活动库的非撤下文档计数。
		var err error
		tags, err = r.ListTags(ctx, space, id, query, 100)
		return err
	})
	return tags, err
}

// SetKBGrant 替换当前有效成员的两项授权，返回更新结果；完全撤销时删除授权行。
func (s *Service) SetKBGrant(ctx context.Context, secret, space, id, user, requestID string, content, download, confirm bool) (KBGrant, error) {
	var result KBGrant
	err := s.memberWrite(ctx, secret, space, func(tx Tx, actor User, m Membership) error {
		// 1. 在成员治理写锁内校验库归属、管理资格和目标成员有效性。
		kb, err := scopedKB(ctx, tx, space, id, actor.ID, m.Role, true)
		if err != nil {
			return err
		}
		if !kbUUID(user) {
			return ErrNotFound
		}
		target, err := tx.Member(ctx, space, user)
		if err != nil {
			return err
		}
		if target.User.Status != Active {
			return ErrNotFound
		}
		old, err := tx.Grant(ctx, space, id, target.User.ID)
		if err != nil {
			return err
		}
		// 2. 自授显式读权需要确认，即使它暂时被公开策略覆盖。
		action := "kb.access.update"
		if actor.ID == target.User.ID && !old.ContentAccess && content {
			if !confirm {
				return ErrSelfGrant
			}
			action = "kb.access.self_grant"
		}
		result = old
		result.Member = target
		if old.ContentAccess == content && old.DownloadOriginal == download {
			return nil
		}
		if download && (target.Role != Viewer || (kb.Visibility == Restricted && !content)) {
			return ErrValidation
		}
		// 3. 写入或删除授权行；重复提交无副作用，实际变化与审计原子提交。
		result = KBGrant{Member: target, ContentAccess: content, DownloadOriginal: download}
		if content || download {
			result.GrantedBy, result.GrantedAt = actor, now()
		}
		if err := tx.SaveGrant(ctx, space, id, result); err != nil {
			return err
		}
		return tx.AuditKB(ctx, actor.ID, space, id, requestID, action, target.User.ID, map[string]any{
			"content_access_before": old.ContentAccess, "content_access_after": content,
			"download_original_before": old.DownloadOriginal, "download_original_after": download,
		})
	})
	return result, err
}

func (s *Service) kbRead(ctx context.Context, secret, space string, fn func(KBReader, User, Membership) error) error {
	digest, ok := digestSecret(secret)
	if !ok {
		return ErrUnauthenticated
	}
	return s.store.ReadKB(ctx, func(r KBReader) error {
		// 1. MCP 工具只在通过专用认证的上下文中取得当前空间的内容读取权限。
		if call, ok := ctx.Value(mcpReadKey{}).(mcpReadScope); ok {
			token, err := call.revalidate(ctx, r, digest, space)
			if err != nil {
				return err
			}
			return fn(r, token.Owner, Membership{Space: Space{ID: token.SpaceID, Status: Active}, Role: Viewer})
		}
		// 2. 浏览器会话和管理 API Token 按当前成员角色执行。
		identity, err := r.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		m, err := membershipFor(identity, space)
		if err != nil {
			return err
		}
		return fn(r, identity.User, m)
	})
}

func scopedKB(ctx context.Context, r KBReader, space, id, user, role string, management bool) (KnowledgeBase, error) {
	// 1. MCP 只读上下文同时限制目标空间和知识库，即使调用方漏掉单库校验也不扩大权限。
	if call, ok := ctx.Value(mcpReadKey{}).(mcpReadScope); ok &&
		(space != call.token.SpaceID || (call.token.Scope.Mode == "selected" && !slices.Contains(call.token.Scope.KBIDs, strings.ToLower(id)))) {
		return KnowledgeBase{}, ErrForbidden
	}
	if management && !kbManager(role) {
		return KnowledgeBase{}, ErrForbidden
	}
	if !kbUUID(id) {
		return KnowledgeBase{}, ErrNotFound
	}
	kb, err := r.KB(ctx, space, id)
	if err != nil {
		return KnowledgeBase{}, err
	}
	g, err := r.Grant(ctx, space, id, user)
	if err != nil {
		return KnowledgeBase{}, err
	}
	kb.Access = EffectiveKBAccess(role, kb.Visibility, g)
	if !management && !kb.Access.Read {
		return KnowledgeBase{}, ErrNotFound
	}
	return kb, nil
}

func applyKBMutation(kb *KnowledgeBase, in KBMutation) error {
	if in.Name != nil {
		kb.Name = strings.TrimSpace(*in.Name)
		if kb.Name == "" || !kbText(kb.Name, 100) {
			return ErrValidation
		}
	}
	if in.Description != nil {
		kb.Description = strings.TrimSpace(*in.Description)
		if !kbText(kb.Description, 2000) {
			return ErrValidation
		}
	}
	if in.Tags != nil {
		if len(*in.Tags) > 30 {
			return ErrValidation
		}
		kb.Tags = make([]string, 0, len(*in.Tags))
		seen := make(map[string]bool)
		for _, v := range *in.Tags {
			tag := strings.TrimSpace(v)
			if tag == "" || !kbText(tag, 64) {
				return ErrValidation
			}
			if !seen[tag] {
				kb.Tags = append(kb.Tags, tag)
				seen[tag] = true
			}
		}
	}
	if in.Visibility != nil {
		if *in.Visibility != SpaceMembers && *in.Visibility != Restricted {
			return ErrValidation
		}
		kb.Visibility = *in.Visibility
	}
	return nil
}

func kbManager(role string) bool { return role == Owner || role == Admin }
func kbUUID(s string) bool       { return len(s) == 36 && uuid.Validate(s) == nil }

// ValidUUID 校验对外接口中的标准小写 UUID 字符串。
func ValidUUID(s string) bool { return kbUUID(s) && s == strings.ToLower(s) }
func kbText(s string, limit int) bool {
	return !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= limit
}
