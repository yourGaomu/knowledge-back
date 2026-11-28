package graphsearch

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	space     = "10000000-0000-0000-0000-000000000001"
	library   = "20000000-0000-0000-0000-000000000001"
	foreign   = "20000000-0000-0000-0000-000000000002"
	withdrawn = "30000000-0000-0000-0000-000000000001"
	policy    = "40000000-0000-0000-0000-000000000001"
	cost      = "40000000-0000-0000-0000-000000000002"
	team      = "40000000-0000-0000-0000-000000000003"
	chunk     = "50000000-0000-0000-0000-000000000001"
)

func TestDictionaryMatchesLongChineseQuestionsWithoutModel(t *testing.T) {
	d, err := NewDictionary([]Name{{policy, "差旅费报销"}, {cost, "差旅费"}, {team, "ｈｒ 部门"}, {team, "部门"}, {cost, "部门"}, {cost, "费"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Match("差旅费报销超过 3000 元需要 ＨＲ　部门审批吗？", 8); !slices.Equal(got, []string{policy, team}) {
		t.Fatalf("未优先匹配长词或未规范化别名：%v", got)
	}
	if got := d.Match("这个部门的费需要谁批？", 8); len(got) != 0 {
		t.Fatalf("不应扩展歧义词和单字词：%v", got)
	}
}

func TestNeo4jFactorySendsScopedBoundedEvidenceQuery(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/db/knowledge/query/v2" || r.Method != "POST" {
			t.Error("Query API 未使用预绑定数据库及操作")
		}
		var req graphRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.AccessMode != "Read" || req.Parameters.Space != space || len(req.Parameters.Scopes) != 1 ||
			req.Parameters.Scopes[0].KB != library || req.Parameters.Scopes[0].Seq != 10 || !slices.Equal(req.Parameters.Scopes[0].Seeds, []string{policy}) ||
			!slices.Equal(req.Parameters.Withdrawn, []string{withdrawn}) || req.Parameters.Limit != 4 {
			t.Error("权威库快照、种子或撤下版本没有参数化绑定")
		}
		for _, required := range []string{"evidence.space_id = $space", "evidence.kb_id = scope.kb", "evidence.visible_from <= scope.seq", "NOT evidence.version_id IN $withdrawn", "size(facts) <= 64", "size(evidenceRows) <= 8"} {
			if !strings.Contains(req.Statement, required) {
				t.Errorf("缺少边界：%s", required)
			}
		}
		w.WriteHeader(http.StatusAccepted)
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"data":{"fields":["chunk_id","revision","matches"],"values":[["`+chunk+`",2,1]]}}`)
		} else {
			_, _ = io.WriteString(w, `{"errors":[{"message":"原始供应商错误"}]}`)
		}
	}))
	defer s.Close()
	f, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.Build(t.Context(), Neo4jEvidence, Config{Endpoint: s.URL, Database: "knowledge", Username: "readonly", Password: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	q := Query{Space: space, Sequences: map[string]int64{library: 10}, Seeds: map[string][]string{foreign: {policy}}, Withdrawn: []string{withdrawn}, Limit: 4}
	if _, err := c.Recall(t.Context(), q); err != errInput || calls.Load() != 0 {
		t.Fatal("未拒绝越库种子")
	}
	q.Seeds = map[string][]string{library: {policy, policy}}
	if rows, err := c.Recall(t.Context(), q); err != nil || len(rows) != 1 || rows[0].ID != chunk || rows[0].Revision != 2 || rows[0].Score != 1 {
		t.Fatalf("证据标识或修订号不符：%v / %v", rows, err)
	}
	if _, err := c.Recall(t.Context(), q); err != errRemote {
		t.Fatalf("Neo4j 流内错误没有拒绝或脱敏：%v", err)
	}
}
