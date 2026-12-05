package governance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"sort"
	"strings"

	"github.com/google/uuid"
)

// CompleteUpload 按已授权的会话合并分片并登记首版或新版，批次取自已保存的清单。
// 完成响应丢失后可重复调用，返回原登记结果或原重复文档；缺少分片时仍可补传。
func (s *DocumentService) CompleteUpload(ctx context.Context, secret string, scope DocumentScope, id, requestID string) (Document, DocumentVersion, error) {
	u, err := s.loadUpload(ctx, secret, scope, id)
	if err != nil {
		return Document{}, DocumentVersion{}, err
	}
	if u.Outcome != "open" {
		var doc Document
		var version DocumentVersion
		err := s.read(ctx, secret, scope, "write", func(r KBReader) error {
			var err error
			doc, version, err = uploadResult(ctx, r, u)
			return err
		})
		return doc, version, err
	}
	if u.Manifest.Size > s.FileLimit() {
		return Document{}, DocumentVersion{}, ErrFileSize
	}
	// 1. 合并、读取和计算原件摘要都在事务外执行。数据库只登记完整原件。
	v := u.version()
	v.SHA256, err = s.sealUpload(ctx, u)
	if err != nil {
		return Document{}, DocumentVersion{}, err
	}
	var doc Document
	var duplicate DuplicateDocumentError
	// 2. 在治理写锁下复核授权、有效期和本次上传终态，再原子登记版本、任务和审计。
	err = s.write(ctx, secret, u.Scope, false, func(tx Tx, actor User) error {
		current, err := tx.UploadSessionByID(ctx, u.Scope, actor.ID, id)
		if err != nil {
			return err
		}
		if !now().Before(current.ExpiresAt) {
			return ErrUploadExpired
		}
		if current.Outcome != "open" {
			doc, v, err = uploadResult(ctx, tx, current)
			return err
		}
		doc, v, err = registerCompletedUpload(ctx, tx, actor, u, v, requestID)
		if errors.As(err, &duplicate) {
			return tx.FinishUploadSession(ctx, id, "duplicate", duplicate.DocumentID)
		}
		if err != nil {
			return err
		}
		return tx.FinishUploadSession(ctx, id, "completed", v.ID)
	})
	if err == nil && duplicate.DocumentID != "" {
		err = duplicate
	}
	return doc, v, err
}

func (s *DocumentService) sealUpload(ctx context.Context, u UploadSession) (string, error) {
	key := u.version().ObjectKey()
	parts, err := s.Multipart.Parts(ctx, key, u.MultipartID)
	if err == nil {
		// 1. S3 返回的实际分片必须与浏览器登记的完整清单和字节数相符。
		if len(parts) != len(u.Manifest.Hashes) {
			return "", ErrUploadIncomplete
		}
		sort.Slice(parts, func(i, j int) bool { return parts[i].Number < parts[j].Number })
		for i, part := range parts {
			if part.Number != i+1 || part.Size != u.Manifest.partSize(i+1) || part.ETag == "" {
				return "", ErrUploadIncomplete
			}
		}
		err = s.Multipart.Complete(ctx, key, u.MultipartID, parts)
	}
	if err != nil && !errors.Is(err, ErrMultipartGone) {
		return "", err
	}
	// 2. 原件 SHA-256 用于现有去重和解析完整性检查。流式校验，内存占用与文件大小无关。
	file, size, err := s.Objects.Open(ctx, key)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if size != u.Manifest.Size {
		return "", ErrUploadPart
	}
	whole := sha256.New()
	for i, expected := range u.Manifest.Hashes {
		part := sha256.New()
		if _, err := io.CopyN(io.MultiWriter(whole, part), file, u.Manifest.partSize(i+1)); err != nil {
			return "", err
		}
		if hex.EncodeToString(part.Sum(nil)) != expected {
			return "", ErrUploadPart
		}
	}
	return hex.EncodeToString(whole.Sum(nil)), nil
}

func uploadResult(ctx context.Context, r KBReader, u UploadSession) (Document, DocumentVersion, error) {
	if u.Outcome == "duplicate" {
		return Document{}, DocumentVersion{}, DuplicateDocumentError{DocumentID: u.ResultID}
	}
	doc, err := r.Document(ctx, u.Scope, u.DocumentID)
	if err != nil {
		return doc, DocumentVersion{}, err
	}
	version, err := r.DocumentVersion(ctx, u.Scope, u.ResultID)
	return doc, version, err
}

func registerCompletedUpload(ctx context.Context, tx Tx, actor User, u UploadSession, v DocumentVersion, request string) (Document, DocumentVersion, error) {
	scope, m := u.Scope, u.Manifest
	batchID := m.BatchID
	v.Creator, v.CreatedAt = actor, now()
	a := DocumentAttempt{ID: uuid.NewString(), VersionID: v.ID, Number: 1, Actor: actor, RequestID: request, Trigger: "upload", Status: "queued", CreatedAt: v.CreatedAt}
	// 1. 换版复核可替换状态与人工修改确认，沿用已有版本和解析登记规则。
	if m.DocumentID != "" {
		doc, err := uploadTarget(ctx, tx, scope, actor.ID, m)
		if err != nil {
			return doc, v, err
		}
		v.Number = doc.Latest.Number + 1
		if err := tx.InsertVersion(ctx, v, a); err != nil {
			return doc, v, err
		}
		return doc, v, tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "doc.new_version", doc.ID, map[string]any{"version_id": v.ID, "attempt_id": a.ID})
	}
	// 2. 首次导入沿用批次容量及内容去重，重复原件入批次时只登记跳过明细。
	title := strings.TrimSpace(m.Title)
	if title == "" {
		title = m.Filename
	}
	meta := KnowledgeBase{Tags: []string{}}
	if err := applyKBMutation(&meta, KBMutation{Tags: &m.Tags}); err != nil {
		return Document{}, v, err
	}
	doc := Document{ID: v.DocumentID, Scope: scope, Title: title, SourceType: "upload", Tags: meta.Tags,
		BuiltinMetadata: cloneMetadataMap(m.Builtin), Metadata: cloneMetadataMap(m.Metadata), MetadataVersion: 1, MetadataSync: "synced",
		Creator: actor, CreatedAt: v.CreatedAt, UpdatedAt: v.CreatedAt, Latest: v}
	var item BatchItem
	if batchID != "" {
		b, err := uploadBatch(ctx, tx, scope, actor.ID, m)
		if err != nil {
			return doc, v, err
		}
		if strings.TrimSpace(m.Title) == "" && b.Meta.Title != "" {
			doc.Title = b.Meta.Title
		}
		if m.Tags == nil && b.Meta.Tags != nil {
			doc.Tags = b.Meta.Tags
		}
		if len(b.Meta.Builtin) > 0 || len(b.Meta.Metadata) > 0 {
			doc.BuiltinMetadata = mergeMetadataDefaults(b.Meta.Builtin, m.Builtin)
			doc.Metadata = mergeMetadataDefaults(b.Meta.Metadata, m.Metadata)
		}
		item = BatchItem{ID: uuid.NewString(), Scope: scope, BatchID: b.ID, Filename: v.Filename, DocumentID: v.DocumentID, VersionID: v.ID,
			UploadKey: m.batchUploadKey(), AttemptID: a.ID, Fingerprint: batchFingerprint([]any{v.SHA256, v.Filename, doc.Title, doc.Tags, doc.BuiltinMetadata, doc.Metadata})}
	}
	// 3. 按当前知识库 Schema 校验断点续传携带的最终元数据，确保合并后仍是可发布的快照。
	schema, err := tx.MetadataSchema(ctx, scope.Space, scope.KB)
	if err != nil {
		return doc, v, err
	}
	builtin, err := normalizeBuiltinMetadata(doc, &doc.BuiltinMetadata)
	if err != nil {
		return doc, v, err
	}
	if err := validateDocumentMetadata(schema, doc.Metadata); err != nil {
		return doc, v, err
	}
	doc.BuiltinMetadata = builtin
	if err := tx.InsertDocument(ctx, doc, a, nil); err != nil {
		var duplicate DuplicateDocumentError
		if batchID != "" && errors.As(err, &duplicate) {
			item.DocumentID, item.VersionID, item.AttemptID = duplicate.DocumentID, "", ""
			if batchErr := tx.InsertBatchItem(ctx, item, v.CreatedAt); batchErr != nil {
				return doc, v, batchErr
			}
		}
		return doc, v, err
	}
	if batchID != "" {
		if err := tx.InsertBatchItem(ctx, item, v.CreatedAt); err != nil {
			return doc, v, err
		}
	}
	return doc, v, tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "doc.upload", doc.ID, map[string]any{"version_id": v.ID, "attempt_id": a.ID})
}
