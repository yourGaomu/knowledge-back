package ingest

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"myai-knowledge/internal/httpserver"
)

type API struct {
	Repo            Postgres     // 固定开发库的入库仓库。
	Objects         ObjectStore  // 保存原件的对象存储。
	Token           string       // /v1 独立开发凭证。
	SpaceID         string       // 固定开发空间标识。
	KnowledgeBaseID string       // 固定开发知识库标识。
	Logger          *slog.Logger // 由日志工厂注入的日志器。
}

// Register 将健康检查和入库开发接口挂载到 router。/v1 只使用开发 Bearer 凭证。
func (h API) Register(router *gin.Engine) {
	httpserver.Read(router, "/healthz", func(c *gin.Context) {
		writeJSON(c.Writer, http.StatusOK, map[string]string{"status": "ok"})
	})
	uploadSlots := make(chan struct{}, 4)
	api := router.Group("/v1", func(c *gin.Context) {
		w, r := c.Writer, c.Request
		// 1. 拒绝缺失或无效的开发凭证，不接受治理 Cookie。
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || h.Token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(h.Token)) != 1 {
			c.Abort()
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "需要知识库访问凭证")
			return
		}
		// 2. 保留 POST 并发上限和开发请求超时。
		if r.Method == http.MethodPost {
			select {
			case uploadSlots <- struct{}{}:
				defer func() { <-uploadSlots }()
			default:
				c.Abort()
				writeError(w, http.StatusTooManyRequests, "上传任务较多，请稍后重试")
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		c.Request = r.WithContext(ctx)
		c.Next()
	})
	api.POST("/documents", h.upload)
	api.POST("/documents/:document/versions", h.upload)
	httpserver.Read(api, "/versions", h.versions)
	httpserver.Read(api, "/versions/:version", h.preview)
	api.POST("/versions/:version/retry", h.retry)
}

// upload 接收 multipart 文件及可选文档标识，保存原件并返回 202 及新版本。
func (h API) upload(c *gin.Context) {
	w, r := c.Writer, c.Request
	// 1. 校验指定文档是否属于固定开发空间和知识库。
	documentID := c.Param("document")
	newDocument := documentID == ""
	if newDocument {
		documentID = uuid.NewString()
	} else if !validID(documentID) {
		writeError(w, http.StatusNotFound, "文档不存在")
		return
	} else if err := h.Repo.CheckDocument(r.Context(), h.SpaceID, h.KnowledgeBaseID, documentID); err != nil {
		h.apiError(c, err)
		return
	}

	// 2. 限制上传大小，只接受一个支持格式的文件。
	r.Body = http.MaxBytesReader(w, r.Body, LegacyMaxFileBytes+(64<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "请使用 multipart/form-data 上传文件")
		return
	}
	part, err := reader.NextPart()
	if err != nil || part.FormName() != "file" {
		writeError(w, http.StatusBadRequest, "需要一个名为 file 的上传字段")
		return
	}
	filename := part.FileName()
	if !SupportedFilename(filename) {
		writeError(w, http.StatusUnsupportedMediaType, "支持 TXT、Markdown、DOCX、XLSX 和文本版 PDF")
		return
	}
	data, err := io.ReadAll(io.LimitReader(part, LegacyMaxFileBytes+1))
	if len(data) > LegacyMaxFileBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "文件最大 16 MiB")
		return
	}
	if err != nil || len(data) == 0 {
		writeError(w, http.StatusBadRequest, "文件为空或不可读取")
		return
	}
	if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "每次请求上传一个文件")
		return
	}

	// 3. 保存原件后登记新版本，后台从数据库领取待处理任务。
	sum := sha256.Sum256(data)
	version := Version{ID: uuid.NewString(), DocumentID: documentID, SpaceID: h.SpaceID, Filename: filename, SHA256: hex.EncodeToString(sum[:])}
	if err := h.Objects.Put(r.Context(), version.ObjectKey(), data); err != nil {
		h.apiError(c, err)
		return
	}
	version, err = h.Repo.CreateVersion(r.Context(), h.KnowledgeBaseID, version, newDocument)
	if err != nil {
		h.apiError(c, err)
		return
	}
	w.Header().Set("Location", "/v1/versions/"+version.ID)
	writeJSON(w, http.StatusAccepted, version)
}

// versions 读取非负 offset，返回当前开发库最多 50 个文档版本。
func (h API) versions(c *gin.Context) {
	w, r := c.Writer, c.Request
	offset, err := readOffset(r, "offset")
	if err != nil {
		writeError(w, http.StatusBadRequest, "分页参数无效")
		return
	}
	versions, err := h.Repo.Versions(r.Context(), h.SpaceID, h.KnowledgeBaseID, 50, offset)
	if err != nil {
		h.apiError(c, err)
		return
	}
	writeJSON(w, http.StatusOK, versions)
}

// preview 接收版本 UUID 和切片游标 after，返回该开发库的版本与切片。
func (h API) preview(c *gin.Context) {
	w, r := c.Writer, c.Request
	id := c.Param("version")
	if !validID(id) {
		h.apiError(c, ErrNotFound)
		return
	}
	after, err := readOffset(r, "after")
	if err != nil {
		writeError(w, http.StatusBadRequest, "分页参数无效")
		return
	}
	version, chunks, err := h.Repo.Preview(r.Context(), h.SpaceID, h.KnowledgeBaseID, id, after)
	if err != nil {
		h.apiError(c, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Version Version `json:"version"` // 当前版本及处理状态。
		Chunks  []Chunk `json:"chunks"`  // 已准备的切片，尚未完成时为空列表。
	}{Version: version, Chunks: chunks})
}

// retry 接收当前开发库的版本 UUID，将失败版本重新入队并返回 202。
func (h API) retry(c *gin.Context) {
	w, r := c.Writer, c.Request
	id := c.Param("version")
	if !validID(id) {
		h.apiError(c, ErrNotFound)
		return
	}
	err := h.Repo.Retry(r.Context(), h.SpaceID, h.KnowledgeBaseID, id)
	if err != nil {
		h.apiError(c, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
}

func validID(text string) bool {
	id, err := uuid.Parse(text)
	return err == nil && id.String() == text
}

func readOffset(r *http.Request, key string) (int, error) {
	value := r.URL.Query().Get(key)
	if value == "" {
		return 0, nil
	}
	offset, err := strconv.ParseUint(value, 10, 31)
	return int(offset), err
}

// apiError 将应用错误映射为 /v1 的公开错误，未知错误仅记录脱敏信息。
func (h API) apiError(c *gin.Context, err error) {
	w := c.Writer
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "文档或版本不存在")
	case errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, "只能重试当前知识库中的失败版本")
	default:
		h.Logger.Error("文档请求处理失败", "event", "ingest.request_failed", "request_id", httpserver.RequestID(c.Request.Context()),
			"route_pattern", c.FullPath(), "cause_type", fmt.Sprintf("%T", err))
		writeError(w, http.StatusInternalServerError, "文档操作失败")
	}
}

func writeError(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}
