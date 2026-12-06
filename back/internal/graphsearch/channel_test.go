package graphsearch

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myai-knowledge/internal/governance"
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

func TestDictionaryMatchesEvidenceBackedAliasesAndRejectsAmbiguity(t *testing.T) {
	dictionary, err := NewDictionary([]Name{
		{Entity: policy, Text: "财务部"}, {Entity: policy, Text: "Finance"},
		{Entity: cost, Text: "Travel"}, {Entity: team, Text: "Travel"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := dictionary.Match("Finance 审批差旅预算", 8); !slices.Equal(got, []string{policy}) {
		t.Fatalf("同实体别名未匹配：%v", got)
	}
	if got := dictionary.Match("Travel 的费用规则", 8); len(got) != 0 {
		t.Fatalf("跨实体歧义别名不应匹配：%v", got)
	}
}

func TestDictionaryEnforcesNameAndTrieCapacity(t *testing.T) {
	// 1. 验证生产词典的 4096 名称上限可正常构造并仍可识别末尾实体。
	names := make([]Name, 4096)
	for i := range names {
		names[i] = Name{Entity: policy, Text: fmt.Sprintf("企业制度编号%04d", i)}
	}
	dictionary, err := NewDictionary(names)
	if err != nil {
		t.Fatalf("正常容量词典构造失败：%v", err)
	}
	if got := dictionary.Match("请查企业制度编号4095的审批规则", 8); !slices.Equal(got, []string{policy}) {
		t.Fatalf("容量边界实体未匹配：%v", got)
	}

	// 2. 超过名称总量上限或自动机节点预算时必须明确拒绝，不静默构造部分词典。
	if _, err := NewDictionary(make([]Name, 16001)); err == nil {
		t.Fatal("超出词典名称总量上限仍被接受")
	}
	random := rand.New(rand.NewSource(19))
	alphabet := []byte("abcdefghijklmnopqrstuvwxyz0123456789")
	nodes := make([]Name, 4096)
	for i := range nodes {
		word := make([]byte, 64)
		for j := range word {
			word[j] = alphabet[random.Intn(len(alphabet))]
		}
		nodes[i] = Name{Entity: policy, Text: string(word)}
	}
	if _, err := NewDictionary(nodes); err == nil {
		t.Fatal("超过自动机节点预算仍被接受")
	}
}

// BenchmarkDictionaryBuild4096Names 测量生产词典上限下的构建时间和分配。
func BenchmarkDictionaryBuild4096Names(b *testing.B) {
	names := dictionaryBenchmarkNames()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := NewDictionary(names); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkDictionaryMatch1000Runes 测量 4096 个名称和千字符问句的匹配成本。
func BenchmarkDictionaryMatch1000Runes(b *testing.B) {
	names := dictionaryBenchmarkNames()
	dictionary, err := NewDictionary(names)
	if err != nil {
		b.Fatal(err)
	}
	question := strings.Repeat("本制度的费用是否需要审批？", 100)
	b.SetBytes(int64(len(question)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		dictionary.Match(question, 8)
	}
}

// dictionaryBenchmarkNames 生成 4096 个不同实体及短名称，模拟实体词典冷启动基准。
func dictionaryBenchmarkNames() []Name {
	// 1. 使用确定性 UUID 和中文公共前缀，保证本机和 CI 可复现相同输入。
	names := make([]Name, 4096)
	for i := range names {
		entity := fmt.Sprintf("40000000-0000-0000-0000-%012x", i+1)
		names[i] = Name{Entity: entity, Text: fmt.Sprintf("企业制度编号%04d", i)}
	}
	return names
}

func TestNeo4jFactorySendsScopedBoundedEvidenceQuery(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/db/knowledge/query/v2" || r.Method != "POST" {
			t.Error("Query API 未使用预绑定数据库及操作")
		}
		var req graphRequest[recallParams]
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

// TestNeo4jUsesConfiguredCAAndBasicAuthentication 验证内部 HTTPS 信任链和查询用途凭证。
func TestNeo4jUsesConfiguredCAAndBasicAuthentication(t *testing.T) {
	// 1. 启动隔离 HTTPS 服务，固定检查 Query API 路径、只读语句及用途账号。
	var calls atomic.Int32
	var sawTLS, sawAuth atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		user, password, ok := r.BasicAuth()
		sawTLS.Store(r.TLS != nil)
		sawAuth.Store(ok && user == "graph_query" && password == "test-only-password")
		if r.Method != http.MethodPost || r.URL.Path != "/db/neo4j/query/v2" {
			t.Errorf("Neo4j Query API 路径或方法错误：%s %s", r.Method, r.URL.Path)
		}
		var request graphRequest[recallParams]
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Statement != "RETURN 1 AS ready" || request.AccessMode != "Read" {
			t.Errorf("Neo4j 健康探针请求不符合固定只读契约：%+v，错误：%v", request, err)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"data":{"fields":["ready"],"values":[[1]]}}`)
	}))
	defer server.Close()
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	factories, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}

	// 2. 配置服务端证书作为额外受信 CA 后，应完成证书主机名校验和 Basic Auth。
	channel, err := factories.Build(t.Context(), Neo4jEvidence, Config{Endpoint: server.URL, Database: "neo4j",
		Username: "graph_query", Password: "test-only-password", CACertPEM: certificate})
	if err != nil {
		t.Fatal(err)
	}
	if err := channel.Check(t.Context()); err != nil || !sawTLS.Load() || !sawAuth.Load() || calls.Load() != 1 {
		t.Fatalf("内部 HTTPS 查询失败：TLS=%t 账号=%t 请求数=%d 错误=%v", sawTLS.Load(), sawAuth.Load(), calls.Load(), err)
	}

	// 3. 缺少受信 CA 时必须在 TLS 握手失败，不能降级为跳过证书校验。
	withoutCA, err := factories.Build(t.Context(), Neo4jEvidence, Config{Endpoint: server.URL, Database: "neo4j",
		Username: "graph_query", Password: "test-only-password"})
	if err != nil {
		t.Fatal(err)
	}
	if err := withoutCA.Check(t.Context()); err == nil || calls.Load() != 1 {
		t.Fatalf("未配置 CA 时不应信任内部证书：请求数=%d 错误=%v", calls.Load(), err)
	}

	// 4. 不接受无法解析的 CA 或以明文 HTTP 搭配 CA，避免凭证降级传输。
	for _, config := range []Config{
		{Endpoint: server.URL, Database: "neo4j", Username: "graph_query", Password: "test-only-password", CACertPEM: []byte("not a certificate")},
		{Endpoint: "http://127.0.0.1:7474", Database: "neo4j", Username: "graph_query", Password: "test-only-password", CACertPEM: certificate},
	} {
		if _, err := factories.Build(t.Context(), Neo4jEvidence, config); err == nil {
			t.Fatal("不安全 Neo4j TLS 配置未被拒绝")
		}
	}
}

func TestNeo4jEntityBrowseDecodesBoundedAliasEvidence(t *testing.T) {
	// 1. 构造一项带独立关系来源的别名候选，模拟固定 Query API 返回。
	evidence := []any{chunk, policy, "财务部", "审批", "差旅费", library,
		"30000000-0000-0000-0000-000000000002", chunk, 1, 10, 2, 1, 10, 1}
	aliasEvidence := append([]any{policy, "Finance"}, evidence...)
	response, err := json.Marshal(map[string]any{"data": map[string]any{
		"fields": []string{"id", "name", "aliases", "evidence"},
		"values": [][]any{{policy, "财务部", [][]any{aliasEvidence}, [][]any{evidence}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request graphRequest[entityBrowseParams]
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request.Parameters.Space != space || request.Parameters.KB != library || request.Parameters.Settings != 2 ||
			request.Parameters.Seq != 10 || request.Parameters.Query != "finance" || request.AccessMode != "Read" {
			t.Error("实体别名查询未绑定授权库快照及筛选参数")
		}
		for _, required := range []string{"e.subject_aliases", "e.object_aliases", "e.visible_from<=$seq", "e.visible_to>$seq", "LIMIT 33"} {
			if !strings.Contains(request.Statement, required) {
				t.Errorf("别名查询缺少来源或容量边界：%s", required)
			}
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write(response)
	}))
	defer server.Close()

	// 2. 构造只读通道，确保别名和对应来源证据以受限类型返回。
	registry, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	channel, err := registry.Build(t.Context(), Neo4jEvidence,
		Config{Endpoint: server.URL, Database: "knowledge", Username: "reader", Password: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := channel.ScanEntities(t.Context(), governance.DocumentScope{Space: space, KB: library},
		governance.GraphSearchScope{Sequence: 10, Settings: 2}, "", "finance", 25)
	if err != nil || len(rows) != 1 || len(rows[0].Aliases) != 1 ||
		rows[0].Aliases[0].EntityID != policy || rows[0].Aliases[0].Name != "Finance" ||
		rows[0].Aliases[0].Evidence.Chunk != chunk || rows[0].Aliases[0].Evidence.Subject != "财务部" {
		t.Fatalf("别名及出处没有按预期解码：%+v / %v", rows, err)
	}
}

func TestConcurrentQueriesShareOneDictionaryLoadPerGeneration(t *testing.T) {
	// 1. 模拟真实 Query API 同一知识库的并发词典读取。
	var nameCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Statement string `json:"statement"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		if strings.Contains(request.Statement, "coalesce(scope.generation,0)") {
			_, _ = io.WriteString(w, `{"data":{"fields":["generation"],"values":[[7]]}}`)
			return
		}
		nameCalls.Add(1)
		time.Sleep(20 * time.Millisecond)
		_, _ = io.WriteString(w, `{"data":{"fields":["entity_id","name"],"values":[["`+policy+`","差旅费报销"],["`+policy+`","Finance"]]}}`)
	}))
	defer server.Close()
	registry, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	channel, err := registry.Build(t.Context(), Neo4jEvidence,
		Config{Endpoint: server.URL, Database: "knowledge", Username: "reader", Password: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	client := channel.(*neo4j)

	// 2. 同一设置、发布序号及 Neo4j 代次只加载一次，并向所有调用者交付相同词典。
	const concurrent = 32
	var wait sync.WaitGroup
	errors := make(chan error, concurrent)
	for range concurrent {
		wait.Go(func() {
			entry, err := client.dictionary(t.Context(), space, library, 2, 10)
			if err != nil {
				errors <- err
				return
			}
			if got := entry.dictionary.Match("Finance 审批差旅费", 8); !slices.Equal(got, []string{policy}) {
				errors <- fmt.Errorf("并发词典结果不符：%v", got)
			}
		})
	}
	wait.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
	if got := nameCalls.Load(); got != 1 {
		t.Fatalf("并发未合并词典构建请求：Neo4j 请求了 %d 次，期望一次", got)
	}
}

func TestDictionaryCacheUsesBoundedLRUEviction(t *testing.T) {
	// 1. 模拟超过单实例缓存容量的多个知识库词典读取。
	var nameCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Statement string `json:"statement"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		if strings.Contains(request.Statement, "coalesce(scope.generation,0)") {
			_, _ = io.WriteString(w, `{"data":{"fields":["generation"],"values":[[7]]}}`)
			return
		}
		nameCalls.Add(1)
		_, _ = io.WriteString(w, `{"data":{"fields":["entity_id","name"],"values":[["`+policy+`","财务部"]]}}`)
	}))
	defer server.Close()
	factories, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	channel, err := factories.Build(t.Context(), Neo4jEvidence,
		Config{Endpoint: server.URL, Database: "knowledge", Username: "reader", Password: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	client := channel.(*neo4j)
	ids := make([]string, maxDictionaryCaches+1)
	for index := 0; index < maxDictionaryCaches; index++ {
		ids[index] = fmt.Sprintf("20000000-0000-0000-0000-%012x", index+1)
		if _, err := client.dictionary(t.Context(), space, ids[index], 2, 10); err != nil {
			t.Fatal(err)
		}
	}
	if len(client.cache) != maxDictionaryCaches || client.cacheOrder[0] != graphID("scope", space, ids[0]) {
		t.Fatalf("LRU 超限淘汰顺序不符：缓存 %d，最旧 %s", len(client.cache), client.cacheOrder[0])
	}

	// 2. 命中最初的热库后应提升到最近使用位置；加载新库淘汰下一个冷库，而不清空缓存。
	if _, err := client.dictionary(t.Context(), space, ids[0], 2, 10); err != nil {
		t.Fatal(err)
	}
	if client.cacheOrder[len(client.cacheOrder)-1] != graphID("scope", space, ids[0]) {
		t.Fatal("缓存命中未提升为最近使用")
	}
	ids[maxDictionaryCaches] = fmt.Sprintf("20000000-0000-0000-0000-%012x", maxDictionaryCaches+1)
	if _, err := client.dictionary(t.Context(), space, ids[maxDictionaryCaches], 2, 10); err != nil {
		t.Fatal(err)
	}
	if _, ok := client.cache[graphID("scope", space, ids[0])]; !ok {
		t.Fatal("LRU 淘汰了仍在使用的热词典")
	}
	if _, ok := client.cache[graphID("scope", space, ids[1])]; ok || len(client.cache) != maxDictionaryCaches {
		t.Fatal("LRU 未淘汰最冷词典或缓存超过固定上限")
	}
	before := nameCalls.Load()
	if _, err := client.dictionary(t.Context(), space, ids[1], 2, 10); err != nil {
		t.Fatal(err)
	}
	if nameCalls.Load() != before+1 {
		t.Fatal("被淘汰的词典未按需重新加载")
	}
}

func TestLateOldDictionaryLoadCannotOverwriteNewGeneration(t *testing.T) {
	// 1. 让旧代次词典加载停留在远端请求，再让新代次先完成并进入缓存。
	var generationCalls atomic.Int32
	var nameCalls atomic.Int32
	oldLoadStarted := make(chan struct{})
	releaseOldLoad := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request graphRequest[dictionaryQuery]
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		if strings.Contains(request.Statement, "coalesce(scope.generation,0)") {
			call := generationCalls.Add(1)
			generation := 8
			if call == 1 {
				generation = 7
			}
			_, _ = fmt.Fprintf(w, `{"data":{"fields":["generation"],"values":[[%d]]}}`, generation)
			return
		}
		load := nameCalls.Add(1)
		name := "新代次实体"
		if load == 1 {
			close(oldLoadStarted)
			select {
			case <-releaseOldLoad:
			case <-r.Context().Done():
				return
			}
			name = "旧代次实体"
		}
		_, _ = fmt.Fprintf(w, `{"data":{"fields":["entity_id","name"],"values":[[%q,%q]]}}`, policy, name)
	}))
	defer server.Close()
	registry, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	channel, err := registry.Build(t.Context(), Neo4jEvidence,
		Config{Endpoint: server.URL, Database: "knowledge", Username: "reader", Password: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	client := channel.(*neo4j)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	type result struct {
		entry cachedDictionary
		err   error
	}
	oldDone := make(chan result, 1)
	go func() { entry, err := client.dictionary(ctx, space, library, 2, 10); oldDone <- result{entry, err} }()
	select {
	case <-oldLoadStarted:
	case <-ctx.Done():
		t.Fatal("旧词典加载未到达受控等待点")
	}
	newEntry, err := client.dictionary(ctx, space, library, 2, 10)
	if err != nil || newEntry.generation != 8 || !slices.Equal(newEntry.dictionary.Match("新代次实体", 8), []string{policy}) {
		t.Fatalf("新代次词典未先完成：generation=%d err=%v", newEntry.generation, err)
	}
	close(releaseOldLoad)
	select {
	case old := <-oldDone:
		if old.err != nil || old.entry.generation != 7 || !slices.Equal(old.entry.dictionary.Match("旧代次实体", 8), []string{policy}) {
			t.Fatalf("旧查询未获得自身快照：generation=%d err=%v", old.entry.generation, old.err)
		}
	case <-ctx.Done():
		t.Fatal("旧代次请求未收敛")
	}

	// 2. 再查当前代次必须命中新缓存，不能被迟到旧结果覆盖或触发第三次加载。
	current, err := client.dictionary(ctx, space, library, 2, 10)
	if err != nil || current.generation != 8 || !slices.Equal(current.dictionary.Match("新代次实体", 8), []string{policy}) || nameCalls.Load() != 2 {
		t.Fatalf("迟到旧词典覆盖了新代次缓存：generation=%d loads=%d err=%v", current.generation, nameCalls.Load(), err)
	}
}
