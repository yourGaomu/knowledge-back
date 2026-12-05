package ingest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"myai-knowledge/internal/registry"
)

const (
	chunkRunes         = 800             // 带上下文的本地字符上限，不代表模型 Token 上限。
	chunkOverlapRunes  = 80              // 可保留的完整尾部文本上限。
	maxChunkBlocks     = 8000            // 与 Python IR 块数上限一致。
	maxChunkInputBytes = 2 << 20         // 与 Python IR 文本字节上限一致。
	StructuredV1       = "structured_v1" // 启动时选定的结构感知策略。
)

// ErrChunkLimit 表示原件存在无法在不拆行的前提下放入预算的表格内容。
var ErrChunkLimit = errors.New("表格行或表头超出切片上限")
var errChunkInput = errors.New("切片输入超出 IR 预算")

// StructuredChunkLimits 无入参，返回内置结构切片的最大字符数和最大重叠字符数。
func StructuredChunkLimits() (maxChars, overlapChars int) { return chunkRunes, chunkOverlapRunes }

// Chunker 接收同一个文档版本的有序 IR，返回带原文定位的切片或失败。
type Chunker interface {
	Split([]Block) ([]Chunk, error)
}

// StructuredChunker 使用当前版本的结构感知切片策略。
type StructuredChunker struct{}

// Split 按原文顺序聚合同节正文、按整行打包表格，保留来源区间。
func (StructuredChunker) Split(blocks []Block) ([]Chunk, error) { return Split(blocks) }

// NewChunkerRegistry 注册当前结构感知算法；未知配置不回退到其他算法。
func NewChunkerRegistry() (*registry.Registry[struct{}, Chunker], error) {
	return registry.New(registry.Entry[struct{}, Chunker]{ID: StructuredV1,
		Spec: registry.Spec{Version: 1, Capability: "chunk_split", Health: registry.LocalReady,
			Limits: registry.Limits{InputBudget: "最多 8000 个块、2 MiB 文本；单片最多 800 字符"}},
		Build: func(_ context.Context, _ struct{}, monitor *registry.Monitor) (Chunker, error) {
			return observedChunker{monitor: monitor}, nil
		}})
}

type observedChunker struct{ monitor *registry.Monitor }

func (s observedChunker) Split(blocks []Block) (chunks []Chunk, err error) {
	start := time.Now()
	defer func() {
		outcome := registry.OK
		if err != nil {
			outcome = registry.Invalid
		}
		s.monitor.Observe(outcome, start)
	}()
	if len(blocks) > maxChunkBlocks {
		return nil, errChunkInput
	}
	total := 0
	for _, block := range blocks {
		if len(block.Text) > maxChunkInputBytes-total {
			return nil, errChunkInput
		}
		total += len(block.Text)
	}
	return Split(blocks)
}

// Split 将按原件顺序排列的 IR 块切分为正文、来源区间及检索文本；表格超限时返回错误且不保留半套结果。
func Split(blocks []Block) ([]Chunk, error) {
	var chunks []Chunk
	// 1. 按表实例登记首部表头，处理同一工作表内并列的表。
	headers := make(map[uint32][]string)
	dataSeen := make(map[uint32]bool)
	for _, block := range blocks {
		s := block.Structure
		if s.Kind != "table_row" || s.TableID == 0 {
			continue
		}
		if !s.TableHeader {
			dataSeen[s.TableID] = true
		} else if !dataSeen[s.TableID] {
			headers[s.TableID] = append(headers[s.TableID], block.Text)
		}
	}
	// 2. 在章节、代码、页与表格边界处分组；当前 PDF 解析只提供页级来源。
	for start := 0; start < len(blocks); {
		end := start + 1
		for end < len(blocks) && sameChunkSection(blocks[start], blocks[end]) {
			end++
		}
		var err error
		if blocks[start].Structure.Kind == "table_row" {
			chunks, err = appendTableChunks(chunks, blocks[start:end], start, headers[blocks[start].Structure.TableID])
		} else {
			chunks = appendTextChunks(chunks, blocks[start:end], start)
		}
		if err != nil {
			return nil, err
		}
		start = end
	}
	return chunks, nil
}

// sameChunkSection 判断候选块能否并入当前组；每次标题出现都会开启新章节实例。
func sameChunkSection(first, next Block) bool {
	a, b := first.Structure, next.Structure
	if b.Kind == "heading" || a.Kind == "code" || b.Kind == "code" || first.Source.Page != next.Source.Page ||
		first.Source.Sheet != next.Source.Sheet || first.Source.Heading != next.Source.Heading ||
		!slices.Equal(first.Source.HeadingPath, next.Source.HeadingPath) {
		return false
	}
	if a.Kind == "table_row" || b.Kind == "table_row" {
		return a.Kind == b.Kind && a.TableID != 0 && a.TableID == b.TableID
	}
	return true
}

type textRange struct {
	start, end int // 分组缓冲区内源文本的起止位置。
	ordinal    int // 对应的 1 基 IR 块序号。
}

// appendTextChunks 在同节内打包正文，输出相对于各 IR 块的偏移而不是合成文本的偏移。
func appendTextChunks(out []Chunk, blocks []Block, offset int) []Chunk {
	// 1. 建立分组文本和坐标；块间换行不占任何原文区间。
	var body []rune
	var ranges []textRange
	for i, block := range blocks {
		if strings.TrimSpace(block.Text) == "" {
			continue
		}
		if len(body) != 0 {
			body = append(body, '\n')
		}
		start := len(body)
		body = append(body, []rune(block.Text)...)
		ranges = append(ranges, textRange{start, len(body), offset + i + 1})
	}
	heading := chunkHeading(blocks[0].Source)
	budget := chunkRunes - utf8.RuneCountInString(heading)
	// 2. 依次尝试行界、句界、词界与硬拆；有明确边界时才保留尾部重叠。
	for start := 0; start < len(body); {
		end := min(start+budget, len(body))
		if end < len(body) {
			if boundary := findTextBoundary(body, start+budget/2, end, true); boundary != 0 {
				end = boundary
			}
		}
		var spans []SourceSpan
		i := sort.Search(len(ranges), func(i int) bool { return ranges[i].end > start })
		for ; i < len(ranges) && ranges[i].start < end; i++ {
			r := ranges[i]
			spans = append(spans, SourceSpan{r.ordinal, max(start, r.start) - r.start, min(end, r.end) - r.start})
		}
		text := string(body[start:end])
		if len(spans) > 0 && strings.TrimSpace(text) != "" {
			source := blocks[spans[0].BlockOrdinal-offset-1].Source
			out = append(out, Chunk{Ordinal: len(out) + 1, Text: text, Source: source, Spans: spans, IndexPrefix: heading, IndexText: heading + text})
		}
		if end == len(body) {
			break
		}
		next := end
		if overlap := findTextBoundary(body, max(start+1, end-chunkOverlapRunes), end-1, false); overlap != 0 && strings.TrimSpace(string(body[overlap:end])) != "" {
			next = overlap
		}
		start = next
	}
	return out
}

// findTextBoundary 返回预算内优先级最高的断点，没有可用断点时返回 0。
func findTextBoundary(text []rune, low, high int, allowSpace bool) int {
	line, sentence, space := 0, 0, 0
	for i := high; i >= max(low, 1); i-- {
		r := text[i-1]
		if r == '\n' {
			if i >= 2 && text[i-2] == '\n' {
				return i
			}
			if line == 0 {
				line = i
			}
		}
		if sentence == 0 && (strings.ContainsRune("。！？；!?", r) || (r == '.' && (i == len(text) || unicode.IsSpace(text[i])))) {
			sentence = i
		}
		if allowSpace && space == 0 && unicode.IsSpace(r) {
			space = i
		}
	}
	if line != 0 {
		return line
	}
	if sentence != 0 {
		return sentence
	}
	return space
}

// appendTableChunks 在同表内打包整行，只在检索文本中补充续片表头。
func appendTableChunks(out []Chunk, rows []Block, offset int, headers []string) ([]Chunk, error) {
	// 1. 使用明确标注的首部表头；无表头时保留首行并按位置生成列名。
	if len(headers) == 0 {
		var columns []string
		for n := uint32(1); n <= min(rows[0].Structure.ColumnCount, 512); n++ {
			columns = append(columns, fmt.Sprintf("第%d列", n))
		}
		if len(columns) > 0 {
			label := strings.Join(columns, " | ")
			if utf8.RuneCountInString(label) > 160 {
				label = fmt.Sprintf("列序：从左至右 1–%d", len(columns))
			}
			headers = []string{label}
		}
	}
	heading, header := chunkHeading(rows[0].Source), strings.Join(headers, "\n")
	// 2. 表头与正文一起计预算，无法容纳完整单行时终止该文档切片，不截断数据。
	for start := 0; start < len(rows); {
		prefix := heading
		if !rows[start].Structure.TableHeader && header != "" {
			prefix += header + "\n"
		}
		used := utf8.RuneCountInString(prefix)
		var body []string
		var spans []SourceSpan
		for end := start; end < len(rows); end++ {
			n := utf8.RuneCountInString(rows[end].Text)
			separator := 0
			if end > start {
				separator = 1
			}
			if used+separator+n > chunkRunes {
				break
			}
			used += separator + n
			body = append(body, rows[end].Text)
			spans = append(spans, SourceSpan{offset + end + 1, 0, n})
		}
		if len(body) == 0 {
			return nil, ErrChunkLimit
		}
		text := strings.Join(body, "\n")
		out = append(out, Chunk{Ordinal: len(out) + 1, Text: text, Source: rows[start].Source, Spans: spans, IndexPrefix: prefix, IndexText: prefix + text})
		start += len(body)
	}
	return out, nil
}

// chunkHeading 构造有界检索前缀，完整标题路径仍保存在来源中。
func chunkHeading(source Source) string {
	label := strings.Join(source.HeadingPath, " > ")
	if label == "" {
		label = source.Heading
	}
	if source.Sheet != "" {
		label = source.Sheet
	}
	if label == "" {
		return ""
	}
	runes := []rune(label)
	return string(runes[max(0, len(runes)-120):]) + "\n"
}
