package governance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/ingest"
)

// UploadVersion 校验原文档及编辑权限，用独立对象键保存新版并登记解析尝试。
// 返回已排队版本；文档撤下或已有在途版本时返回状态冲突。
func (s *DocumentService) UploadVersion(ctx context.Context, secret string, scope DocumentScope, id, request string, in DocumentUpload) (DocumentVersion, error) {
	var v DocumentVersion
	if !kbUUID(id) {
		return v, ErrNotFound
	}
	if !ingest.SupportedFilename(in.Filename) {
		return v, ErrFileFormat
	}
	if len(in.Data) == 0 {
		return v, ErrValidation
	}
	if int64(len(in.Data)) > s.FileLimit() {
		return v, ErrFileSize
	}
	scope.KB = strings.ToLower(scope.KB)
	// 1. 上传对象前先校验，拒绝无权或不允许换版的文档。
	if err := s.read(ctx, secret, scope, "write", func(r KBReader) error {
		d, err := r.Document(ctx, scope, id)
		if err != nil {
			return err
		}
		if err := canReplace(d); err != nil {
			return err
		}
		return requireManualAck(d, in.Acknowledge)
	}); err != nil {
		return v, err
	}
	at := now()
	sum := sha256.Sum256(in.Data)
	v = DocumentVersion{ID: uuid.NewString(), DocumentID: strings.ToLower(id), Scope: scope, Filename: in.Filename, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(in.Data)), Status: "queued", Attempt: 1, CreatedAt: at}
	if err := s.Objects.Put(ctx, v.ObjectKey(), in.Data); err != nil {
		return DocumentVersion{}, err
	}
	// 2. 治理锁内重读最新版本、分配版本号，同时登记尝试及审计。
	err := s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		d, err := tx.Document(ctx, scope, id)
		if err != nil {
			return err
		}
		if err := canReplace(d); err != nil {
			return err
		}
		if err := requireManualAck(d, in.Acknowledge); err != nil {
			return err
		}
		v.Number, v.Creator = d.Latest.Number+1, actor
		a := DocumentAttempt{ID: uuid.NewString(), VersionID: v.ID, Number: 1, Actor: actor, RequestID: request, Trigger: "upload", Status: "queued", CreatedAt: at}
		if err := tx.InsertVersion(ctx, v, a); err != nil {
			return err
		}
		return tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "doc.new_version", id, map[string]any{"version_id": v.ID, "attempt_id": a.ID})
	})
	// 3. 只回收明确未提交的对象，不覆盖已有原件。
	var duplicate DuplicateDocumentError
	if errors.As(err, &duplicate) || errors.Is(err, ErrDocumentState) || errors.Is(err, ErrManualChanges) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnauthenticated) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if cleanupErr := s.Objects.Remove(cleanup, v.ObjectKey()); cleanupErr != nil {
			return DocumentVersion{}, cleanupErr
		}
	}
	return v, err
}

func canReplace(d Document) error {
	if d.Withdrawal != nil || d.Latest.Status == "queued" || d.Latest.Status == "processing" ||
		(d.Latest.Status == "completed" && d.Latest.PublishedSeq == 0 && d.Latest.SupersededSeq == 0 && (d.Latest.Number != 1 || d.Latest.HasPublication)) {
		return ErrDocumentState
	}
	return nil
}

// Reparse 为当前生效原件登记新版本；key 重放时返回原请求对应版本。
func (s *DocumentService) Reparse(ctx context.Context, secret string, scope DocumentScope, id, key, request string, acknowledge bool) (v DocumentVersion, err error) {
	if !kbUUID(id) {
		return v, ErrNotFound
	}
	if key != "" && !kbUUID(key) {
		return v, ErrValidation
	}
	if key == "" {
		key = uuid.NewString()
	}
	err = s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		// 1. 治理锁内优先返回已登记的版本，再判断是否允许创建新版本。
		v, err = tx.ReparseVersion(ctx, scope, id, key)
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		d, err := tx.Document(ctx, scope, id)
		if err != nil {
			return err
		}
		if d.Current == nil || canReplace(d) != nil {
			return ErrDocumentState
		}
		if err := requireManualAck(d, acknowledge); err != nil {
			return err
		}
		v, _, err = registerReparse(ctx, tx, d, key, request, actor)
		return err
	})
	return
}

// registerReparse 在已授权的治理事务内登记版本及尝试，返回两者供单笔或批次使用。
func registerReparse(ctx context.Context, tx Tx, d Document, key, request string, actor User) (DocumentVersion, DocumentAttempt, error) {
	// 1. 直接指向原件根版本，不复制对象，也不继承旧版的解析产物。
	source := *d.Current
	root := source.OriginalID
	if root == "" {
		root = source.ID
	}
	at := now()
	v := DocumentVersion{ID: uuid.NewString(), DocumentID: d.ID, OriginalID: root, ReparseKey: key, Scope: source.Scope, Number: d.Latest.Number + 1,
		Filename: source.Filename, SHA256: source.SHA256, Size: source.Size, Status: "queued", Attempt: 1, Creator: actor, CreatedAt: at}
	a := DocumentAttempt{ID: uuid.NewString(), VersionID: v.ID, Number: 1, Actor: actor, RequestID: request, Trigger: "reparse", Status: "queued", CreatedAt: at}
	if err := tx.InsertVersion(ctx, v, a); err != nil {
		return v, a, err
	}
	return v, a, tx.AuditKB(ctx, actor.ID, d.Scope.Space, d.Scope.KB, request, "doc.reparse", d.ID, map[string]any{"version_id": v.ID, "attempt_id": a.ID})
}

// Withdraw 接收同库文档 UUID 及 1–500 字原因，仅有内容权限的 Owner/Admin 可执行。
// 已撤下时返回原状态；首次撤下在同一事务记录权威状态和审计。
func (s *DocumentService) Withdraw(ctx context.Context, secret string, scope DocumentScope, id, request, reason string) (out Document, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || !kbText(reason, 500) {
		return out, ErrValidation
	}
	err = s.write(ctx, secret, scope, true, func(tx Tx, actor User) error {
		d, err := tx.Document(ctx, scope, id)
		if err != nil {
			return err
		}
		if d.Withdrawal != nil && d.RestoreState != "pending" {
			out = d
			return nil
		}
		if d.Current == nil {
			return ErrDocumentState
		}
		// 1. 提交权威撤下状态，不依赖 OpenSearch 正常运行。
		if err := tx.WithdrawDocument(ctx, scope, id, DocumentWithdrawal{At: now(), By: actor, Reason: reason}); err != nil {
			return err
		}
		if err := tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "doc.withdraw", id, map[string]any{"version_id": d.Current.ID}); err != nil {
			return err
		}
		out, err = tx.Document(ctx, scope, id)
		return err
	})
	return
}

// Restore 在同库的已撤下文档上登记恢复，复用最后生效版本的切片和原件。
// 返回仍不可检索的详情。重复提交活跃任务时返回原状态，恢复只使用库当前绑定的物理目标。
func (s *DocumentService) Restore(ctx context.Context, secret string, scope DocumentScope, id, request string) (out Document, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	err = s.write(ctx, secret, scope, true, func(tx Tx, actor User) error {
		// 1. 同事务复核操作者、库通道及目标，没有已发布产物时不可恢复。
		d, err := tx.Document(ctx, scope, id)
		if err != nil {
			return err
		}
		k, err := tx.KB(ctx, scope.Space, scope.KB)
		if err != nil {
			return err
		}
		vectorReady := true
		if k.Channels.Vector {
			active, err := activeVectorBinding(ctx, tx, k)
			if errors.Is(err, ErrVectorUnavailable) {
				return ErrDocumentState
			}
			if err != nil {
				return err
			}
			if active != nil {
				vectorReady = s.VectorFactory != nil && s.Auth.SpaceModelsEnabled() && k.VectorTarget == active.ShadowTarget
			} else {
				vectorReady = s.VectorRestoreTarget != "" && s.VectorProfileHash != "" && k.VectorTarget == s.VectorRestoreTarget && k.VectorProfileHash == s.VectorProfileHash
			}
		}
		if d.Withdrawal == nil || d.Current == nil || d.Current.ChunkCount == 0 || !k.Channels.BM25 || !vectorReady || s.RestoreTarget == "" || k.PublicationTarget != s.RestoreTarget {
			return ErrDocumentState
		}
		if d.RestoreState == "pending" {
			out = d
			return nil
		}
		// 2. 预留目标版本的有效哈希，同事务登记恢复任务和审计。
		attempt, err := tx.BeginRestore(ctx, d, actor, request, now())
		if err != nil {
			return err
		}
		if err := tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "doc.restore", id, map[string]any{"version_id": d.Current.ID, "attempt_id": attempt}); err != nil {
			return err
		}
		out, err = tx.Document(ctx, scope, id)
		return err
	})
	return
}
