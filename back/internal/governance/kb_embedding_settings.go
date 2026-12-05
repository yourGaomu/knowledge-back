package governance

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/modelruntime"
)

// KBEmbeddingInput 是管理用例接收的目标模型和向量参数。
type KBEmbeddingInput struct {
	Binding       KBModelBinding // 同空间的凭证、批准端点版本和模型 ID。
	ModelVersion  string         // 模型权重版本或服务部署代次，必填。
	Dimensions    int            // 供应商实际返回的向量长度，1 至 4096。
	Distance      string         // 距离规则，cosinesimil 或 l2。
	Normalization string         // 归一化规则，none 或 unit_l2。
}

// KBEmbeddingRebuild 描述一份已受理的模型和索引重建请求。
type KBEmbeddingRebuild struct {
	ID           string                   // 重建 UUID，后续可作为队列唯一载荷。
	Binding      KBModelBinding           // 选择的 Space BYOK 引用，不含密钥。
	Profile      embeddingprofile.Profile // 包含完整模型身份和向量空间规则。
	ProfileHash  string                   // 与物理索引绑定的完整 Profile 摘要。
	ShadowTarget string                   // 已确认的物理索引名和 UUID，尚未建立时为空。
	Status       string                   // pending、running、ready、failed、cancelled 或 completed。
	RequestedBy  string                   // 签发重建请求的操作者 UUID，用于事后审计。
	RequestID    string                   // 签发时的请求 UUID，用于日志和审计关联。
	CreatedAt    time.Time                // 权威受理时间。
	FinishedAt   *time.Time               // 终态时间，未结束时为空。
	BaseWritten  int64                    // 已确认写入的基线切片数，含停用屏障。
	FailureCode  string                   // 最近一次可重试失败的脱敏原因，成功后为空。
}

// KBEmbeddingSettings 是同一库的一致配置快照。
type KBEmbeddingSettings struct {
	Version int64               // 乐观并发版本，未配置时为 1。
	Active  *KBEmbeddingRebuild // 当前生效的每库绑定，无每库配置时为空。
	Pending *KBEmbeddingRebuild // 正等待重建或确认的绑定，取消或切换完成后为空。
}

// KBEmbeddingSettingsReader 在治理快照中查询指定空间和库的向量模型绑定。
type KBEmbeddingSettingsReader interface {
	// KBEmbeddingSettings 按空间和库 UUID 返回配置和关联重建，缺省返回版本 1。
	KBEmbeddingSettings(ctx context.Context, scope DocumentScope) (KBEmbeddingSettings, error)
}

// KBEmbeddingSettingsWriter 在治理写事务中保存 Embedding 变更请求。
type KBEmbeddingSettingsWriter interface {
	// ReplaceKBEmbeddingPending 以当前版本更新待重建请求、取消被替换的请求。next 为空时仅取消。
	ReplaceKBEmbeddingPending(ctx context.Context, scope DocumentScope, current KBEmbeddingSettings, next *KBEmbeddingRebuild, at time.Time) error
}

// KBEmbeddingSettings 返回当前管理员可读取的目标库配置。入参为浏览器会话及空间/知识库 UUID。
func (s *Service) KBEmbeddingSettings(ctx context.Context, secret string, scope DocumentScope) (out KBEmbeddingSettings, err error) {
	err = s.readSpaceModels(ctx, secret, scope.Space, func(r KBReader, actor User) error {
		// 1. 只允许有内容访问权的空间管理员读取该库的模型绑定。
		if _, err := scopedKB(ctx, r, scope.Space, scope.KB, actor.ID, Viewer, false); err != nil {
			return err
		}
		out, err = r.KBEmbeddingSettings(ctx, scope)
		return err
	})
	return
}

// RequestKBEmbeddingRebuild 校验向量配置并创建持久化重建请求。
// 入参为浏览器会话、目标空间/库 UUID、请求 UUID、已读取的版本和目标绑定。返回新版本与待重建记录。
func (s *Service) RequestKBEmbeddingRebuild(ctx context.Context, secret string, scope DocumentScope, requestID string, expected int64, input KBEmbeddingInput) (KBEmbeddingSettings, error) {
	input.Binding.EndpointID = strings.ToLower(input.Binding.EndpointID)
	input.Binding.CredentialID = strings.ToLower(input.Binding.CredentialID)
	if !kbUUID(requestID) || expected < 1 || !validKBModelBinding(input.Binding) {
		return KBEmbeddingSettings{}, ErrValidation
	}
	var out KBEmbeddingSettings
	err := s.writeSpaceModels(ctx, secret, scope.Space, func(tx Tx, actor User) error {
		// 1. 复核活动库、内容管理权限及配置版本，再检查出站策略和凭证归属。
		current, err := loadEditableEmbeddingSettings(ctx, tx, scope, actor, expected, true)
		if err != nil {
			return err
		}
		if err := lockKBModelCredential(ctx, tx, scope.Space, input.Binding.CredentialID); err != nil {
			return err
		}
		endpoint, _, err := resolveKBModel(ctx, tx, scope.Space, input.Binding, string(modelruntime.Embed), true, false)
		if err != nil {
			return err
		}
		// 2. 从权威端点生成身份。预处理版本由服务端固定，凭证本身不影响空间摘要。
		profile := embeddingprofile.Profile{Provider: endpoint.Adapter, Endpoint: endpoint.ID + ":" + strconv.Itoa(endpoint.Version),
			Model: input.Binding.ModelID, ModelVersion: input.ModelVersion, Dimensions: input.Dimensions,
			Distance: input.Distance, Normalization: input.Normalization, Preprocessing: embeddingprofile.ChunkTextV1}
		hash, err := profile.Hash()
		if err != nil {
			return ErrValidation
		}
		out = current
		if current.Pending != nil && current.Pending.ProfileHash == hash && current.Pending.Binding == input.Binding && current.Pending.Status != "failed" {
			return nil
		}
		// 3. 保存目标、任务和脱敏审计，事务提交前现有向量目标不会改变。
		at := now()
		job := &KBEmbeddingRebuild{ID: uuid.NewString(), Binding: input.Binding, Profile: profile, ProfileHash: hash,
			Status: "pending", RequestedBy: actor.ID, RequestID: requestID, CreatedAt: at}
		if err := tx.ReplaceKBEmbeddingPending(ctx, scope, current, job, at); err != nil {
			return err
		}
		out.Version, out.Pending = expected+1, job
		return tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, requestID, "kb.embedding.rebuild.request", scope.KB,
			map[string]any{"rebuild_id": job.ID, "version": out.Version, "profile_hash": hash})
	})
	if err != nil {
		return KBEmbeddingSettings{}, err
	}
	return out, nil
}

// CancelKBEmbeddingRebuild 原子取消当前待重建请求。入参为浏览器会话、作用域、请求 UUID 和已读取的配置版本。
// 返回新配置快照。没有待重建请求时返回当前版本，保留活动索引。
func (s *Service) CancelKBEmbeddingRebuild(ctx context.Context, secret string, scope DocumentScope, requestID string, expected int64) (KBEmbeddingSettings, error) {
	if !kbUUID(requestID) || expected < 1 {
		return KBEmbeddingSettings{}, ErrValidation
	}
	var out KBEmbeddingSettings
	err := s.writeSpaceModels(ctx, secret, scope.Space, func(tx Tx, actor User) error {
		// 1. 复核目标库的内容管理授权和版本。已归档的库及外发关闭的空间也可取消请求。
		current, err := loadEditableEmbeddingSettings(ctx, tx, scope, actor, expected, false)
		if err != nil {
			return err
		}
		out = current
		if current.Pending == nil {
			return nil
		}
		// 2. 持久化取消与审计，同时释放待重建凭证的引用。
		if err := tx.ReplaceKBEmbeddingPending(ctx, scope, current, nil, now()); err != nil {
			return err
		}
		out.Version, out.Pending = expected+1, nil
		return tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, requestID, "kb.embedding.rebuild.cancel", scope.KB,
			map[string]any{"rebuild_id": current.Pending.ID, "version": out.Version})
	})
	if err != nil {
		return KBEmbeddingSettings{}, err
	}
	return out, nil
}

func loadEditableEmbeddingSettings(ctx context.Context, tx Tx, scope DocumentScope, actor User, expected int64, requireActive bool) (KBEmbeddingSettings, error) {
	target, err := scopedKB(ctx, tx, scope.Space, scope.KB, actor.ID, Viewer, false)
	if err != nil {
		return KBEmbeddingSettings{}, err
	}
	if requireActive && (target.Status != Active || !target.Channels.BM25) {
		return KBEmbeddingSettings{}, ErrForbidden
	}
	current, err := tx.KBEmbeddingSettings(ctx, scope)
	if err != nil {
		return KBEmbeddingSettings{}, err
	}
	if current.Version != expected {
		return KBEmbeddingSettings{}, ErrKBSettingsStale
	}
	return current, nil
}
