package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"myai-knowledge/internal/ingest"
	"myai-knowledge/internal/logfactory"
	"myai-knowledge/internal/opensearch"
)

const (
	space = "eval_space"
	kb    = "eval_kb"
	topK  = 5
)

type sample struct {
	spaceID string         // 合成样本所属空间。
	kbID    string         // 合成样本所属库。
	version string         // 合成版本 ID。
	from    int64          // 生效序号，含该序号。
	to      int64          // 失效序号，不含该序号。
	blocks  []ingest.Block // 入库切片器使用的样本 IR。
}

type evidence struct {
	sample sample       // 权威样本版本与 IR。
	chunk  ingest.Chunk // 权威切片正文与定位。
}

type question struct {
	id      string // 可公开输出的用例编号。
	query   string // 合成查询，不写入日志。
	seq     int64  // 提供给召回的合成发布序号。
	version string // 预期证据所属版本；空值期待无结果。
	chunk   int    // 黄金切片序号，从 1 开始。
	block   int    // 必须命中的 IR 块序号，从 1 开始。
}

type metrics struct {
	positive int           // 有预期证据的用例数。
	matched  int           // 前 K 召回预期切片的用例数。
	cited    int           // 找到预期切片且回查引用正确的用例数。
	negative int           // 预期无命中的用例数。
	p95      time.Duration // 本次小样本召回与证据回查耗时 P95。
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "BM25 样本评测失败，请检查 log/log.txt")
		os.Exit(1)
	}
}

// run 仅用内置合成语料评测，读取专用 OpenSearch 测试连接环境变量。
func run() (outcome error) {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	factory, err := logfactory.Open(dir)
	if err != nil {
		return err
	}
	defer factory.Close()
	log := factory.Logger("bm25.eval")
	defer func() {
		if outcome != nil {
			log.Error("BM25 样本评测失败", "event", "bm25.eval_failed", "reason", outcome.Error())
		}
	}()
	// 1. 每次创建唯一的评测索引，不使用业务索引或业务数据库。
	index := "bm25_chunks_eval_cjk_v1_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	adapter, err := opensearch.NewBM25(opensearch.Config{
		Endpoint: os.Getenv("KNOWLEDGE_EVAL_OPENSEARCH_URL"), Index: index,
		Username: os.Getenv("KNOWLEDGE_EVAL_OPENSEARCH_USER"), Password: os.Getenv("KNOWLEDGE_EVAL_OPENSEARCH_PASSWORD"),
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := adapter.CreateIndex(ctx); err != nil {
		return err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := adapter.DropEvaluationIndex(cleanup); err != nil {
			log.Warn("评测索引清理失败", "event", "bm25.eval_cleanup_failed", "index", index)
			outcome = errors.Join(outcome, err)
		}
	}()
	// 2. 走真实切片器及 BM25 写入，并单独保留权威正文和来源。
	corpus, questions := fixtures()
	m, err := evaluate(ctx, adapter, corpus, questions)
	if err != nil {
		return err
	}
	fmt.Printf("Recall@%d = %.2f（%d/%d）；引用命中 %d/%d；隔离用例 %d 项；样本 P95 = %.1f ms\n",
		topK, float64(m.matched)/float64(m.positive), m.matched, m.positive, m.cited, m.positive, m.negative, float64(m.p95)/float64(time.Millisecond))
	if m.matched != m.positive || m.cited != m.positive {
		return errors.New("部分黄金问题未命中预期引用")
	}
	return nil
}

// evaluate 通过指定适配器检索样本，逐条验证候选范围和具体引用位置。
func evaluate(ctx context.Context, adapter *opensearch.BM25, corpus []sample, questions []question) (metrics, error) {
	// 1. 写入合成投影，同时构造内存权威快照；不从 OpenSearch 读正文。
	authority := make(map[string]evidence)
	var projections []opensearch.Projection
	for _, doc := range corpus {
		chunks, err := ingest.Split(doc.blocks)
		if err != nil {
			return metrics{}, err
		}
		for _, chunk := range chunks {
			id := fmt.Sprintf("%s_%d", doc.version, chunk.Ordinal)
			authority[id] = evidence{doc, chunk}
			projections = append(projections, opensearch.Projection{ID: id, SpaceID: doc.spaceID, KBID: doc.kbID,
				VersionID: doc.version, Text: chunk.IndexText, VisibleFrom: doc.from, VisibleTo: doc.to})
		}
	}
	for rows := range slices.Chunk(projections, opensearch.MaxBatch) {
		if err := adapter.BulkIndex(ctx, rows); err != nil {
			return metrics{}, err
		}
	}
	// 2. 在相同序号回查候选；任何越界结果都使评测失败。
	var result metrics
	var durations []time.Duration
	for _, q := range questions {
		start := time.Now()
		hits, err := adapter.Search(ctx, opensearch.Query{SpaceID: space, KBID: kb, Seq: q.seq, Text: q.query, Limit: topK})
		if err != nil {
			return result, fmt.Errorf("评测用例 %s: %w", q.id, err)
		}
		found, cited := false, false
		for _, hit := range hits {
			e, ok := authority[hit.ID]
			if !ok || e.sample.spaceID != space || e.sample.kbID != kb || e.sample.from > q.seq || (e.sample.to != 0 && e.sample.to <= q.seq) {
				return result, fmt.Errorf("评测用例 %s 返回了范围外候选", q.id)
			}
			if e.sample.version == q.version && e.chunk.Ordinal == q.chunk {
				found = true
				cited = matchesBlock(e, q.block)
			}
		}
		durations = append(durations, time.Since(start))
		if q.version == "" {
			if len(hits) != 0 {
				return result, fmt.Errorf("评测用例 %s 预期无候选", q.id)
			}
			result.negative++
			continue
		}
		result.positive++
		if found {
			result.matched++
		}
		if cited {
			result.cited++
		} else {
			fmt.Printf("未命中预期引用：%s\n", q.id)
		}
	}
	slices.Sort(durations)
	if len(durations) != 0 {
		result.p95 = durations[(len(durations)*95+99)/100-1]
	}
	return result, nil
}

// matchesBlock 校验引用落在预期 IR 块，且指向真实非空的块内文本。
func matchesBlock(e evidence, ordinal int) bool {
	if ordinal < 1 || ordinal > len(e.sample.blocks) {
		return false
	}
	runes := []rune(e.sample.blocks[ordinal-1].Text)
	for _, span := range e.chunk.Spans {
		if span.BlockOrdinal == ordinal && span.StartRune >= 0 && span.EndRune > span.StartRune && span.EndRune <= len(runes) {
			return strings.Contains(e.chunk.Text, string(runes[span.StartRune:span.EndRune]))
		}
	}
	return false
}

// fixtures 提供可重复的中文制度、PDF 来源、Excel 表头和可见区间样本。
func fixtures() ([]sample, []question) {
	heading := ingest.Source{Heading: "差旅报销", HeadingPath: []string{"财务制度", "差旅报销"}}
	table := ingest.BlockStructure{Kind: "table_row", TableID: 1, ColumnCount: 2}
	header := table
	header.TableHeader = true
	return []sample{
			{space, kb, "travel", 1, 0, []ingest.Block{
				{Text: "差旅报销", Source: heading, Structure: ingest.BlockStructure{Kind: "heading", HeadingLevel: 2}},
				{Text: "差旅金额超过三千元，由部门负责人审批。", Source: heading},
			}},
			{space, kb, "pdf", 1, 0, []ingest.Block{
				{Text: "设备保修期限为十二个月。", Source: ingest.Source{Page: 2}},
				{Text: "办理离职需归还门禁卡。", Source: ingest.Source{Page: 3}},
			}},
			{space, kb, "excel", 1, 0, []ingest.Block{
				{Text: "预算科目 | 金额", Source: ingest.Source{Sheet: "年度预算", Row: 1}, Structure: header},
				{Text: "培训经费 | 12000", Source: ingest.Source{Sheet: "年度预算", Row: 3}, Structure: table},
			}},
			{space, kb, "expired", 1, 2, []ingest.Block{{Text: "obsoletebadge"}}},
			{space, kb, "future", 3, 0, []ingest.Block{{Text: "futurebadge"}}},
			{"outside_space", kb, "other_space", 1, 0, []ingest.Block{{Text: "crossspacekeyword"}}},
			{space, "outside_kb", "other_kb", 1, 0, []ingest.Block{{Text: "crosslibrarykeyword"}}},
		}, []question{
			{"travel_approval", "差旅审批", 2, "travel", 1, 2},
			{"warranty_page", "设备保修期限", 2, "pdf", 1, 1},
			{"access_card_page", "归还门禁卡", 2, "pdf", 2, 2},
			{"excel_budget_row", "培训经费", 2, "excel", 1, 2},
			{"upper_bound_before", "obsoletebadge", 1, "expired", 1, 1},
			{"lower_bound_at", "futurebadge", 3, "future", 1, 1},
			{"upper_bound_excluded", "obsoletebadge", 2, "", 0, 0},
			{"future_excluded", "futurebadge", 2, "", 0, 0},
			{"other_space_excluded", "crossspacekeyword", 2, "", 0, 0},
			{"other_kb_excluded", "crosslibrarykeyword", 2, "", 0, 0},
		}
}
