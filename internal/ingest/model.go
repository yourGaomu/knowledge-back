package ingest

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	LegacyMaxFileBytes = 16 << 20  // 旧单请求入口和开发接口的上传上限。
	DefaultFileBytes   = 64 << 20  // 正式部署的默认原件上限。
	MaxFileBytes       = 128 << 20 // 解析传输和原件的绝对字节上限。
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("version state changed")
)

type Version struct {
	ID         string    `json:"id"`              // 版本 UUID。
	DocumentID string    `json:"document_id"`     // 所属文档 UUID。
	SpaceID    string    `json:"space_id"`        // 所属开发空间标识。
	Number     int       `json:"version"`         // 文档内从 1 开始的版本序号。
	Filename   string    `json:"filename"`        // 上传的原件文件名，不含路径。
	SHA256     string    `json:"sha256"`          // 原件内容的十六进制 SHA-256 摘要。
	Status     string    `json:"status"`          // queued、processing、prepared 或 failed。
	Attempt    int       `json:"attempt"`         // 当前处理尝试序号，从 1 开始。
	Error      string    `json:"error,omitempty"` // 可展示的失败原因，没有失败原因时省略。
	CreatedAt  time.Time `json:"created_at"`      // 数据库登记版本的时间。
}

type Source struct {
	Page        uint32   `json:"page,omitempty"`         // 原件页码，无页码时省略。
	Heading     string   `json:"heading,omitempty"`      // 当前章节标题。
	HeadingPath []string `json:"heading_path,omitempty"` // 从上级到当前章节的标题路径。
	Line        uint32   `json:"line,omitempty"`         // 文本原件行号。
	Sheet       string   `json:"sheet,omitempty"`        // Excel 工作表名称。
	Row         uint32   `json:"row,omitempty"`          // 原件表行号。
	Paragraph   uint32   `json:"paragraph,omitempty"`    // Word 正文段落序号。
}

// BlockStructure 保存解析器确认的结构，不含合成检索文本。
type BlockStructure struct {
	Kind         string `json:"kind,omitempty"`          // heading、paragraph、table_row 或 code。
	HeadingLevel uint32 `json:"heading_level,omitempty"` // 标题层级，非标题为 0。
	TableID      uint32 `json:"table_id,omitempty"`      // 文档内表实例号，非表格为 0。
	TableHeader  bool   `json:"table_header,omitempty"`  // 原件已标注为表头。
	ColumnCount  uint32 `json:"column_count,omitempty"`  // 原始行列数。
}

type Block struct {
	Text      string         // 解析器返回的 IR 文本，坐标以此为准。
	Source    Source         // 正文块在原件中的定位。
	Structure BlockStructure // 解析器确认的结构属性。
}

// SourceSpan 指向同版本的一个 IR 块及其块内文本区间。
type SourceSpan struct {
	BlockOrdinal int `json:"block_ordinal"` // 从 1 开始的 IR 块序号。
	StartRune    int `json:"start_rune"`    // 从 0 开始的 Unicode 偏移，包含此位置。
	EndRune      int `json:"end_rune"`      // 结束 Unicode 偏移，不含此位置。
}

type Chunk struct {
	Ordinal     int          `json:"ordinal"` // 版本内从 1 开始的切片序号。
	Text        string       `json:"text"`    // 来源正文，可包含块之间的换行分隔符。
	Source      Source       `json:"source"`  // 第一处原件定位，供现有预览使用。
	Spans       []SourceSpan `json:"-"`       // 完整来源区间，单独持久化。
	IndexPrefix string       `json:"-"`       // 检索前缀，例如标题路径、工作表名或续片表头。
	IndexText   string       `json:"-"`       // 检索输入，由 IndexPrefix 与当前原文正文组成。
}

type Parser interface {
	// Parse 根据文件名识别格式，在 ctx 期限内解析原件字节，返回正文块或解析错误。
	Parse(context.Context, string, []byte) ([]Block, error)
}

type ObjectStore interface {
	// Put 将原件字节写入指定对象键；写入失败返回错误。
	Put(context.Context, string, []byte) error
	// Get 按对象键读取原件字节；读取失败返回错误。
	Get(context.Context, string) ([]byte, error)
}

type Work struct {
	VersionID string `json:"version_id"` // 待处理版本 UUID。
	Attempt   int    `json:"attempt"`    // 入队时的尝试序号，用于拒绝旧任务。
}

func (v Version) ObjectKey() string {
	return "spaces/" + v.SpaceID + "/documents/" + v.DocumentID + "/" + v.ID
}

func SupportedFilename(name string) bool {
	if len(name) == 0 || len(name) > 255 || !utf8.ValidString(name) || strings.ContainsAny(name, "/\\\x00\r\n") {
		return false
	}
	_, suffix, found := strings.Cut(strings.ToLower(name), ".")
	if !found {
		return false
	}
	if last := strings.LastIndexByte(suffix, '.'); last >= 0 {
		suffix = suffix[last+1:]
	}
	switch suffix {
	case "md", "txt", "docx", "xlsx", "pdf":
		return true
	default:
		return false
	}
}
