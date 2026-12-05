package httpapi_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"myai-knowledge/internal/healthcheck"
)

// TestHealthMetricsUsePersistedBoundedSamples 验证 PostgreSQL 统计窗口、延迟分桶和无样本处理。
func TestHealthMetricsUsePersistedBoundedSamples(t *testing.T) {
	// 1. Use the isolated PostgreSQL fixture and create two terminal parsing attempts.
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "运行指标统计", false)
	_, _, completed := f.prepare(t, kb, "成功解析", &f.owner, 1)
	_, _, failed := f.prepare(t, kb, "失败解析", &f.owner, 1)
	f.exec(t, `UPDATE knowledge_document_attempts SET status='failed',finished_at=now()-interval '23 hours'
		WHERE id=?`, failed)
	f.exec(t, `UPDATE knowledge_document_attempts SET finished_at=now()-interval '23 hours'
		WHERE id=?`, completed)

	// 2. Record twenty real latency samples in the current UTC minute; rank 19 is in the 10ms bucket.
	samples := make([]time.Duration, 0, 20)
	for i := 0; i < 19; i++ {
		samples = append(samples, 10*time.Millisecond)
	}
	samples = append(samples, 100*time.Millisecond)
	if err := f.store.RecordSearchLatencies(f.ctx, samples); err != nil {
		t.Fatal(err)
	}
	// 2.1 Exclude the in-progress minute by placing these synthetic test aggregates in a completed minute.
	f.exec(t, `UPDATE knowledge_search_latency_minutes SET minute_at=date_bin(interval '1 minute',now(),timestamptz 'epoch')-interval '2 minutes'`)
	now := time.Now().UTC()
	spaceID := f.space[strings.LastIndex(f.space, "/")+1:]
	var actorID string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_accounts WHERE email='publication-owner@example.test'`).Row().Scan(&actorID); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO knowledge_governance_audit(actor_id,space_id,action,request_id,created_at)
		VALUES(?,?, 'mcp.tool_call', gen_random_uuid(), ?)`, actorID, spaceID, now.Add(-time.Minute))

	// 3. Read persisted aggregates and verify success rate, bucketed P95, and MCP call count.
	metrics, err := f.store.HealthMetrics(f.ctx, now, true)
	if err != nil {
		t.Fatal(err)
	}
	if metrics.IngestSuccessRate == nil || *metrics.IngestSuccessRate != 0.5 ||
		metrics.SearchP95MS == nil || *metrics.SearchP95MS != 10 ||
		metrics.MCPCalls == nil || *metrics.MCPCalls != 1 {
		t.Fatalf("已持久化指标不符合统计窗口或分位数：%+v", metrics)
	}
	if metrics, err = f.store.HealthMetrics(f.ctx, now, false); err != nil {
		t.Fatal(err)
	} else if metrics.MCPCalls != nil {
		t.Fatalf("未装配 MCP 时不应展示调用计数：%+v", metrics)
	}

	// 4. An empty deployment returns absent metrics rather than synthetic zero values.
	empty := newPublicationFixture(t)
	emptyAt := time.Now().UTC()
	metrics, err = empty.store.HealthMetrics(empty.ctx, emptyAt, true)
	if err != nil {
		t.Fatal(err)
	}
	if metrics.IngestSuccessRate != nil || metrics.SearchP95MS != nil || metrics.MCPCalls == nil || *metrics.MCPCalls != 0 {
		t.Fatalf("无样本指标应省略而 MCP 已装配时应返回真实零值：%+v", metrics)
	}

	// 5. Confirm the call accepts and respects its request context.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.store.HealthMetrics(cancelled, now, true); err == nil {
		t.Fatal("取消的数据库读取上下文未被尊重")
	}
}

// TestHealthMetricsReporterReturnsPersistedValues 验证健康快照返回已读取指标且缓存副本互相隔离。
func TestHealthMetricsReporterReturnsPersistedValues(t *testing.T) {
	want := 42.0
	reporter := healthcheck.NewReporter(healthcheck.Dependencies{
		Metrics: func(context.Context, time.Time) (healthcheck.Metrics, error) {
			return healthcheck.Metrics{IngestSuccessRate: &want}, nil
		},
	})
	report := reporter.Snapshot(context.Background())
	if report.Metrics.IngestSuccessRate == nil || *report.Metrics.IngestSuccessRate != want {
		t.Fatalf("快照未保留已读取指标：%+v", report.Metrics)
	}
	*report.Metrics.IngestSuccessRate = 0
	if next := reporter.Snapshot(context.Background()); next.Metrics.IngestSuccessRate == nil || *next.Metrics.IngestSuccessRate != want {
		t.Fatal("调用方修改快照影响了缓存指标")
	}
}
