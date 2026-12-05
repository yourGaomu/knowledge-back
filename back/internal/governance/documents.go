package governance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/ingest"
)

var (
	ErrDocumentState = errors.New("version_state_conflict")
	ErrFileFormat    = errors.New("unsupported_format")
	ErrFileSize      = errors.New("file_too_large")
)

// DuplicateDocumentError 仅在完成当前库写授权后报告重复文档。
type DuplicateDocumentError struct {
	DocumentID string /* 当前库内已有文档的 UUID。 */
}

func (e DuplicateDocumentError) Error() string { return "duplicate_document" }

type DocumentScope struct {
	Space string // 空间 UUID。
	KB    string // 当前库 UUID。
}

type DocumentStats struct {
	Count      int64 // 文档数量。
	Published  int64 // 有生效版本且未撤下的文档数。
	Withdrawn  int64 // 已撤下并保留历史的文档数。
	Processing int64 // 正排队或解析中的文档数量。
	Failed     int64 // 最新解析失败的文档数量。
	Chunks     int64 // 已准备切片数量。
	Bytes      int64 // 原件总字节数。
}

type Document struct {
	ID              string              // 文档 UUID。
	Scope           DocumentScope       // 归属空间和知识库。
	Title           string              // 文档标题。
	SourceType      string              // 来源类型：upload、text 或 url。
	SourceURL       string              // 去除查询参数和片段的导入地址，上传原件时为空。
	Tags            []string            // 文档的标签，不参与鉴权。
	BuiltinMetadata map[string]any      // 服务端内置字段；来源和创建日期由文档事实计算。
	Metadata        map[string]any      // 按知识库 Schema 校验的用户自定义字段值。
	MetadataVersion int                 // 文档元数据乐观并发版本；初始值为 1。
	MetadataSync    string              // 当前元数据索引投影状态：synced、pending 或 failed。
	Creator         User                // 创建人摘要。
	CreatedAt       time.Time           // 首次登记时间。
	UpdatedAt       time.Time           // 文档更新时间。
	Latest          DocumentVersion     // 最新登记版本。
	Current         *DocumentVersion    // 最近生效的版本，撤下后仍保留引用。
	Withdrawal      *DocumentWithdrawal // 轻量撤下记录，未撤下时为空。
	RestoreState    string              // 空、pending（恢复中）或 blocked（恢复中止）。
	RestoreID       string              // 当前撤下代次关联的恢复尝试，用于复核任务身份。
	SearchTarget    string              // 当前可检索版本绑定的物理索引身份。
}

type DocumentWithdrawal struct {
	At     time.Time // 生效撤下时间。
	By     User      // 撤下操作人。
	Reason string    // 管理者填写的撤下原因，不写运行日志。
}

type DocumentVersion struct {
	ID             string             // 不可变版本 UUID。
	DocumentID     string             // 逻辑文档 UUID。
	OriginalID     string             // 重解析共享的原件根版本 UUID，空表示本版本拥有原件。
	ReparseKey     string             // 本文档本次重解析的幂等 UUID，仅用于登记。
	Scope          DocumentScope      // 从权威记录读取的库归属。
	Number         int                // 文档内版本号。
	Filename       string             // 安全的显示文件名。
	SHA256         string             // 原件完整性摘要。
	Size           int64              // 原件字节数。
	Status         string             // 解析链路状态，不代表检索发布。
	GraphStatus    string             // 图谱任务状态，空值用于刚登记、尚未发布的新版本。
	Attempt        int                // 当前尝试编号。
	ChunkCount     int                // 当前已提交切片数。
	Manual         ManualChangeCounts // 当前版本的人工修订和停用数量。
	ErrorCode      string             // 安全错误码，不含依赖错误原文。
	PublishedSeq   int64              // 正式发布序号，0 表示未发布。
	SupersededSeq  int64              // 被新版替换的序号，0 表示尚未被替换。
	Withdrawn      bool               // 所属文档已撤下，仅曾生效且未被替换的版本呈现为 withdrawn。
	Publishing     bool               // 发布账本已预留序号且仍在执行或重试。
	HasPublication bool               // 本版本曾登记发布任务，区别于迁移前无账本的历史解析产物。
	PublishedAt    *time.Time         // 权威发布时间，未发布时为空。
	WriteEpoch     int64              // 本次索引写入的单调版本，仅在 Worker 构造批次时赋值。
	Creator        User               // 版本登记人摘要。
	CreatedAt      time.Time          // 版本登记时间。
}

func (v DocumentVersion) Format() string {
	return strings.TrimPrefix(strings.ToLower(path.Ext(v.Filename)), ".")
}
func (v DocumentVersion) ObjectKey() string {
	id := v.ID
	if v.OriginalID != "" {
		id = v.OriginalID
	}
	return "knowledge/" + v.Scope.Space + "/" + v.Scope.KB + "/" + v.DocumentID + "/" + id + "/original"
}

type DocumentAttempt struct {
	ID                  string     // 队列唯一载荷：持久化尝试 UUID。
	VersionID           string     // 所属版本 UUID。
	Number              int        // 版本内尝试编号。
	Actor               User       // 触发操作的当前账号摘要。
	RequestID           string     // 受理请求关联 UUID。
	Trigger             string     // upload、retry、reparse 或复用既有产物的 restore。
	ParserStrategyID    string     // 本次尝试锁定的解析策略，不随管理员切换改变。
	ParserConfigVersion int64      // 创建尝试时的解析配置版本，用于复现和审计。
	Status              string     // 尝试状态。
	CreatedAt           time.Time  // 入队登记时间。
	StartedAt           *time.Time // 领取时间。
	FinishedAt          *time.Time // 结束时间。
	Lease               string     // 本次领取的随机标识。
	LeaseUntil          *time.Time // 租约的截止时间。
}

type DocumentUpload struct {
	Filename    string         // 文件名，不包含路径。
	Title       string         // 可选标题，缺省为文件名。
	Tags        []string       // 可选文档标签。
	Builtin     map[string]any // 可选内置元数据；来源和创建日期由服务端事实校验。
	Metadata    map[string]any // 可选自定义元数据；按知识库 Schema 校验。
	Data        []byte         // 已限长的原件字节。
	BatchID     string         // 可选上传批次 UUID。
	UploadKey   string         // 上传批次内的文件幂等 UUID。
	Acknowledge bool           // 换版时确认旧版人工修改不会继承。
}

// DocumentMetadataMutation 描述文档资料与元数据的 PATCH 变更。
type DocumentMetadataMutation struct {
	Title           *string         // 可选标题；未提供时保持原值。
	Tags            *[]string       // 可选标签完整列表；空数组表示清空。
	Builtin         *map[string]any // 可选内置字段完整对象；source/created_date 只读且须与文档事实一致。
	Metadata        *map[string]any // 可选自定义字段完整对象；空对象表示清空非必填值。
	ExpectedVersion int             // 必须匹配当前 metadata_version，避免并发覆盖。
}

// DocumentImportSource 保存通过外部导入方式创建文档时的来源及可选幂等摘要。
type DocumentImportSource struct {
	Type        string // 来源类型：url 或 text。
	URL         string // 不含查询参数和片段的展示地址；文本导入为空。
	Key         string // 可选。按创建人和知识库隔离的操作 UUID。
	Fingerprint string // 操作参数的 SHA-256 摘要，用于识别同键不同请求。
}

type DocumentFilter struct {
	Query                                            string                 // 名称搜索文本。
	Sort                                             string                 // 白名单排序字段与方向。
	Cursor                                           string                 // 当前页之前最后一个文档 UUID。
	Limit                                            int                    // 当前页大小。
	Processing, Publish, Graph, Source, Format, Tags []string               // 各筛选项；同字段多值取并集，标签取交集。
	Metadata                                         []SearchMetadataFilter // 按当前知识库 Schema 校验的类型化元数据条件。
	Withdrawn                                        bool                   // 是否仅查看撤下文档。
}

type DerivedBlock struct {
	ID        string                // 切片 UUID；IR 块无 UUID。
	Ordinal   int                   // 从 1 开始的原始序号。
	Text      string                // 解析文本，不含原件流。
	Source    ingest.Source         // 首处原件位置或 IR 原件定位。
	Structure ingest.BlockStructure // IR 块结构，切片不填。
	Spans     []ingest.SourceSpan   // 切片引用的全部版本内 IR 区间。
}

type DocumentReader interface {
	UploadSessionReader
	// LoadAttempt 按全局尝试 UUID 回查持久化任务和关联版本。
	LoadAttempt(context.Context, string) (DocumentAttempt, DocumentVersion, error)
	// FindURLImport 按知识库、创建人和导入键返回文档、首版及请求摘要。无记录返回 ErrNotFound。
	FindURLImport(ctx context.Context, scope DocumentScope, actorID, key string) (Document, DocumentVersion, string, error)
	// FindTextImport 按知识库、创建人和导入键返回文档、首版及请求摘要。无记录返回 ErrNotFound。
	FindTextImport(ctx context.Context, scope DocumentScope, actorID, key string) (Document, DocumentVersion, string, error)
	// Documents 返回同库筛选页，多取一条判断是否存在下一页。
	Documents(context.Context, DocumentScope, DocumentFilter) ([]Document, error)
	// Document 返回同库的文档与最新版本，或 ErrNotFound。
	Document(context.Context, DocumentScope, string) (Document, error)
	// DocumentVersions 返回同库同文档的版本，按版本号倒序。
	DocumentVersions(context.Context, DocumentScope, string) ([]DocumentVersion, error)
	// DocumentVersion 按空间、库及版本 UUID 读取版本。
	DocumentVersion(context.Context, DocumentScope, string) (DocumentVersion, error)
	// DocumentAttempts 返回已验证版本的尝试列表。
	DocumentAttempts(context.Context, string) ([]DocumentAttempt, error)
	// ReparseVersion 返回指定文档已登记的同键重解析版本。
	ReparseVersion(context.Context, DocumentScope, string, string) (DocumentVersion, error)
	// DerivedBlocks 对已验证版本按序号分页读取 IR 或切片，支持切片文本筛选。
	DerivedBlocks(context.Context, string, bool, int, int, string) ([]DerivedBlock, error)
}

type DocumentWriter interface {
	UploadSessionWriter
	// InsertVersion 将新版及解析尝试登记在原文档下，重复哈希时返回已有文档。
	InsertVersion(ctx context.Context, v DocumentVersion, a DocumentAttempt) error
	// WithdrawDocument 将已授权的文档标为撤下；不会删除原件或搜索投影。
	WithdrawDocument(ctx context.Context, scope DocumentScope, id string, withdrawal DocumentWithdrawal) error
	// MarkDocumentDeleted 在已撤下并安排索引清理后标记文档为逻辑删除，同时释放导入幂等键。
	MarkDocumentDeleted(context.Context, DocumentScope, string, time.Time) error
	// BeginRestore 原子预留原件哈希并登记恢复任务，返回新的尝试 UUID。
	BeginRestore(context.Context, Document, User, string, time.Time) (string, error)
	// AbortRestore 中止恢复、清理部分投影并释放预留；必须持有治理写锁。
	AbortRestore(context.Context, Publication, DocumentVersion, string, time.Time) error
	// InsertDocument 在当前事务登记文档、首版及首次尝试；重哈希返回当前库内的文档 ID。
	InsertDocument(ctx context.Context, d Document, a DocumentAttempt, source *DocumentImportSource) error
	// SaveDocumentMetadata 原子更新标题、标签和元数据值，并按 expectedVersion 检查并发版本。
	SaveDocumentMetadata(context.Context, DocumentScope, string, int, string, []string, map[string]any, map[string]any, time.Time) error
	// ScheduleDocumentMetadataProjection 在同一事务登记权威 metadata_version 对应的可重试索引投影。
	ScheduleDocumentMetadataProjection(context.Context, Document, KnowledgeBase, string, time.Time) error
	// ScheduleMetadataSchemaProjection 为当前知识库所有生效文档建立新 Schema 版本的过滤投影任务。
	ScheduleMetadataSchemaProjection(context.Context, string, string, int, string, time.Time) error
	// QueueRetry 登记新的尝试并重置失败版本；重哈希或非失败状态返回冲突。
	QueueRetry(context.Context, DocumentVersion, DocumentAttempt) error
	// LeaseAttempt 写入本次领取租约与处理中状态。
	LeaseAttempt(context.Context, DocumentAttempt, time.Time) error
	// FinishAttempt 在事务内保存派生产物与终态；失败时全部回滚。
	FinishAttempt(context.Context, DocumentAttempt, string, string, []ingest.Block, []ingest.Chunk, time.Time) error
}

type DocumentObjects interface {
	ingest.ObjectStore
	// Open 打开原件读取流并返回存储端长度；调用方负责关闭流。
	Open(context.Context, string) (io.ReadCloser, int64, error)
	// Remove 删除已确认没有引用的上传对象。
	Remove(context.Context, string) error
}

type DocumentService struct {
	Auth                     *Service                 // 已组装的治理服务，复用会话及写事务。
	Objects                  DocumentObjects          // 正式原件对象适配器。
	PDFRenderer              ingest.PDFPreviewer      // 受控 PDF 页数及页图生成入口，未设置时保持 IR 预览。
	Multipart                MultipartObjects         // 受控 S3 原生分片适配器，未组装时分片入口关闭。
	MaxFileBytes             int64                    // 部署配置允许的正式文件大小，0 时使用默认值。
	URLHTMLBytes             int64                    // 部署配置允许的公开网页下载字节数。
	URLFetcher               URLFetcher               // 公网抓取适配器，未设置时关闭 URL 导入。
	RestoreTarget            string                   // 已配置清理及恢复的物理索引身份；未配置不受理恢复。
	VectorRestoreTarget      string                   // 已配置的向量清理及恢复物理索引身份。
	VectorProfileHash        string                   // 当前部署唯一向量 Profile 的摘要。
	VectorFactory            VectorMaintenanceFactory // 每库活动目标的写入工厂，已装配时允许登记对应恢复任务。
	EmbeddingRebuildEnabled  bool                     // 仅在向量写入、检索和重建队列均已装配时开放设置。
	GraphProjectionEnabled   bool                     // 图谱 Worker、Neo4j 投影及模型出站装配完成后开放配置。
	MetadataFilteringEnabled bool                     // 只有 BM25 类型化过滤映射及投影 Worker 均已装配时才开放文档元数据写入。
}

// CheckUpload 检查会话是否能写入指定库，用于读取上传正文前的快速拒绝。
func (s *DocumentService) CheckUpload(ctx context.Context, secret string, scope DocumentScope) error {
	return s.read(ctx, secret, scope, "write", func(KBReader) error { return nil })
}

// Upload 保存有界原件，复查当前写权限后原子登记文档、版本、尝试及审计。
func (s *DocumentService) Upload(ctx context.Context, secret string, scope DocumentScope, request string, in DocumentUpload) (Document, error) {
	d, _, err := s.upload(ctx, secret, scope, request, in, nil)
	return d, err
}

func (s *DocumentService) upload(ctx context.Context, secret string, scope DocumentScope, request string, in DocumentUpload, source *DocumentImportSource) (Document, DocumentVersion, error) {
	var d Document
	var registered DocumentVersion
	// 1. 校验入口权限和有界文件，生成不会覆盖历史对象的独立键。
	if err := s.CheckUpload(ctx, secret, scope); err != nil {
		return d, registered, err
	}
	// 对象键以 PostgreSQL 返回的 UUID 格式为准，避免不同大小写导致读取不到原件。
	scope.Space, scope.KB = strings.ToLower(scope.Space), strings.ToLower(scope.KB)
	if !ingest.SupportedFilename(in.Filename) {
		return d, registered, ErrFileFormat
	}
	if len(in.Data) == 0 {
		return d, registered, ErrValidation
	}
	if int64(len(in.Data)) > s.FileLimit() {
		return d, registered, ErrFileSize
	}
	if (in.BatchID != "" && !kbUUID(in.BatchID)) || (in.UploadKey != "" && !kbUUID(in.UploadKey)) {
		return d, registered, ErrValidation
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = in.Filename
	}
	if !kbText(title, 255) {
		return d, registered, ErrValidation
	}
	meta := KnowledgeBase{Tags: []string{}}
	if err := applyKBMutation(&meta, KBMutation{Tags: &in.Tags}); err != nil {
		return d, registered, err
	}
	if !s.MetadataFilteringEnabled && (len(in.Metadata) > 0 || hasUserBuiltinMetadata(in.Builtin)) {
		return d, registered, ErrSearchUnavailable
	}
	if source != nil && ((source.Type != "url" && source.Type != "text") ||
		(source.Type == "url" && source.URL == "") || (source.Type == "text" && source.URL != "") ||
		(source.Key != "" && (!kbUUID(source.Key) || len(source.Fingerprint) != 64))) {
		return d, registered, ErrValidation
	}
	at, id := now(), uuid.NewString()
	sum := sha256.Sum256(in.Data)
	v := DocumentVersion{ID: uuid.NewString(), DocumentID: id, Scope: scope, Number: 1, Filename: in.Filename, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(in.Data)), Status: "queued", Attempt: 1, CreatedAt: at}
	if err := s.Objects.Put(ctx, v.ObjectKey(), in.Data); err != nil {
		return d, registered, err
	}
	// 2. 远程写入不占数据库事务，提交前再次验证权限；DB 约束原子防同库并发重复。
	d = Document{ID: id, Scope: scope, Title: title, SourceType: "upload", Tags: meta.Tags, BuiltinMetadata: cloneMetadataMap(in.Builtin), Metadata: cloneMetadataMap(in.Metadata), MetadataVersion: 1, MetadataSync: "synced", CreatedAt: at, UpdatedAt: at, Latest: v}
	if source != nil {
		d.SourceType = source.Type
		d.SourceURL = source.URL
	}
	newObject := true
	var duplicate DuplicateDocumentError
	err := s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		d.Creator, d.Latest.Creator = actor, actor
		// 2.1 对导入期间已成功登记的同键请求，复用原结果并回收本次暂存对象。
		if source != nil && source.Key != "" {
			prior, version, err := lookupDocumentImport(ctx, tx, scope, actor.ID, *source)
			if !errors.Is(err, ErrNotFound) {
				newObject = false
				d, registered = prior, version
				return err
			}
		}
		// 2.2 读取一次当前 Schema；批次默认值和单文件覆盖值合并后统一校验。
		schema, err := tx.MetadataSchema(ctx, scope.Space, scope.KB)
		if err != nil {
			return err
		}
		var item BatchItem
		if in.BatchID != "" {
			// 2.2 同事务校验批次归属、文件幂等、容量及关闭状态。
			b, err := tx.Batch(ctx, scope, in.BatchID)
			if err != nil {
				return err
			}
			if b.Type != "upload" || b.Creator.ID != actor.ID {
				return ErrForbidden
			}
			if in.Title == "" && b.Meta.Title != "" {
				d.Title = b.Meta.Title
			}
			if in.Tags == nil && b.Meta.Tags != nil {
				d.Tags = b.Meta.Tags
			}
			if len(b.Meta.Builtin) > 0 || len(b.Meta.Metadata) > 0 {
				d.BuiltinMetadata = mergeMetadataDefaults(b.Meta.Builtin, in.Builtin)
				d.Metadata = mergeMetadataDefaults(b.Meta.Metadata, in.Metadata)
			}
			item = BatchItem{ID: uuid.NewString(), Scope: scope, BatchID: b.ID, Filename: v.Filename, DocumentID: id, VersionID: v.ID, UploadKey: in.UploadKey,
				Fingerprint: batchFingerprint([]any{v.SHA256, v.Filename, d.Title, d.Tags, d.BuiltinMetadata, d.Metadata})}
			if in.UploadKey != "" {
				prior, err := tx.BatchUpload(ctx, scope, b.ID, in.UploadKey)
				if err == nil {
					newObject = false
					if prior.Fingerprint != item.Fingerprint {
						return ErrOperationKey
					}
					if prior.VersionID == "" {
						duplicate.DocumentID = prior.DocumentID
						return nil
					}
					d, err = tx.Document(ctx, scope, prior.DocumentID)
					if err == nil {
						d.Latest, err = tx.DocumentVersion(ctx, scope, prior.VersionID)
					}
					return err
				}
				if !errors.Is(err, ErrNotFound) {
					return err
				}
			}
			if b.ClosedAt != nil || b.Registered >= b.Total {
				return ErrBatchState
			}
		}
		// 2.3 校验最终初始值。必填字段可由单文件元数据或批次默认值提供。
		builtin, err := normalizeBuiltinMetadata(d, &d.BuiltinMetadata)
		if err != nil {
			return err
		}
		if err := validateDocumentMetadata(schema, d.Metadata); err != nil {
			return err
		}
		d.BuiltinMetadata = builtin
		a := DocumentAttempt{ID: uuid.NewString(), VersionID: v.ID, Number: 1, Actor: actor, RequestID: request, Trigger: "upload", Status: "queued", CreatedAt: at}
		if err := tx.InsertDocument(ctx, d, a, source); err != nil {
			if in.BatchID == "" || !errors.As(err, &duplicate) {
				return err
			}
			// 2.3 重复项只登记批次明细；存储已回滚空文档和版本写入。
			newObject = false
			item.DocumentID, item.VersionID = duplicate.DocumentID, ""
			return tx.InsertBatchItem(ctx, item, at)
		}
		if in.BatchID != "" {
			item.AttemptID = a.ID
			if err := tx.InsertBatchItem(ctx, item, at); err != nil {
				return err
			}
		}
		action := "doc.upload"
		if source != nil {
			switch source.Type {
			case "url":
				action = "doc.import_url"
			case "text":
				action = "doc.import_text"
			default:
				return ErrValidation
			}
			registered = d.Latest
		}
		return tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, action, id, map[string]any{"version_id": v.ID, "attempt_id": a.ID})
	})
	// 3. 仅在确定未提交时删除暂存原件；连接中断下的未知提交结果不能误删已登记对象。
	if !newObject || errors.As(err, &duplicate) || errors.Is(err, ErrBatchState) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnauthenticated) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if cleanupErr := s.Objects.Remove(cleanup, v.ObjectKey()); cleanupErr != nil {
			return Document{}, DocumentVersion{}, cleanupErr
		}
	}
	if err == nil && duplicate.DocumentID != "" {
		return Document{}, DocumentVersion{}, duplicate
	}
	return d, registered, err
}

func hasUserBuiltinMetadata(values map[string]any) bool {
	return values["doc_type"] != nil || values["effective_date"] != nil
}

func mergeMetadataDefaults(defaults, overrides map[string]any) map[string]any {
	merged := cloneMetadataMap(defaults)
	for key, value := range overrides {
		merged[key] = value
	}
	return merged
}

// List 返回当前库的文档分页数据；未获内容授权时不查询文档。
func (s *DocumentService) List(ctx context.Context, secret string, scope DocumentScope, f DocumentFilter) (out []Document, err error) {
	if f.Limit < 1 || f.Limit > 100 || !kbText(f.Query, 200) || (f.Cursor != "" && !kbUUID(f.Cursor)) {
		return nil, ErrValidation
	}
	switch f.Sort {
	case "", "updated_at", "updated_at:asc", "updated_at:desc", "title", "title:asc", "title:desc", "size_bytes", "size_bytes:asc", "size_bytes:desc":
	default:
		return nil, ErrValidation
	}
	for _, values := range [][]string{f.Processing, f.Publish, f.Graph, f.Source, f.Format, f.Tags} {
		if len(values) > 30 {
			return nil, ErrValidation
		}
		for _, value := range values {
			if !kbText(value, 64) {
				return nil, ErrValidation
			}
		}
	}
	err = s.Auth.kbRead(ctx, secret, scope.Space, func(r KBReader, actor User, member Membership) error {
		kb, err := scopedKB(ctx, r, scope.Space, scope.KB, actor.ID, member.Role, false)
		if err != nil {
			return err
		}
		filters, err := normalizeSearchFilters(ctx, r, []KnowledgeBase{kb}, SearchFilters{Metadata: f.Metadata})
		if err != nil {
			return err
		}
		f.Metadata = filters.Metadata
		out, err = r.Documents(ctx, scope, f)
		return err
	})
	return
}

// Get 返回当前库的指定文档与最新版本。
func (s *DocumentService) Get(ctx context.Context, secret string, scope DocumentScope, id string) (out Document, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error { out, err = r.Document(ctx, scope, id); return err })
	return
}

// Delete 允许对目标库有内容访问权的 Owner/Admin 逻辑删除文档，并安排异步搜索清理。
// 入参为会话凭证、space/kb/document UUID 及请求关联 UUID；出参为删除前的脱敏摘要供 202 响应。
func (s *DocumentService) Delete(ctx context.Context, secret string, scope DocumentScope, id, requestID string) (out Document, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	err = s.write(ctx, secret, scope, true, func(tx Tx, actor User) error {
		// 1. 在治理事务内复核管理角色和目标库内容权限，未知或跨库 UUID 返回 not_found。
		document, err := tx.Document(ctx, scope, id)
		if err != nil {
			return err
		}
		at := now()
		// 2. 先复用撤下屏障取消在途尝试、释放哈希并登记可重试的 BM25/向量清理任务。
		if err := tx.WithdrawDocument(ctx, scope, id, DocumentWithdrawal{At: at, By: actor, Reason: "文档已删除"}); err != nil {
			return err
		}
		// 3. 写入逻辑删除时间并释放原导入幂等键；物理原件和历史审计留待保留策略处理。
		if err := tx.MarkDocumentDeleted(ctx, scope, id, at); err != nil {
			return err
		}
		if err := tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, requestID, "doc.delete", id,
			map[string]any{"latest_version_id": document.Latest.ID, "current_version_id": versionID(document.Current)}); err != nil {
			return err
		}
		// 4. 202 返回的旧摘要明确退出检索；后续列表与详情读取会因 deleted_at 隐藏该记录。
		document.SearchTarget = ""
		document.Withdrawal = &DocumentWithdrawal{At: at, By: actor, Reason: "文档已删除"}
		if document.Current != nil {
			current := *document.Current
			current.Withdrawn = true
			document.Current = &current
		}
		document.Latest.Withdrawn = true
		document.UpdatedAt = at
		out = document
		return nil
	})
	return out, err
}

func versionID(version *DocumentVersion) string {
	if version == nil {
		return ""
	}
	return version.ID
}

// Versions 返回当前库指定文档的版本历史。
func (s *DocumentService) Versions(ctx context.Context, secret string, scope DocumentScope, id string) (out []DocumentVersion, err error) {
	if !kbUUID(id) {
		return nil, ErrNotFound
	}
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error { out, err = r.DocumentVersions(ctx, scope, id); return err })
	return
}

// Version 返回当前库版本；wantAttempts 为真时同时返回处理尝试。
func (s *DocumentService) Version(ctx context.Context, secret string, scope DocumentScope, id string, wantAttempts bool) (v DocumentVersion, a []DocumentAttempt, err error) {
	if !kbUUID(id) {
		return v, nil, ErrNotFound
	}
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error {
		v, err = r.DocumentVersion(ctx, scope, id)
		if err == nil && wantAttempts {
			a, err = r.DocumentAttempts(ctx, id)
		}
		return err
	})
	return
}

// Derived 返回已完成版本的 IR 或切片分页；不接触原件对象。
func (s *DocumentService) Derived(ctx context.Context, secret string, scope DocumentScope, id string, chunks bool, after, limit int, q string) (v DocumentVersion, b []DerivedBlock, err error) {
	if !kbUUID(id) {
		return v, nil, ErrNotFound
	}
	if after < 0 || limit < 1 || limit > 200 || !kbText(q, 200) {
		return v, nil, ErrValidation
	}
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error {
		v, err = r.DocumentVersion(ctx, scope, id)
		if err != nil {
			return err
		}
		if v.Status != "completed" {
			return ErrDocumentState
		}
		b, err = r.DerivedBlocks(ctx, id, chunks, after, limit+1, q)
		return err
	})
	return
}

// Original 按当前会话及下载授权打开原件流；返回版本信息，调用方负责关闭文件。
func (s *DocumentService) Original(ctx context.Context, secret string, scope DocumentScope, id string) (DocumentVersion, io.ReadCloser, error) {
	var v DocumentVersion
	if !kbUUID(id) {
		return v, nil, ErrNotFound
	}
	load := func(r KBReader) (err error) { v, err = r.DocumentVersion(ctx, scope, id); return err }
	// 1. 授权且定位版本后才打开对象；远程打开结束后二次确认未被撤权。
	if err := s.read(ctx, secret, scope, "download", load); err != nil {
		return v, nil, err
	}
	file, size, err := s.Objects.Open(ctx, v.ObjectKey())
	if err != nil {
		return v, nil, err
	}
	if size != v.Size {
		_ = file.Close()
		return v, nil, errors.New("原件长度与登记不符")
	}
	if err := s.read(ctx, secret, scope, "download", load); err != nil {
		_ = file.Close()
		return v, nil, err
	}
	return v, file, nil
}

// Retry 在当前库内为失败或取消的版本创建新的持久化尝试，返回重新排队的版本。
func (s *DocumentService) Retry(ctx context.Context, secret string, scope DocumentScope, id, request string) (v DocumentVersion, err error) {
	if !kbUUID(id) {
		return v, ErrNotFound
	}
	err = s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		v, _, err = registerRetry(ctx, tx, scope, id, request, actor, false)
		return err
	})
	return
}

// registerRetry 登记一次新尝试；批次只重试失败版本，单项还允许重试已取消版本。
func registerRetry(ctx context.Context, tx Tx, scope DocumentScope, id, request string, actor User, failedOnly bool) (DocumentVersion, DocumentAttempt, error) {
	// 1. 新尝试与版本状态和审计一起提交，旧租约不能覆盖新尝试。
	v, err := tx.DocumentVersion(ctx, scope, id)
	if err != nil {
		return v, DocumentAttempt{}, err
	}
	if v.SupersededSeq != 0 || (v.Status != "failed" && (failedOnly || v.Status != "cancelled")) {
		return v, DocumentAttempt{}, ErrDocumentState
	}
	d, err := tx.Document(ctx, scope, v.DocumentID)
	if err != nil {
		return v, DocumentAttempt{}, err
	}
	if d.Withdrawal != nil || d.Latest.ID != v.ID {
		return v, DocumentAttempt{}, ErrDocumentState
	}
	a := DocumentAttempt{ID: uuid.NewString(), VersionID: v.ID, Number: v.Attempt + 1, Actor: actor, RequestID: request, Trigger: "retry", Status: "queued", CreatedAt: now()}
	if err := tx.QueueRetry(ctx, v, a); err != nil {
		return v, a, err
	}
	v.Status, v.Attempt, v.ErrorCode = "queued", a.Number, ""
	return v, a, tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "doc.retry", v.ID, map[string]any{"attempt_id": a.ID})
}

func (s *DocumentService) read(ctx context.Context, secret string, scope DocumentScope, op string, fn func(KBReader) error) error {
	return s.readWithActor(ctx, secret, scope, op, func(r KBReader, _ User) error { return fn(r) })
}

func (s *DocumentService) readWithActor(ctx context.Context, secret string, scope DocumentScope, op string, fn func(KBReader, User) error) error {
	return s.Auth.kbRead(ctx, secret, scope.Space, func(r KBReader, actor User, m Membership) error {
		kb, err := scopedKB(ctx, r, scope.Space, scope.KB, actor.ID, m.Role, false)
		if err != nil {
			return err
		}
		if (op == "download" && !kb.Access.Download) || (op == "write" && (m.Role == Viewer || kb.Status != Active)) {
			return ErrForbidden
		}
		return fn(r, actor)
	})
}

func (s *DocumentService) write(ctx context.Context, secret string, scope DocumentScope, manager bool, fn func(Tx, User) error) error {
	digest, ok := digestSecret(secret)
	if !ok {
		return ErrUnauthenticated
	}
	return s.Auth.store.InWrite(ctx, func(tx Tx) error {
		i, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		m, err := membershipFor(i, scope.Space)
		if err != nil {
			return err
		}
		kb, err := scopedKB(ctx, tx, scope.Space, scope.KB, i.User.ID, m.Role, false)
		if err != nil {
			return err
		}
		if m.Role == Viewer || kb.Status != Active || (manager && !kbManager(m.Role)) {
			return ErrForbidden
		}
		return fn(tx, i.User)
	})
}
