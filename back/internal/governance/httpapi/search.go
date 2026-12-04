package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

type searchChannels struct {
	BM25   bool `json:"bm25"`   // 是否开启关键词检索。
	Vector bool `json:"vector"` // 是否开启已配置的向量检索。
	Graph  bool `json:"graph"`  // 本期须关闭图谱检索。
}

type searchRequest struct {
	KBs      []string       `json:"kb_ids"`   // 当前空间下 1–20 个不同库的 UUID。
	Query    string         `json:"query"`    // 1–1000 个字符，作为 BM25 查询文本。
	Top      int            `json:"top_k"`    // 最多返回 1–50 个切片。
	Channels searchChannels `json:"channels"` // 仅接受 BM25。
	Rerank   string         `json:"rerank"`   // 当前仅接受 off。
	Filters  *struct{}      `json:"filters"`  // 仅接受缺省、null 或空对象，不可提交未实现过滤。
	Debug    bool           `json:"debug"`    // 是否返回阶段和候选诊断。
}

type searchRankVO struct {
	Rank  int     `json:"rank"`  // 可返回候选的排序，从 1 起。
	Score float64 `json:"score"` // BM25 原始分。
}

type searchChannelVO struct {
	BM25   *searchRankVO `json:"bm25,omitempty"`   // 关键词通道名次与原始 BM25 分。
	Vector *searchRankVO `json:"vector,omitempty"` // 向量通道名次与原始相似度分。
}

type searchScoreVO struct {
	Fused float64 `json:"fused"` // 单通道时等于 BM25 原始分，并未做融合。
}

type searchHitVO struct {
	Rank       int             `json:"rank"`           // 响应排名，从 1 起。
	Chunk      string          `json:"chunk_id"`       // 权威切片 UUID。
	Document   string          `json:"document_id"`    // 来源文档 UUID。
	Version    string          `json:"version_id"`     // 来源版本 UUID。
	KB         string          `json:"kb_id"`          // 来源知识库 UUID。
	Title      string          `json:"document_title"` // 来源文档标题。
	Number     int             `json:"version_number"` // 文档内版本编号。
	Text       string          `json:"text"`           // 限长的权威切片正文。
	Highlights [][2]int        `json:"highlights"`     // UTF-16 区间；本期不生成高亮。
	Heading    []string        `json:"heading_path"`   // 原文标题路径。
	Locator    locatorVO       `json:"locator"`        // 原文位置及范围。
	Score      searchScoreVO   `json:"score"`          // 兼容契约中的得分结构。
	Channels   searchChannelVO `json:"channels"`       // 本命中适用的召回通道详情。
}

type searchDiagnosticHitVO struct {
	Chunk        string `json:"chunk_id"` // 已通过复核的候选 UUID。
	searchRankVO        // 该候选在单通道的排序和分数。
}

// searchSpace 接收同源会话 POST、空间 UUID 及 BM25 请求，返回权威切片和可选诊断。
// 越权、快照冲突或依赖不可用返回统一错误体，不返回部分结果。
func (h *handler) searchSpace(c *gin.Context) {
	w, r := c.Writer, c.Request
	w.Header().Set("Cache-Control", "no-store")
	start := time.Now()
	var in searchRequest
	if !h.decode(w, r, &in) {
		return
	}
	if (!in.Channels.BM25 && !in.Channels.Vector) || in.Channels.Graph || in.Rerank != "off" {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	// 1. 限制此实例的并发检索；查询和正文不进入日志。
	select {
	case h.searchSlots <- struct{}{}:
		defer func() { <-h.searchSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		h.replyError(w, r, http.StatusTooManyRequests, "rate_limited", "检索请求较多，请稍后重试")
		return
	}
	result, err := h.search.SearchWithChannels(r.Context(), cookieSecret(r), c.Param("space"), in.KBs, in.Query, in.Top, governance.SearchChannels{BM25: in.Channels.BM25, Vector: in.Channels.Vector})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// 2. 仅序列化已复核命中；丢弃的候选 ID 不返回诊断。
	hits := make([]searchHitVO, 0, len(result.Matches))
	for i, match := range result.Matches {
		p := match.Passage
		loc := sourceDTO(p.Format, p.Source)
		if len(p.Spans) > 0 {
			loc.BlockRange = &[2]int{p.Spans[0].BlockOrdinal, p.Spans[len(p.Spans)-1].BlockOrdinal}
		}
		channelRanks := searchChannelVO{}
		if match.BM25Rank > 0 {
			rank := searchRankVO{Rank: match.BM25Rank, Score: match.BM25Score}
			channelRanks.BM25 = &rank
		}
		if match.VectorRank > 0 {
			rank := searchRankVO{Rank: match.VectorRank, Score: match.VectorScore}
			channelRanks.Vector = &rank
		}
		hits = append(hits, searchHitVO{Rank: i + 1, Chunk: p.ID, Document: p.Document, Version: p.Version, KB: p.KB, Title: p.Title, Number: p.Number, Text: p.Text, Highlights: [][2]int{}, Heading: headingDTO(p.Source), Locator: loc, Score: searchScoreVO{Fused: match.Score}, Channels: channelRanks})
	}
	response := map[string]any{"hits": hits, "request_id": requestID(r)}
	if in.Debug {
		bm25Channel := make([]searchDiagnosticHitVO, 0, len(result.BM25Results))
		for _, match := range result.BM25Results {
			bm25Channel = append(bm25Channel, searchDiagnosticHitVO{Chunk: match.Passage.ID, searchRankVO: searchRankVO{Rank: match.BM25Rank, Score: match.BM25Score}})
		}
		vectorChannel := make([]searchDiagnosticHitVO, 0, len(result.VectorResults))
		for _, match := range result.VectorResults {
			vectorChannel = append(vectorChannel, searchDiagnosticHitVO{Chunk: match.Passage.ID, searchRankVO: searchRankVO{Rank: match.VectorRank, Score: match.VectorScore}})
		}
		response["diagnostics"] = map[string]any{
			"published_seq": result.Sequences, "degraded": []any{}, "truncated": result.Truncated, "retried_due_to_publish_switch": result.Retried,
			"timings_ms": map[string]int64{"total": time.Since(start).Milliseconds(), "bm25": result.BM25Time.Milliseconds(), "vector": result.VectorTime.Milliseconds(), "hydrate": result.HydrateTime.Milliseconds()},
			"candidates": map[string]int{"bm25": result.BM25Recalled, "vector": result.VectorRecalled, "after_fusion": result.AfterFusion, "after_filter": len(hits), "returned": len(hits)},
			"rerank":     map[string]string{"status": "disabled"}, "channel_results": map[string][]searchDiagnosticHitVO{"bm25": bm25Channel, "vector": vectorChannel},
		}
	}
	writeJSON(w, http.StatusOK, response)
}
