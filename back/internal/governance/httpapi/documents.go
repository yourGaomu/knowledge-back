package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
)

type uploadMeta struct {
	Title    string                     `json:"title"`    // 可选文档标题。
	Tags     []string                   `json:"tags"`     // 可选文档分类标签。
	Builtin  map[string]json.RawMessage `json:"builtin"`  // 当前仅接受空值，完整元数据留后续接入。
	Metadata map[string]json.RawMessage `json:"metadata"` // 当前仅接受空值。
}

type documentVersionVO struct {
	Manual      *governance.ManualChangeCounts `json:"manual_changes,omitempty"` // 当前人工修订和停用汇总。
	ID          string                         `json:"id"`                       // 版本 UUID。
	DocumentID  string                         `json:"document_id"`              // 逻辑文档 UUID。
	Number      int                            `json:"number"`                   // 文档内顺序。
	Filename    string                         `json:"filename"`                 // 原件文件名。
	Format      string                         `json:"format"`                   // 小写扩展名。
	SHA256      string                         `json:"sha256"`                   // 原件校验摘要。
	Size        int64                          `json:"size_bytes"`               // 原件大小。
	Status      string                         `json:"processing_status"`        // 解析状态。
	Publish     string                         `json:"publish_state"`            // PostgreSQL 权威发布状态。
	Graph       string                         `json:"graph_status"`             // 当前版本的图谱抽取状态。
	Attempt     int                            `json:"attempt"`                  // 当前解析尝试编号。
	Stage       string                         `json:"current_stage,omitempty"`  // 当前处理阶段。
	Error       *documentErrorVO               `json:"error"`                    // 可展示的失败说明。
	Chunks      int                            `json:"chunk_count"`              // 已提交的切片数量。
	Creator     userRef                        `json:"created_by"`               // 版本登记人。
	CreatedAt   time.Time                      `json:"created_at"`               // 版本登记时间。
	PublishedAt *time.Time                     `json:"published_at"`             // 首版正式发布时间，未发布时为空。
}

type documentErrorVO struct {
	Code    string `json:"code"`    // 稳定错误码。
	Message string `json:"message"` // 脱敏中文原因。
}

type documentVO struct {
	ID           string             `json:"id"`                      // 文档 UUID。
	KB           string             `json:"kb_id"`                   // 归属库 UUID。
	Title        string             `json:"title"`                   // 文档标题。
	Source       string             `json:"source_type"`             // 来源类型：upload、text 或 url。
	SourceURL    string             `json:"source_url,omitempty"`    // 原始导入地址，已去除查询参数和片段。
	Tags         []string           `json:"tags"`                    // 文档标签。
	Current      *documentVersionVO `json:"current_version"`         // 最近生效的版本，撤下时仍可追溯。
	Latest       documentVersionVO  `json:"latest_version"`          // 最新登记版本。
	Searchable   bool               `json:"searchable"`              // 未撤下且生效版本与当前索引匹配。
	Withdrawn    *withdrawalVO      `json:"withdrawn"`               // 撤下记录，正常文档为空。
	RestoreState string             `json:"restore_state,omitempty"` // pending 等待恢复或 blocked 恢复中止；其他状态省略。
	MetadataSync string             `json:"metadata_sync"`           // 元数据同步状态。
	Creator      userRef            `json:"created_by"`              // 文档登记人。
	CreatedAt    time.Time          `json:"created_at"`              // 文档登记时间。
	UpdatedAt    time.Time          `json:"updated_at"`              // 文档最新更新时间。
}

type withdrawalVO struct {
	At     time.Time `json:"at"`     // UTC 撤下时间。
	By     userRef   `json:"by"`     // 操作人摘要。
	Reason string    `json:"reason"` // 撤下原因，仅可访问文档的成员可见。
}

type documentDetailVO struct {
	documentVO                     // 文档摘要及最新版本。
	Builtin         map[string]any `json:"builtin"`          // 内置字段；来源和创建日期由服务端事实计算。
	Metadata        map[string]any `json:"metadata"`         // 按知识库 Schema 校验的自定义字段值。
	MetadataVersion int            `json:"metadata_version"` // 文档元数据乐观并发版本。
}

// documentPatchRequest 是文档 PATCH 的输入对象；指针字段区分未提交与显式清空。
type documentPatchRequest struct {
	Title                   *string         `json:"title"`                     // 可选标题，最多 255 个 Unicode 字符。
	Tags                    *[]string       `json:"tags"`                      // 可选标签完整列表，空数组表示清空。
	Builtin                 *map[string]any `json:"builtin"`                   // 可选内置字段完整对象；source/created_date 只读。
	Metadata                *map[string]any `json:"metadata"`                  // 可选自定义字段完整对象；空对象清除非必填属性。
	ExpectedMetadataVersion *int            `json:"expected_metadata_version"` // 必填当前元数据版本，冲突返回 409。
}

type uploadVO struct {
	Document documentVO        `json:"document"` // 本次登记的文档。
	Version  documentVersionVO `json:"version"`  // 首版及排队状态。
}

type attemptVO struct {
	ID                  string     `json:"id"`                    // 尝试 UUID。
	VersionID           string     `json:"version_id"`            // 版本 UUID。
	Number              int        `json:"number"`                // 版本内尝试编号。
	Status              string     `json:"status"`                // 处理状态。
	Trigger             string     `json:"trigger"`               // 上传、重试或恢复。
	ParserStrategy      string     `json:"parser_strategy"`       // 本次尝试实际使用的解析策略。
	ParserConfigVersion int64      `json:"parser_config_version"` // 创建尝试时的配置版本。
	Queue               string     `json:"queue"`                 // 轻解析队列。
	Actor               userRef    `json:"triggered_by"`          // 发起账号。
	Started             *time.Time `json:"started_at"`            // 首次领取时间。
	Finished            *time.Time `json:"finished_at"`           // 终态时间。
	Stages              []struct{} `json:"stages"`                // 本期仅返回尝试级状态。
	Stale               bool       `json:"stale"`                 // 是否已被新的尝试替代。
}

type locatorVO struct {
	Kind       string   `json:"kind"`                   // 源格式类别。
	Page       uint32   `json:"page,omitempty"`         // 来源 PDF 页码。
	Sheet      string   `json:"sheet,omitempty"`        // 来源工作表名称。
	RowStart   uint32   `json:"row_start,omitempty"`    // 来源表格行号。
	LineStart  uint32   `json:"line_start,omitempty"`   // 来源文本行号。
	Paragraph  uint32   `json:"paragraph,omitempty"`    // Word 正文段落序号。
	Heading    []string `json:"heading_path,omitempty"` // 来源标题。
	BlockRange *[2]int  `json:"block_range,omitempty"`  // 可定位的 IR 序号。
}

type irBlockVO struct {
	Ordinal int       `json:"ordinal"`         // 原始解析块序号，从 1 开始。
	Type    string    `json:"type"`            // 现有预览支持的 heading、code 或 paragraph。
	Text    string    `json:"text"`            // 解析文本。
	Locator locatorVO `json:"locator"`         // 原件定位。
	Level   uint32    `json:"level,omitempty"` // 标题层级。
	Path    []string  `json:"path,omitempty"`  // 标题的完整路径。
}

type irPageVO struct {
	Version   string      `json:"version_id"`         // 预览的版本 UUID。
	Format    string      `json:"format"`             // 原件扩展名。
	Precision string      `json:"location_precision"` // 可用来源定位精度。
	Blocks    []irBlockVO `json:"blocks"`             // 本页派生文本块。
	Next      *int        `json:"next_from"`          // 下一页起点，末页为空。
}

type chunkVO struct {
	ID        string            `json:"id"`                   // 切片 UUID。
	Version   string            `json:"version_id"`           // 所属版本 UUID。
	Document  string            `json:"document_id"`          // 所属文档 UUID。
	Ordinal   int               `json:"ordinal"`              // 版本内切片序号。
	Text      string            `json:"text"`                 // 切片正文。
	Chars     int               `json:"char_count"`           // 正文 Unicode 字符数。
	Heading   []string          `json:"heading_path"`         // 来源标题。
	Locator   locatorVO         `json:"locator"`              // 来源位置。
	Status    string            `json:"status"`               // 启用或停用。
	Revision  int               `json:"revision"`             // 当前修订号。
	Edited    bool              `json:"edited"`               // 是否有人工正文。
	Editable  bool              `json:"editable"`             // 版本是否处于可修改状态。
	Disabled  *chunkDisabledVO  `json:"disabled,omitempty"`   // 当前停用详情。
	IndexSync map[string]string `json:"index_sync"`           // 各检索通道同步状态。
	UpdatedAt time.Time         `json:"updated_at"`           // 最近更新或解析时间。
	UpdatedBy *userRef          `json:"updated_by,omitempty"` // 最近修改人。
}

// registerDocuments 将正式文档路由注册到治理会话及写保护下，不注册开发兼容路径。
func (h *handler) registerDocuments(api *gin.RouterGroup) {
	kb := api.Group("/spaces/:space/knowledge-bases/:kb")
	httpserver.Read(kb, "/documents", h.documentsList)
	kb.POST("/documents", h.uploadDocument)
	kb.POST("/documents/text", h.importDocumentText)
	if h.documents.Multipart != nil {
		kb.POST("/upload-sessions", h.startUploadSession)
		kb.PUT("/upload-sessions/:upload/parts/:part", h.uploadSessionPart)
		kb.POST("/upload-sessions/:upload/complete", h.completeUploadSession)
	}
	if h.documents.URLFetcher != nil {
		kb.POST("/documents/url", h.importDocumentURL)
	}
	httpserver.Read(kb, "/documents/:doc", h.documentDetail)
	if h.graphBrowseEnabled() {
		httpserver.Read(kb, "/documents/:doc/graph/evidence", h.graphEvidenceList)
	}
	kb.PATCH("/documents/:doc", h.patchDocument)
	httpserver.Read(kb, "/documents/:doc/versions", h.documentVersions)
	kb.POST("/documents/:doc/versions", h.uploadDocument)
	kb.POST("/documents/:doc/reparse", h.reparseDocument)
	kb.POST("/documents/:doc/withdraw", h.withdrawDocument)
	kb.POST("/documents/:doc/restore", h.restoreDocument)
	kb.DELETE("/documents/:doc", h.deleteDocument)
	httpserver.Read(kb, "/versions/:version", h.documentVersion)
	httpserver.Read(kb, "/versions/:version/attempts", h.documentAttempts)
	httpserver.Read(kb, "/versions/:version/ir", h.documentIR)
	if h.documents.PDFRenderer != nil {
		httpserver.Read(kb, "/versions/:version/preview/pdf", h.pdfPreview)
		httpserver.Read(kb, "/versions/:version/preview/pdf/pages/:page", h.pdfPreviewPage)
	}
	httpserver.Read(kb, "/versions/:version/chunks", h.documentChunks)
	httpserver.Read(kb, "/versions/:version/original", h.documentOriginal)
	kb.POST("/versions/:version/retry", h.retryDocument)
	if h.graphProjectionEnabled() {
		kb.POST("/versions/:version/graph/retry", h.retryDocumentGraph)
	}
	h.registerBatches(kb)
	h.registerChunks(kb)
}

func docScope(c *gin.Context) governance.DocumentScope {
	return governance.DocumentScope{Space: c.Param("space"), KB: c.Param("kb")}
}

func (h *handler) documentUploadCaps() map[string]any {
	maxBytes := min(h.documents.FileLimit(), ingest.LegacyMaxFileBytes)
	if h.documents.Multipart != nil {
		maxBytes = h.documents.FileLimit()
	}
	return map[string]any{"max_file_bytes": maxBytes, "resumable": h.documents.Multipart != nil,
		"part_bytes": governance.UploadPartBytes, "parallel_parts": governance.UploadParallel, "allowed_extensions": []string{"txt", "md", "docx", "xlsx", "pdf"}, "max_files_per_batch": governance.BatchLimit, "max_concurrent_uploads": 2}
}

// uploadDocument 接收单个 multipart file；创建允许 meta，换版允许人工修改确认字段。
// 创建返回 202 和排队文档；在 :doc 下换版返回 202 和排队版本。
func (h *handler) uploadDocument(c *gin.Context) {
	w, r := c.Writer, c.Request
	secret, scope := cookieSecret(r), docScope(c)
	docID := c.Param("doc")
	// 1. 在读取正文前先做会话及编辑权限校验，随后限制并发和内存。
	if err := h.documents.CheckUpload(r.Context(), secret, scope); err != nil {
		h.fail(w, r, err)
		return
	}
	select {
	case h.uploadSlots <- struct{}{}:
		defer func() { <-h.uploadSlots }()
	default:
		h.replyError(w, r, 429, "rate_limited", "当前上传任务较多，请稍后再试")
		return
	}
	limit := min(h.documents.FileLimit(), ingest.LegacyMaxFileBytes)
	r.Body = http.MaxBytesReader(w, r.Body, limit+(32<<10))
	m, err := r.MultipartReader()
	if err != nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	var in governance.DocumentUpload
	var meta uploadMeta
	seen := map[string]bool{}
	// 2. 只接收一个原件；首次上传可关联批次，换版不得附加批次。
	for {
		part, err := m.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			h.uploadReadError(w, r, err)
			return
		}
		name := part.FormName()
		if seen[name] || (name != "file" && !(docID == "" && (name == "meta" || name == "batch_id")) && !(docID != "" && name == "acknowledge_manual_changes")) {
			h.fail(w, r, governance.ErrValidation)
			return
		}
		seen[name] = true
		if name == "file" {
			in.Filename = part.FileName()
			if !ingest.SupportedFilename(in.Filename) {
				h.fail(w, r, governance.ErrFileFormat)
				return
			}
			in.Data, err = io.ReadAll(io.LimitReader(part, limit+1))
			if err != nil {
				h.uploadReadError(w, r, err)
				return
			}
			if int64(len(in.Data)) > limit {
				h.fail(w, r, governance.ErrFileSize)
				return
			}
		} else if name == "batch_id" {
			data, err := io.ReadAll(io.LimitReader(part, 37))
			if err != nil || len(data) != 36 || part.FileName() != "" {
				h.fail(w, r, governance.ErrValidation)
				return
			}
			in.BatchID, in.UploadKey = string(data), r.Header.Get("Idempotency-Key")
		} else if name == "acknowledge_manual_changes" {
			data, err := io.ReadAll(io.LimitReader(part, 6))
			if err != nil || (string(data) != "true" && string(data) != "false") {
				h.fail(w, r, governance.ErrValidation)
				return
			}
			in.Acknowledge = string(data) == "true"
		} else {
			data, err := io.ReadAll(io.LimitReader(part, (8<<10)+1))
			if err != nil {
				h.uploadReadError(w, r, err)
				return
			}
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.DisallowUnknownFields()
			if len(data) > 8<<10 || decoder.Decode(&meta) != nil || decoder.Decode(new(any)) != io.EOF {
				h.fail(w, r, governance.ErrValidation)
				return
			}
		}
	}
	if !seen["file"] {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	if docID != "" {
		v, err := h.documents.UploadVersion(r.Context(), secret, scope, docID, requestID(r), in)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		w.Header().Set("Location", fmt.Sprintf("/api/v1/spaces/%s/knowledge-bases/%s/versions/%s", scope.Space, scope.KB, v.ID))
		writeJSON(w, 202, versionDTO(v))
		return
	}
	in.Title, in.Tags = meta.Title, meta.Tags
	if docID == "" {
		in.Builtin, err = decodeMetadataValues(meta.Builtin)
		if err != nil {
			h.fail(w, r, governance.ErrValidation)
			return
		}
		in.Metadata, err = decodeMetadataValues(meta.Metadata)
		if err != nil {
			h.fail(w, r, governance.ErrValidation)
			return
		}
	}
	d, err := h.documents.Upload(r.Context(), secret, scope, requestID(r), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/v1/spaces/%s/knowledge-bases/%s/documents/%s", scope.Space, scope.KB, d.ID))
	writeJSON(w, 202, uploadVO{Document: h.docDTO(d), Version: versionDTO(d.Latest)})
}

func decodeMetadataValues(raw map[string]json.RawMessage) (map[string]any, error) {
	values := make(map[string]any, len(raw))
	for key, encoded := range raw {
		var value any
		if err := json.Unmarshal(encoded, &value); err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, nil
}

// reparseDocument 接收同库文档 UUID、可选幂等键及确认字段，返回新排队版本。
func (h *handler) reparseDocument(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in struct {
		Acknowledge bool `json:"acknowledge_manual_changes"` // 确认旧版人工修改不继承。
	}
	if !h.decode(w, r, &in) {
		return
	}
	scope := docScope(c)
	v, err := h.documents.Reparse(r.Context(), cookieSecret(r), scope, c.Param("doc"), r.Header.Get("Idempotency-Key"), requestID(r), in.Acknowledge)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/v1/spaces/%s/knowledge-bases/%s/versions/%s", scope.Space, scope.KB, v.ID))
	writeJSON(w, 202, versionDTO(v))
}

// withdrawDocument 接收同空间同库文档 UUID 和撤下原因，返回权威详情或安全错误。
func (h *handler) withdrawDocument(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in struct {
		Reason string `json:"reason"` /* 1–500 字紧急撤下原因。 */
	}
	if !h.decode(w, r, &in) {
		return
	}
	d, err := h.documents.Withdraw(r.Context(), cookieSecret(r), docScope(c), c.Param("doc"), requestID(r), in.Reason)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, h.documentDetailDTO(d))
}

// restoreDocument 接收同库文档 UUID，无请求体；返回 202 和仍处于撤下状态的文档详情。
func (h *handler) restoreDocument(c *gin.Context) {
	w, r := c.Writer, c.Request
	d, err := h.documents.Restore(r.Context(), cookieSecret(r), docScope(c), c.Param("doc"), requestID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 202, h.documentDetailDTO(d))
}

func (h *handler) uploadReadError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		h.fail(w, r, governance.ErrFileSize)
		return
	}
	h.fail(w, r, governance.ErrValidation)
}

// documentsList 接收当前空间、库和筛选条件，返回游标分页。
func (h *handler) documentsList(c *gin.Context) {
	w, r := c.Writer, c.Request
	q := r.URL.Query()
	limit, err := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if err != nil || q.Get("updated_from") != "" || q.Get("updated_to") != "" {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	var metadataFilters []searchMetadataFilterRequest
	if raw := q.Get("metadata"); raw != "" {
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&metadataFilters) != nil || decoder.Decode(new(any)) != io.EOF {
			h.fail(w, r, governance.ErrValidation)
			return
		}
	}
	metadata, err := searchMetadataFiltersDTO(metadataFilters)
	if err != nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	f := governance.DocumentFilter{Query: strings.TrimSpace(q.Get("q")), Sort: q.Get("sort"), Cursor: q.Get("cursor"), Limit: limit,
		Processing: q["processing_status"], Publish: q["publish_state"], Graph: q["graph_status"], Source: q["source_type"], Format: q["format"], Tags: q["tags"], Metadata: metadata, Withdrawn: q.Get("withdrawn") == "true"}
	items, err := h.documents.List(r.Context(), cookieSecret(r), docScope(c), f)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := kbPage[documentVO]{Items: make([]documentVO, 0, len(items))}
	if len(items) > limit {
		p.Next = &items[limit-1].ID
		items = items[:limit]
	}
	for _, d := range items {
		p.Items = append(p.Items, h.docDTO(d))
	}
	writeJSON(w, 200, p)
}

// documentDetail 返回当前库指定文档及最新版本。
func (h *handler) documentDetail(c *gin.Context) {
	w, r := c.Writer, c.Request
	d, err := h.documents.Get(r.Context(), cookieSecret(r), docScope(c), c.Param("doc"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, h.documentDetailDTO(d))
}

// deleteDocument 接收当前知识库内的文档 UUID，执行逻辑删除并返回 202 的删除前摘要。
// 入参：路径中的 space、kb、doc UUID；无需请求体。出参：DocumentSummary；失败映射为 not_found、forbidden 或 version_state_conflict。
func (h *handler) deleteDocument(c *gin.Context) {
	w, r := c.Writer, c.Request
	document, err := h.documents.Delete(r.Context(), cookieSecret(r), docScope(c), c.Param("doc"), requestID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, h.docDTO(document))
}

// patchDocument 接收目标文档及 expected_metadata_version，校验当前写权限并返回权威更新结果。
func (h *handler) patchDocument(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in documentPatchRequest
	if !h.decode(w, r, &in) {
		return
	}
	if in.ExpectedMetadataVersion == nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	updated, err := h.documents.UpdateMetadata(r.Context(), cookieSecret(r), docScope(c), c.Param("doc"), requestID(r),
		governance.DocumentMetadataMutation{Title: in.Title, Tags: in.Tags, Builtin: in.Builtin, Metadata: in.Metadata, ExpectedVersion: *in.ExpectedMetadataVersion})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h.documentDetailDTO(updated))
}

// documentVersions 返回当前库内指定文档的版本列表。
func (h *handler) documentVersions(c *gin.Context) {
	w, r := c.Writer, c.Request
	items, err := h.documents.Versions(r.Context(), cookieSecret(r), docScope(c), c.Param("doc"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]documentVersionVO, 0, len(items))
	for _, v := range items {
		out = append(out, versionDTO(v))
	}
	writeJSON(w, 200, out)
}

// documentVersion 按空间、库和版本返回状态及来源摘要。
func (h *handler) documentVersion(c *gin.Context) {
	w, r := c.Writer, c.Request
	v, _, err := h.documents.Version(r.Context(), cookieSecret(r), docScope(c), c.Param("version"), false)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, versionDTO(v))
}

// documentAttempts 返回当前版本全部尝试的基本状态及时间。
func (h *handler) documentAttempts(c *gin.Context) {
	w, r := c.Writer, c.Request
	v, items, err := h.documents.Version(r.Context(), cookieSecret(r), docScope(c), c.Param("version"), true)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]attemptVO, 0, len(items))
	for _, a := range items {
		out = append(out, attemptVO{ID: a.ID, VersionID: v.ID, Number: a.Number, Status: a.Status, Trigger: a.Trigger, ParserStrategy: a.ParserStrategyID, ParserConfigVersion: a.ParserConfigVersion, Queue: "light", Actor: userDTORef(a.Actor), Started: a.StartedAt, Finished: a.FinishedAt, Stages: []struct{}{}, Stale: a.Number != v.Attempt})
	}
	writeJSON(w, 200, out)
}

// documentIR 返回 IR 文本页与定位；from 为已展示的末尾序号。
func (h *handler) documentIR(c *gin.Context) {
	w, r := c.Writer, c.Request
	from, e1 := strconv.Atoi(c.DefaultQuery("from", "0"))
	limit, e2 := strconv.Atoi(c.DefaultQuery("limit", "200"))
	if e1 != nil || e2 != nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	v, b, err := h.documents.Derived(r.Context(), cookieSecret(r), docScope(c), c.Param("version"), false, from, limit, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	f := v.Format()
	precision := map[string]string{"pdf": "page", "xlsx": "sheet_row", "docx": "heading", "txt": "line", "md": "line"}[f]
	out := irPageVO{Version: v.ID, Format: f, Precision: precision, Blocks: make([]irBlockVO, 0, len(b))}
	if len(b) > limit {
		out.Next = &b[limit-1].Ordinal
		b = b[:limit]
	}
	for _, x := range b {
		// 1. 用已有 IR 类型渲染标题和代码；表行仍以可定位文本展示。
		loc := sourceDTO(f, x.Source)
		loc.BlockRange = &[2]int{x.Ordinal, x.Ordinal}
		block := irBlockVO{Ordinal: x.Ordinal, Type: "paragraph", Text: x.Text, Locator: loc}
		switch x.Structure.Kind {
		case "heading":
			block.Type, block.Level, block.Path = "heading", x.Structure.HeadingLevel, headingDTO(x.Source)
		case "code":
			block.Type = "code"
		}
		out.Blocks = append(out.Blocks, block)
	}
	writeJSON(w, 200, out)
}

// documentChunks 返回已解析切片分页、修订状态及原文定位。
func (h *handler) documentChunks(c *gin.Context) {
	w, r := c.Writer, c.Request
	after, e1 := strconv.Atoi(c.DefaultQuery("cursor", "0"))
	limit, e2 := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if e1 != nil || e2 != nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	edited, err := strconv.ParseBool(c.DefaultQuery("edited", "false"))
	if err != nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	b, err := h.documents.ListChunks(r.Context(), cookieSecret(r), docScope(c), c.Param("version"), governance.ChunkFilter{After: after, Limit: limit, Query: c.Query("q"), Status: c.Query("status"), Edited: edited})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := kbPage[chunkVO]{Items: make([]chunkVO, 0, len(b))}
	if len(b) > limit {
		cursor := strconv.Itoa(b[limit-1].Ordinal)
		p.Next = &cursor
		b = b[:limit]
	}
	for _, x := range b {
		p.Items = append(p.Items, chunkDTO(x))
	}
	writeJSON(w, 200, p)
}

// documentOriginal 按当前会话与下载权流式返回原件，永远使用附件响应。
func (h *handler) documentOriginal(c *gin.Context) {
	w, r := c.Writer, c.Request
	v, file, err := h.documents.Original(r.Context(), cookieSecret(r), docScope(c), c.Param("version"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": v.Filename}))
	w.Header().Set("Content-Length", strconv.FormatInt(v.Size, 10))
	w.WriteHeader(200)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.CopyN(w, file, v.Size); err != nil {
		h.logger.Warn("原件下载流提前结束", "event", "documents.download_interrupted", "request_id", requestID(r), "version_id", v.ID, "cause_type", fmt.Sprintf("%T", err))
	}
}

// retryDocument 提交新的解析尝试，返回 202 及排队状态。
func (h *handler) retryDocument(c *gin.Context) {
	w, r := c.Writer, c.Request
	v, err := h.documents.Retry(r.Context(), cookieSecret(r), docScope(c), c.Param("version"), requestID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 202, versionDTO(v))
}

// retryDocumentGraph 接收空间、库和生效版本 UUID，无请求体；返回 202 及更新后的版本状态。
// 仅目标库的有权编辑成员可重试失败且未在执行的任务。
func (h *handler) retryDocumentGraph(c *gin.Context) {
	w, r := c.Writer, c.Request
	v, err := h.documents.RetryGraph(r.Context(), cookieSecret(r), docScope(c), c.Param("version"), requestID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, versionDTO(v))
}

func (h *handler) docDTO(d governance.Document) documentVO {
	sourceType := d.SourceType
	if sourceType == "" {
		sourceType = "upload"
	}
	metadataSync := d.MetadataSync
	if metadataSync == "" {
		metadataSync = "synced"
	}
	out := documentVO{ID: d.ID, KB: d.Scope.KB, Title: d.Title, Source: sourceType, SourceURL: d.SourceURL, Tags: d.Tags, Latest: versionDTO(d.Latest), MetadataSync: metadataSync, Creator: userDTORef(d.Creator), CreatedAt: d.CreatedAt.UTC(), UpdatedAt: d.UpdatedAt.UTC()}
	// 1. 生效版本与最新版本独立；撤下后保留版本历史但不提供在线检索。
	if d.Current != nil {
		current := versionDTO(*d.Current)
		out.Current = &current
		out.Searchable = h.search != nil && d.SearchTarget != "" && d.SearchTarget == h.search.Index.Destination()
	}
	if d.Withdrawal != nil {
		out.Withdrawn = &withdrawalVO{At: d.Withdrawal.At.UTC(), By: userDTORef(d.Withdrawal.By), Reason: d.Withdrawal.Reason}
		out.RestoreState = d.RestoreState
	}
	return out
}

// documentDetailDTO 将权威元数据值与公开文档摘要转换为详情响应。
func (h *handler) documentDetailDTO(d governance.Document) documentDetailVO {
	version := d.MetadataVersion
	if version < 1 {
		version = 1
	}
	builtin := d.BuiltinMetadata
	if builtin == nil {
		builtin = map[string]any{}
	}
	metadata := d.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	return documentDetailVO{documentVO: h.docDTO(d), Builtin: builtin, Metadata: metadata, MetadataVersion: version}
}

func versionDTO(v governance.DocumentVersion) documentVersionVO {
	out := documentVersionVO{ID: v.ID, DocumentID: v.DocumentID, Number: v.Number, Filename: v.Filename, Format: v.Format(), SHA256: v.SHA256, Size: v.Size, Status: v.Status, Publish: "pending", Graph: "disabled", Attempt: v.Attempt, Chunks: v.ChunkCount, Creator: userDTORef(v.Creator), CreatedAt: v.CreatedAt.UTC()}
	if v.GraphStatus != "" {
		out.Graph = v.GraphStatus
	}
	if v.PublishedSeq > 0 {
		out.Publish = "published"
		if v.Withdrawn {
			out.Publish = "withdrawn"
		}
		if v.PublishedAt != nil {
			at := v.PublishedAt.UTC()
			out.PublishedAt = &at
		}
	} else if v.Publishing {
		out.Publish = "publishing"
	}
	if v.SupersededSeq > 0 {
		out.Publish = "superseded"
	}
	if v.Status == "processing" {
		out.Stage = "parse"
	}
	out.Error = documentErrorDTO(v.ErrorCode)
	if v.Manual.Edited+v.Manual.Disabled > 0 {
		out.Manual = &v.Manual
	}
	return out
}

func documentErrorDTO(code string) *documentErrorVO {
	if code == "" {
		return nil
	}
	msg := map[string]string{"authorization_changed": "发起人已失去权限，文档未继续处理", "original_unavailable": "无法读取原件", "original_integrity": "原件完整性检查失败", "invalid_document": "原件格式或内容无法解析", "parser_unavailable": "解析服务暂不可用", "no_text": "未提取到文本", "parse_limit": "解析结果超出处理上限", "chunk_limit": "表格行或表头过长，无法完整生成切片", "document_withdrawn": "文档已撤下，处理已停止"}[code]
	if msg == "" {
		msg = "文档处理失败"
	}
	return &documentErrorVO{Code: code, Message: msg}
}

func userDTORef(u governance.User) userRef { return userRef{ID: u.ID, DisplayName: u.DisplayName} }
func headingDTO(s ingest.Source) []string {
	if len(s.HeadingPath) > 0 {
		return s.HeadingPath
	}
	if s.Heading != "" {
		return []string{s.Heading}
	}
	return []string{}
}
func sourceDTO(f string, s ingest.Source) locatorVO {
	kind := map[string]string{"pdf": "pdf", "xlsx": "sheet", "docx": "docx", "md": "text", "txt": "text"}[f]
	if kind == "" {
		kind = "unknown"
	}
	return locatorVO{Kind: kind, Page: s.Page, Sheet: s.Sheet, RowStart: s.Row, LineStart: s.Line, Paragraph: s.Paragraph, Heading: headingDTO(s)}
}
