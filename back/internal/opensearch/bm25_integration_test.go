package opensearch

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestBM25LiveProjection 用最小 OpenSearch 发行版验证协议及过滤，不代替 CJK 样本评测。
func TestBM25LiveProjection(t *testing.T) {
	endpoint := os.Getenv("KNOWLEDGE_TEST_OPENSEARCH_URL")
	if endpoint == "" {
		t.Skip("尚未配置隔离 OpenSearch 实例")
	}
	name := "bm25_chunks_eval_cjk_v1_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	b, err := NewBM25(Config{Endpoint: endpoint, Index: name, Username: os.Getenv("KNOWLEDGE_TEST_OPENSEARCH_USER"), Password: os.Getenv("KNOWLEDGE_TEST_OPENSEARCH_PASSWORD")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// 1. 对无分析模块的测试节点，仅用标准分词测试 NDJSON、刷新和过滤语义。
	const mapping = `{"settings":{"number_of_shards":1,"number_of_replicas":0},"mappings":{"dynamic":"strict","properties":{"space_id":{"type":"keyword"},"kb_id":{"type":"keyword"},"version_id":{"type":"keyword"},"text":{"type":"text"},"chunk_revision":{"type":"integer"},"visible_from":{"type":"long"},"visible_to":{"type":"long"}}}}`
	var created map[string]any
	if err := b.request(ctx, http.MethodPut, "/"+name, "application/json", strings.NewReader(mapping), &created); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := b.DropEvaluationIndex(cleanup); err != nil {
			t.Errorf("清理隔离索引失败：%v", err)
		}
	})
	rows := []Projection{
		{ID: "old", SpaceID: "space_1", KBID: "kb_1", VersionID: "v1", Text: "reimbursement", VisibleFrom: 1, VisibleTo: 2},
		{ID: "new", SpaceID: "space_1", KBID: "kb_1", VersionID: "v2", Text: "reimbursement", VisibleFrom: 2},
		{ID: "other_space", SpaceID: "space_2", KBID: "kb_1", VersionID: "v3", Text: "reimbursement", VisibleFrom: 1},
		{ID: "other_kb", SpaceID: "space_1", KBID: "kb_2", VersionID: "v4", Text: "reimbursement", VisibleFrom: 1},
	}
	if err := b.BulkIndex(ctx, rows); err != nil {
		t.Fatal(err)
	}
	// 2. 不额外调用 refresh，两次读按同一字段的可见区间返回不同的正式候选。
	for i, want := range []string{"old", "new"} {
		hits, err := b.Search(ctx, Query{SpaceID: "space_1", KBID: "kb_1", Seq: int64(i + 1), Text: "reimbursement", Limit: 5})
		if err != nil || len(hits) != 1 || hits[0].ID != want || hits[0].Revision != 0 {
			t.Fatalf("第 %d 个快照候选不符：%v / %v", i+1, hits, err)
		}
	}
	// 3. 严格映射下同步人工修订；搜索只回传新代次，不再命中旧正文。
	revised := rows[1]
	revised.WriteVersion, revised.Revision, revised.Text = 20, 2, "updatedpolicy"
	if err := b.BulkIndex(ctx, []Projection{revised}); err != nil {
		t.Fatal(err)
	}
	late := rows[1]
	late.WriteVersion = 19
	if err := b.BulkIndex(ctx, []Projection{late}); err == nil {
		t.Fatal("迟到的旧写版本不可覆盖人工修订")
	}
	q := Query{SpaceID: "space_1", KBID: "kb_1", Seq: 2, Text: "updatedpolicy", Limit: 5}
	hits, err := b.Search(ctx, q)
	if err != nil || len(hits) != 1 || hits[0].ID != revised.ID || hits[0].Revision != 2 {
		t.Fatalf("人工修订的候选或代次不符：%v / %v", hits, err)
	}
	q.Text = rows[1].Text
	if hits, err := b.Search(ctx, q); err != nil || len(hits) != 0 {
		t.Fatalf("人工修订后仍命中旧正文：%v / %v", hits, err)
	}
}
