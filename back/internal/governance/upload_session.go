package governance

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"myai-knowledge/internal/ingest"
)

const (
	UploadPartBytes = 8 << 20
	UploadParallel  = 3
	// UploadSessionTTL 是浏览器分片上传会话的有效期，过期后由后台回收未完成对象。
	UploadSessionTTL = 24 * time.Hour
)

var (
	ErrUploadIncomplete = errors.New("upload_parts_missing")
	ErrUploadPart       = errors.New("upload_part_invalid")
	ErrUploadExpired    = errors.New("upload_session_expired")
	ErrUploadCapacity   = errors.New("upload_session_limit")
	ErrMultipartGone    = errors.New("multipart_upload_gone")
)

type UploadManifest struct {
	Filename    string   `json:"filename"`             // 原件文件名，扩展名选择解析器。
	Size        int64    `json:"size_bytes"`           // 完整原件字节数。
	Hashes      []string `json:"part_sha256"`          // 按分片序号排列的 SHA-256，小写十六进制。
	BatchID     string   `json:"batch_id,omitempty"`   // 首次上传的批次 UUID，创建后不可变更。
	BatchItem   int      `json:"batch_item,omitempty"` // 批次内从 1 开始的文件序号。
	DocumentID  string   `json:"document_id"`          // 换版目标 UUID。首次导入为空。
	Title       string   `json:"title"`                // 首次导入的标题，可为空。
	Tags        []string `json:"tags"`                 // 首次导入的标签，可为空。
	Builtin     map[string]any `json:"builtin"`        // 首次导入的内置元数据，可为空。
	Metadata    map[string]any `json:"metadata"`       // 首次导入的自定义元数据，可为空。
	Acknowledge bool     `json:"acknowledge"`          // 换版时确认旧版本修订不会自动继承。
}

type UploadSession struct {
	ID          string         // 上传会话 UUID。
	Scope       DocumentScope  // 授权所属空间和知识库。
	Actor       string         // 发起账号 UUID。
	Fingerprint string         // 内容清单和登记参数的摘要。
	Manifest    UploadManifest // 已验证的分片摘要和登记参数。
	DocumentID  string         // 首次导入预留或换版实际文档 UUID。
	VersionID   string         // 预留的版本 UUID，决定原件对象键。
	MultipartID string         // 私有 S3 分片上传标识，仅服务端使用。
	ExpiresAt   time.Time      // 会话提交的截止时间。
	Outcome     string         // open、completed 或 duplicate。
	ResultID    string         // 成功版本 UUID 或重复文档 UUID。
}

type UploadPart struct {
	Number int    // 从 1 开始的分片序号。
	Size   int64  // 对象存储实际登记的分片字节数。
	ETag   string // 对象存储返回的分片 ETag，仅用于合并。
}

type UploadProgress struct {
	ID        string    // 上传会话 UUID。
	Received  []int     // 已存储的分片序号。
	ExpiresAt time.Time // 会话的 UTC 到期时间。
}

type MultipartObjects interface {
	// Start 以对象键创建分片任务，返回对象存储会话标识。
	Start(ctx context.Context, key string) (string, error)
	// PutPart 写入指定序号的已校验字节。成功可通过 Parts 查到。
	PutPart(ctx context.Context, key, id string, number int, data []byte, digest string) error
	// Parts 返回已存储分片。任务已回收或合并时返回 ErrMultipartGone。
	Parts(ctx context.Context, key, id string) ([]UploadPart, error)
	// Complete 按传入 ETag 顺序生成原件。任务已消失时返回 ErrMultipartGone。
	Complete(ctx context.Context, key, id string, parts []UploadPart) error
	// Abort 中止未完成任务。上传已消失视为成功。
	Abort(ctx context.Context, key, id string) error
}

type UploadSessionReader interface {
	// UploadSessionByID 按库与发起人读取会话，越界时返回 ErrNotFound。
	UploadSessionByID(ctx context.Context, scope DocumentScope, actor, id string) (UploadSession, error)
	// FindUploadSession 按库、发起人、清单摘要读取未过期会话。
	FindUploadSession(ctx context.Context, scope DocumentScope, actor, fingerprint string, at time.Time) (UploadSession, error)
}

type UploadSessionWriter interface {
	// CreateUploadSession 登记私有对象会话。每用户的未完成会话数达到上限时返回 ErrUploadCapacity。
	CreateUploadSession(ctx context.Context, session UploadSession, at time.Time) error
	// FinishUploadSession 在同一事务登记幂等终态及其结果 UUID。
	FinishUploadSession(ctx context.Context, id, outcome, result string) error
}

type UploadSessionSweeper interface {
	// ExpiredUploadSessions 分页返回已进入回收窗口的会话，供后台回收。
	ExpiredUploadSessions(ctx context.Context, before time.Time, limit int) ([]UploadSession, error)
	// DeleteExpiredUploadSession 在对象回收确认后移除指定的过期会话。
	DeleteExpiredUploadSession(ctx context.Context, id string, before time.Time) error
}

// FileLimit 返回该服务允许登记的原件字节上限。未组装部署配置时使用默认值。
func (s *DocumentService) FileLimit() int64 {
	if s.MaxFileBytes == 0 {
		return ingest.DefaultFileBytes
	}
	return s.MaxFileBytes
}

func (m UploadManifest) partSize(number int) int64 {
	if number < 1 || number > len(m.Hashes) {
		return 0
	}
	return min(int64(UploadPartBytes), m.Size-int64(number-1)*UploadPartBytes)
}

func (u UploadSession) version() DocumentVersion {
	return DocumentVersion{ID: u.VersionID, DocumentID: u.DocumentID, Scope: u.Scope, Number: 1,
		Filename: u.Manifest.Filename, Size: u.Manifest.Size, Status: "queued", Attempt: 1}
}

func validUploadManifest(m UploadManifest, maxBytes int64) error {
	if !ingest.SupportedFilename(m.Filename) {
		return ErrFileFormat
	}
	if m.Size > maxBytes {
		return ErrFileSize
	}
	if m.Size < 1 || int64(len(m.Hashes)) != (m.Size+UploadPartBytes-1)/UploadPartBytes || !kbText(m.Title, 255) {
		return ErrValidation
	}
	if (m.BatchID != "" && (!kbUUID(m.BatchID) || m.BatchItem < 1 || m.BatchItem > BatchLimit)) || (m.BatchID == "" && m.BatchItem != 0) {
		return ErrValidation
	}
	if m.DocumentID != "" && (!kbUUID(m.DocumentID) || m.Title != "" || len(m.Tags) != 0 || len(m.Builtin) != 0 || len(m.Metadata) != 0 || m.BatchID != "") {
		return ErrValidation
	}
	if len(m.Builtin) > 4 || len(m.Metadata) > MaxMetadataAttributesPerDocument || !utf8.ValidString(m.Filename) {
		return ErrValidation
	}
	if encoded, err := json.Marshal(struct{ Builtin, Metadata map[string]any }{m.Builtin, m.Metadata}); err != nil || len(encoded) > 8<<10 {
		return ErrValidation
	}
	for _, h := range m.Hashes {
		if decoded, err := hex.DecodeString(h); err != nil || len(decoded) != sha256.Size || h != strings.ToLower(h) {
			return ErrValidation
		}
	}
	return applyKBMutation(&KnowledgeBase{}, KBMutation{Tags: &m.Tags})
}

// uploadBatch 读取绑定批次并验证发起人、批次类型和可提交状态。
func uploadBatch(ctx context.Context, r KBReader, scope DocumentScope, actor string, m UploadManifest) (Batch, error) {
	b, err := r.Batch(ctx, scope, m.BatchID)
	if err != nil {
		return b, err
	}
	if b.Creator.ID != actor || b.Type != "upload" {
		return b, ErrForbidden
	}
	if b.ClosedAt != nil || b.Registered >= b.Total {
		return b, ErrBatchState
	}
	if m.BatchItem > b.Total {
		return b, ErrValidation
	}
	_, err = r.BatchUpload(ctx, scope, m.BatchID, m.batchUploadKey())
	if errors.Is(err, ErrNotFound) {
		return b, nil
	}
	if err == nil {
		err = ErrOperationKey
	}
	return b, err
}

// batchUploadKey 为批次内一个位置生成固定操作键，避免会话更换后重复占用位置。
func (m UploadManifest) batchUploadKey() string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("knowledge-multipart:"+m.BatchID+":"+strconv.Itoa(m.BatchItem))).String()
}

// uploadTarget 校验换版或批次登记目标，返回适用的状态冲突。
func uploadTarget(ctx context.Context, r KBReader, scope DocumentScope, actor string, m UploadManifest) (Document, error) {
	if m.BatchID != "" {
		_, err := uploadBatch(ctx, r, scope, actor, m)
		return Document{}, err
	}
	if m.DocumentID == "" {
		return Document{}, nil
	}
	d, err := r.Document(ctx, scope, m.DocumentID)
	if err != nil {
		return d, err
	}
	if err := canReplace(d); err != nil {
		return d, err
	}
	return d, requireManualAck(d, m.Acknowledge)
}

// StartUpload 查找或创建当前用户的上传会话。返回已保存分片供客户端续传。
func (s *DocumentService) StartUpload(ctx context.Context, secret string, scope DocumentScope, m UploadManifest) (UploadProgress, error) {
	// 1. 凭内容清单重用会话。库授权和换版条件在远程调用前校验。
	if err := validUploadManifest(m, s.FileLimit()); err != nil {
		return UploadProgress{}, err
	}
	scope.Space, scope.KB = strings.ToLower(scope.Space), strings.ToLower(scope.KB)
	m.DocumentID, m.BatchID = strings.ToLower(m.DocumentID), strings.ToLower(m.BatchID)
	fingerprint := batchFingerprint(m)
	var u UploadSession
	err := s.readWithActor(ctx, secret, scope, "write", func(r KBReader, actor User) error {
		var err error
		u, err = r.FindUploadSession(ctx, scope, actor.ID, fingerprint, now())
		if errors.Is(err, ErrNotFound) {
			_, err = uploadTarget(ctx, r, scope, actor.ID, m)
			if err == nil && m.DocumentID == "" {
				err = s.validateUploadMetadataDefaults(ctx, r, scope, actor.ID, m)
			}
		}
		return err
	})
	if err != nil {
		return UploadProgress{}, err
	}
	if u.ID != "" {
		return s.uploadProgress(ctx, u)
	}
	// 2. 先在 S3 获取私有上传标识，再在短事务内复核授权并登记。并发创建时回收多余会话。
	u = UploadSession{ID: uuid.NewString(), Scope: scope, DocumentID: m.DocumentID, VersionID: uuid.NewString(),
		Manifest: m, Fingerprint: fingerprint, Outcome: "open", ExpiresAt: now().Add(UploadSessionTTL)}
	if u.DocumentID == "" {
		u.DocumentID = uuid.NewString()
	}
	key := u.version().ObjectKey()
	u.MultipartID, err = s.Multipart.Start(ctx, key)
	if err != nil {
		return UploadProgress{}, err
	}
	storageID := u.MultipartID
	created := false
	err = s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		prior, err := tx.FindUploadSession(ctx, scope, actor.ID, fingerprint, now())
		if err == nil {
			u = prior
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if _, err := uploadTarget(ctx, tx, scope, actor.ID, m); err != nil {
			return err
		}
		u.Actor = actor.ID
		if err := tx.CreateUploadSession(ctx, u, now()); err != nil {
			return err
		}
		created = true
		return nil
	})
	if !created && (err == nil || errors.Is(err, ErrUploadCapacity) || errors.Is(err, ErrBatchState) || errors.Is(err, ErrOperationKey) || errors.Is(err, ErrValidation) || errors.Is(err, ErrDocumentState) || errors.Is(err, ErrManualChanges) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnauthenticated)) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if cleanupErr := s.Multipart.Abort(cleanup, key, storageID); cleanupErr != nil {
			return UploadProgress{}, cleanupErr
		}
	}
	if err != nil {
		return UploadProgress{}, err
	}
	return s.uploadProgress(ctx, u)
}

func (s *DocumentService) validateUploadMetadataDefaults(ctx context.Context, reader KBReader, scope DocumentScope, actor string, manifest UploadManifest) error {
	if !s.MetadataFilteringEnabled && (len(manifest.Metadata) > 0 || hasUserBuiltinMetadata(manifest.Builtin)) {
		return ErrSearchUnavailable
	}
	if !s.MetadataFilteringEnabled {
		return nil
	}
	metadata, builtin := cloneMetadataMap(manifest.Metadata), cloneMetadataMap(manifest.Builtin)
	if manifest.BatchID != "" {
		batch, err := uploadBatch(ctx, reader, scope, actor, manifest)
		if err != nil {
			return err
		}
		metadata = mergeMetadataDefaults(batch.Meta.Metadata, metadata)
		builtin = mergeMetadataDefaults(batch.Meta.Builtin, builtin)
	}
	schema, err := reader.MetadataSchema(ctx, scope.Space, scope.KB)
	if err != nil {
		return err
	}
	document := Document{Scope: scope, SourceType: "upload", CreatedAt: now()}
	if _, err := normalizeBuiltinMetadata(document, &builtin); err != nil {
		return err
	}
	return validateDocumentMetadata(schema, metadata)
}

func (s *DocumentService) uploadProgress(ctx context.Context, u UploadSession) (UploadProgress, error) {
	p := UploadProgress{ID: u.ID, Received: []int{}, ExpiresAt: u.ExpiresAt}
	if u.Outcome != "open" {
		for i := range u.Manifest.Hashes {
			p.Received = append(p.Received, i+1)
		}
		return p, nil
	}
	parts, err := s.Multipart.Parts(ctx, u.version().ObjectKey(), u.MultipartID)
	// 1. 合并完成但事务响应中断时，原件仍可在确认接口中校验并登记。
	if errors.Is(err, ErrMultipartGone) {
		file, size, openErr := s.Objects.Open(ctx, u.version().ObjectKey())
		if openErr != nil {
			return p, ErrUploadExpired
		}
		_ = file.Close()
		if size != u.Manifest.Size {
			return p, ErrUploadPart
		}
		for i := range u.Manifest.Hashes {
			p.Received = append(p.Received, i+1)
		}
		return p, nil
	}
	if err != nil {
		return p, err
	}
	for _, part := range parts {
		if u.Manifest.partSize(part.Number) == part.Size && part.Size > 0 {
			p.Received = append(p.Received, part.Number)
		}
	}
	return p, nil
}

func (s *DocumentService) loadUpload(ctx context.Context, secret string, scope DocumentScope, id string) (UploadSession, error) {
	var u UploadSession
	if !kbUUID(id) {
		return u, ErrNotFound
	}
	err := s.readWithActor(ctx, secret, scope, "write", func(r KBReader, actor User) error {
		var err error
		u, err = r.UploadSessionByID(ctx, scope, actor.ID, id)
		return err
	})
	if err == nil && !now().Before(u.ExpiresAt) {
		err = ErrUploadExpired
	}
	return u, err
}

// UploadPart 接收指定会话及分片序号，从请求流读取该分片并验证长度及 SHA-256。
// 同序号、同内容可重试。成功表示对象存储已确认写入。
func (s *DocumentService) UploadPart(ctx context.Context, secret string, scope DocumentScope, id string, number int, body io.Reader) error {
	// 1. 在读取网络请求体前校验权限、会话和分片范围。
	u, err := s.loadUpload(ctx, secret, scope, id)
	if err != nil {
		return err
	}
	size := u.Manifest.partSize(number)
	if size == 0 {
		return ErrUploadPart
	}
	if u.Outcome != "open" {
		return nil
	}
	data := make([]byte, size+1)
	read, err := io.ReadFull(body, data)
	if !errors.Is(err, io.ErrUnexpectedEOF) || int64(read) != size {
		return ErrUploadPart
	}
	data = data[:read]
	sum := sha256.Sum256(data)
	digest := u.Manifest.Hashes[number-1]
	if hex.EncodeToString(sum[:]) != digest {
		return ErrUploadPart
	}
	// 2. 固定清单保证并行重传同一序号只会写相同字节。
	return s.Multipart.PutPart(ctx, u.version().ObjectKey(), u.MultipartID, number, data, digest)
}

// SweepUploads 在后台回收超时会话和未登记的对象，已经发布的原件不进入删除路径。
func (s *DocumentService) SweepUploads(ctx context.Context, store UploadSessionSweeper, logger *slog.Logger) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		bounded, cancel := context.WithTimeout(ctx, 25*time.Second)
		err := s.sweepUploads(bounded, store)
		cancel()
		if err != nil && ctx.Err() == nil {
			logger.Warn("过期上传会话回收失败", "event", "documents.upload_sweep_failed")
		}
	}
}

func (s *DocumentService) sweepUploads(ctx context.Context, store UploadSessionSweeper) error {
	// 1. 保留足够窗口让已收到的分片和合并请求退出，再回收 S3 中的暂存原件。
	before := now().Add(-3 * time.Minute)
	expired, err := store.ExpiredUploadSessions(ctx, before, 25)
	if err != nil {
		return err
	}
	var failure error
	for _, u := range expired {
		if u.Outcome != "completed" {
			key := u.version().ObjectKey()
			if err := s.Multipart.Abort(ctx, key, u.MultipartID); err != nil {
				failure = err
				continue
			}
			if err := s.Objects.Remove(ctx, key); err != nil {
				failure = err
				continue
			}
		}
		if err := store.DeleteExpiredUploadSession(ctx, u.ID, before); err != nil {
			failure = err
		}
	}
	return failure
}
