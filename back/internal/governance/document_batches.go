package governance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const BatchLimit = 20 // 单批受理上限，与上传能力一致。

var (
	ErrBatchState    = errors.New("batch_state_conflict")
	ErrNoFailedItems = errors.New("no_retryable_items")
	ErrOperationKey  = errors.New("idempotency_conflict")
)

type BatchMeta struct {
	Title    string         `json:"title"`    // 未提交单文件标题时使用的批次默认标题。
	Tags     []string       `json:"tags"`     // 未提交单文件标签时使用的批次默认标签。
	Builtin  map[string]any `json:"builtin"`  // 批次默认内置元数据；单文件值可覆盖。
	Metadata map[string]any `json:"metadata"` // 批次默认自定义元数据；单文件值可覆盖。
}

type BatchCreate struct {
	Acknowledge bool      // 确认目标文档的人工修改留在旧版。
	Type        string    // upload、reparse 或 retry_failed。
	Total       int       // 上传文件声明数量。
	IDs         []string  // 重解析文档或直接重试的版本 UUID。
	Meta        BatchMeta // 上传默认值。
}

type Batch struct {
	ID          string        // 批次 UUID。
	Scope       DocumentScope // 权威空间和库范围。
	Type        string        // 批次类型。
	Parent      string        // 被重试的上一个批次，可为空。
	Creator     User          // 记录的发起人。
	CreatedAt   time.Time     // 登记时间。
	ClosedAt    *time.Time    // 上传停止接收文件的时间。
	FinishedAt  *time.Time    // 已关闭且全部已提交项进入终态的时间。
	Status      string        // 依据关闭状态及具体尝试推导的状态。
	Total       int           // 创建时声明的数量。
	Registered  int           // 已提交到服务端的数量，含重复项。
	Pending     int           // 已排队但未领取的尝试数。
	Running     int           // 正在处理的尝试数。
	Succeeded   int           // 已解析成功的尝试数，不表示已经发布。
	Failed      int           // 解析失败或被取消的尝试数。
	Skipped     int           // 重复跳过的数量。
	Retryable   int           // 仍可重试的失败项数。
	Key         string        // 创建操作的幂等 UUID。
	Fingerprint string        // 归一化请求指纹，不对外返回。
	Meta        BatchMeta     // 上传默认值，不对外返回。
}

type BatchItem struct {
	ID          string        // 明细 UUID。
	Scope       DocumentScope // 所属库范围。
	BatchID     string        // 所属批次 UUID。
	Filename    string        // 显示文件名。
	DocumentID  string        // 文档 UUID，重复时指向已存在文档。
	VersionID   string        // 本次处理的版本 UUID，跳过项为空。
	AttemptID   string        // 本次具体尝试 UUID，跳过项为空。
	UploadKey   string        // 客户端文件幂等 UUID，可为空。
	Fingerprint string        // 文件及元数据指纹，不对外返回。
	Status      string        // 本次尝试状态，重复项为 skipped_duplicate。
	ErrorCode   string        // 可公开错误码。
	UpdatedAt   time.Time     // 尝试开始或结束时间；未启动时为登记时间。
}

type BatchFilter struct {
	Status string // 可选状态。
	Type   string // 可选批次类型，明细分页不使用。
	After  string // 上一页最后一项 UUID。
	Limit  int    // 实际查询条数，包含用于判定下一页的额外一条。
}

type BatchReader interface {
	// BatchUpload 返回上传批次内同一幂等键登记的明细。
	BatchUpload(context.Context, DocumentScope, string, string) (BatchItem, error)
	// Batches 返回同库筛选后的批次列表，游标限定同库。
	Batches(context.Context, DocumentScope, BatchFilter) ([]Batch, error)
	// Batch 返回指定同库批次及统计。
	Batch(context.Context, DocumentScope, string) (Batch, error)
	// BatchItems 返回具体尝试状态；仅重试模式只取仍可重试的失败项。
	BatchItems(context.Context, DocumentScope, string, BatchFilter, bool) ([]BatchItem, error)
}

type BatchWriter interface {
	// BatchByKey 按当前发起人和操作键定位原批次。
	BatchByKey(context.Context, DocumentScope, string, string) (Batch, error)
	// BatchChild 返回同库父批次已经创建的直接重试批次。
	BatchChild(context.Context, DocumentScope, string) (Batch, error)
	// InsertBatch、InsertBatchItem 和 CloseBatch 在当前治理事务内写入批次关系。
	InsertBatch(context.Context, Batch) error
	InsertBatchItem(context.Context, BatchItem, time.Time) error
	CloseBatch(context.Context, DocumentScope, string, time.Time) error
}

func batchFingerprint(v any) string {
	// 1. 调用者只传递无自定义序列化的已验证结构。
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// CreateBatch 受理上传清单、批量重解析或指定失败版本。资料不合格时整笔回滚。
func (s *DocumentService) CreateBatch(ctx context.Context, secret string, scope DocumentScope, in BatchCreate, key, request string) (out Batch, err error) {
	if key != "" && !kbUUID(key) {
		return out, ErrValidation
	}
	// 1. 规范化请求，同一个键不允许替换文件数量或目标集合。
	switch in.Type {
	case "upload":
		meta := KnowledgeBase{Tags: []string{}}
		in.Meta.Title = strings.TrimSpace(in.Meta.Title)
		if in.Total < 1 || in.Total > BatchLimit || len(in.IDs) != 0 || !kbText(in.Meta.Title, 255) || applyKBMutation(&meta, KBMutation{Tags: &in.Meta.Tags}) != nil {
			return out, ErrValidation
		}
		in.Meta.Tags = meta.Tags
	case "reparse", "retry_failed":
		if len(in.IDs) == 0 || len(in.IDs) > BatchLimit || in.Total != 0 || in.Meta.Title != "" || len(in.Meta.Tags) != 0 {
			return out, ErrValidation
		}
		in.IDs = append([]string(nil), in.IDs...)
		seen := map[string]bool{}
		for i, id := range in.IDs {
			id = strings.ToLower(id)
			if !kbUUID(id) || seen[id] {
				return out, ErrValidation
			}
			in.IDs[i], seen[id] = id, true
		}
		sort.Strings(in.IDs)
		in.Total = len(in.IDs)
	default:
		return out, ErrValidation
	}
	fingerprint := batchFingerprint(in)
	err = s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		// 2. 同一发起人重放同键时只返回原批次，不创建新尝试。
		if key != "" {
			prior, err := tx.BatchByKey(ctx, scope, actor.ID, key)
			if err == nil {
				out = prior
				if prior.Fingerprint != fingerprint {
					return ErrOperationKey
				}
				return nil
			}
			if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		// 3. 在锁内验证整个重解析集合，一次返回全部需确认的旧版。
		docs := make(map[string]Document, len(in.IDs))
		if in.Type == "reparse" {
			var affected []ManualChangeDocument
			for _, id := range in.IDs {
				d, err := tx.Document(ctx, scope, id)
				if err != nil {
					return err
				}
				if d.Current == nil || canReplace(d) != nil {
					return ErrDocumentState
				}
				if m := manualChangeOf(d); !in.Acknowledge && m != nil {
					affected = append(affected, *m)
				}
				docs[id] = d
			}
			if len(affected) > 0 {
				return ManualChangeError{Documents: affected}
			}
		}
		at := now()
		b := Batch{ID: uuid.NewString(), Scope: scope, Type: in.Type, Creator: actor, CreatedAt: at, Total: in.Total, Key: key, Fingerprint: fingerprint, Meta: in.Meta}
		if in.Type != "upload" {
			b.ClosedAt = &at
		}
		if err := tx.InsertBatch(ctx, b); err != nil {
			return err
		}
		// 4. 版本、尝试与批次明细同事务，没有成功一半的批量受理。
		for _, id := range in.IDs {
			var v DocumentVersion
			var a DocumentAttempt
			var err error
			if in.Type == "reparse" {
				v, a, err = registerReparse(ctx, tx, docs[id], b.ID, request, actor)
			} else {
				v, a, err = registerRetry(ctx, tx, scope, id, request, actor, true)
			}
			if err != nil {
				return err
			}
			if err := addBatchAttempt(ctx, tx, b, v, a); err != nil {
				return err
			}
		}
		if err := tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "batch.create", b.ID, map[string]any{"type": b.Type, "total": b.Total}); err != nil {
			return err
		}
		out, err = tx.Batch(ctx, scope, b.ID)
		return err
	})
	return
}

func addBatchAttempt(ctx context.Context, tx Tx, b Batch, v DocumentVersion, a DocumentAttempt) error {
	return tx.InsertBatchItem(ctx, BatchItem{ID: uuid.NewString(), Scope: b.Scope, BatchID: b.ID, Filename: v.Filename, DocumentID: v.DocumentID, VersionID: v.ID, AttemptID: a.ID}, a.CreatedAt)
}

// RetryBatch 只重试已关闭且已完成批次中仍对应最新失败尝试的项；并发重放返回同一子批次。
func (s *DocumentService) RetryBatch(ctx context.Context, secret string, scope DocumentScope, id, request string) (out Batch, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	err = s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		// 1. 先读当前范围内的父批次；治理锁串行化单项与批次重试。
		parent, err := tx.Batch(ctx, scope, id)
		if err != nil {
			return err
		}
		if parent.FinishedAt == nil {
			return ErrBatchState
		}
		out, err = tx.BatchChild(ctx, scope, id)
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		items, err := tx.BatchItems(ctx, scope, id, BatchFilter{Limit: BatchLimit}, true)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return ErrNoFailedItems
		}
		// 2. 子批次只绑定新尝试；不重写父批次的结果和时间。
		at := now()
		b := Batch{ID: uuid.NewString(), Scope: scope, Type: "retry_failed", Parent: parent.ID, Creator: actor, CreatedAt: at, ClosedAt: &at, Total: len(items)}
		if err := tx.InsertBatch(ctx, b); err != nil {
			return err
		}
		for _, item := range items {
			v, a, err := registerRetry(ctx, tx, scope, item.VersionID, request, actor, true)
			if err != nil {
				return err
			}
			if err := addBatchAttempt(ctx, tx, b, v, a); err != nil {
				return err
			}
		}
		if err := tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "batch.retry_failed", b.ID, map[string]any{"parent_batch_id": parent.ID, "total": b.Total}); err != nil {
			return err
		}
		out, err = tx.Batch(ctx, scope, b.ID)
		return err
	})
	return
}

// CloseUploadBatch 停止接收新文件；尚未送达的文件留在客户端，不创建伪服务端任务。
func (s *DocumentService) CloseUploadBatch(ctx context.Context, secret string, scope DocumentScope, id, request string) (out Batch, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	err = s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		out, err = tx.Batch(ctx, scope, id)
		if err != nil {
			return err
		}
		if out.Type != "upload" {
			return ErrBatchState
		}
		if out.Creator.ID != actor.ID {
			return ErrForbidden
		}
		// 1. 关闭与上传登记竞争时，以先获得治理锁的事务为准。
		if out.ClosedAt == nil {
			if err := tx.CloseBatch(ctx, scope, id, now()); err != nil {
				return err
			}
			if err := tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "batch.close", id, map[string]any{"registered": out.Registered}); err != nil {
				return err
			}
			out, err = tx.Batch(ctx, scope, id)
		}
		return err
	})
	return
}

// ReadBatch 返回已授权同库批次及当前统计。
func (s *DocumentService) ReadBatch(ctx context.Context, secret string, scope DocumentScope, id string) (out Batch, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error { out, err = r.Batch(ctx, scope, id); return err })
	return
}

// ListBatches 返回同库批次分页，比页长多取一条。
func (s *DocumentService) ListBatches(ctx context.Context, secret string, scope DocumentScope, f BatchFilter) (out []Batch, err error) {
	if !validBatchFilter(f) || !allowedBatchValue(f.Status, "open", "running", "completed", "completed_with_errors", "cancelled") || !allowedBatchValue(f.Type, "upload", "reparse", "retry_failed") {
		return nil, ErrValidation
	}
	f.Limit++
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error { out, err = r.Batches(ctx, scope, f); return err })
	return
}

// ListBatchItems 返回同库同批次的明细分页，过滤不会改变批次统计。
func (s *DocumentService) ListBatchItems(ctx context.Context, secret string, scope DocumentScope, id string, f BatchFilter) (out []BatchItem, err error) {
	if !kbUUID(id) {
		return nil, ErrNotFound
	}
	if !validBatchFilter(f) || !allowedBatchValue(f.Status, "pending", "queued", "processing", "succeeded", "failed", "skipped_duplicate", "cancelled") {
		return nil, ErrValidation
	}
	f.Limit++
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error {
		if _, err := r.Batch(ctx, scope, id); err != nil {
			return err
		}
		out, err = r.BatchItems(ctx, scope, id, f, false)
		return err
	})
	return
}

func validBatchFilter(f BatchFilter) bool {
	return f.Limit >= 1 && f.Limit <= 100 && (f.After == "" || kbUUID(f.After))
}

func allowedBatchValue(v string, values ...string) bool {
	if v == "" {
		return true
	}
	for _, value := range values {
		if v == value {
			return true
		}
	}
	return false
}
