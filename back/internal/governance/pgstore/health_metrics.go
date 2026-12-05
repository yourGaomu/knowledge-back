package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"time"

	"myai-knowledge/internal/healthcheck"
)

const latencyOverflow = 120001

var errLatencyBatch = errors.New("检索统计批次超出上限")

var latencyBuckets = []int{1, 5, 10, 25, 50, 75, 100, 150, 200, 250, 350, 500, 750, 1000, 1500, 2000,
	3000, 5000, 7500, 10000, 15000, 30000, 60000, 120000, latencyOverflow}

// RecordSearchLatency 接收一次成功检索的服务端耗时，原子累加数据库当前分钟的聚合计数。
func (s Store) RecordSearchLatency(ctx context.Context, elapsed time.Duration) error {
	return s.RecordSearchLatencies(ctx, []time.Duration{elapsed})
}

// RecordSearchLatencies 接收至多 4096 个成功检索耗时，按固定延迟桶批量写入当前分钟摘要。
func (s Store) RecordSearchLatencies(ctx context.Context, elapsed []time.Duration) error {
	if len(elapsed) == 0 {
		return nil
	}
	if len(elapsed) > 4096 {
		return errLatencyBatch
	}
	// 1. 将最多 4096 个样本映射到固定桶，合并同桶计数后只发送一个 SQL 请求。
	counts := make(map[int]int64, len(latencyBuckets))
	for _, value := range elapsed {
		millis := int(min(latencyOverflow, max(1, value.Microseconds()/1000)))
		if millis < latencyOverflow && value > time.Duration(millis)*time.Millisecond {
			millis++
		}
		index, _ := slices.BinarySearch(latencyBuckets, millis)
		counts[latencyBuckets[index]]++
	}
	type bucketCount struct {
		Upper   int   `json:"upper_ms"`
		Samples int64 `json:"samples"`
	}
	rows := make([]bucketCount, 0, len(counts))
	for upper, samples := range counts {
		rows = append(rows, bucketCount{Upper: upper, Samples: samples})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Upper < rows[j].Upper })
	encoded, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	// 2. 按数据库时间批量 UPSERT；槽位轮转时覆盖旧计数，并拒绝迟到的旧分钟。
	return s.DB.WithContext(ctx).Exec(`WITH instant AS (
		SELECT date_bin(interval '1 minute',statement_timestamp(),timestamptz 'epoch') AS minute_at
	), batch AS (
		SELECT upper_ms,samples FROM jsonb_to_recordset(?::jsonb) AS x(upper_ms int,samples bigint)
	)
	INSERT INTO knowledge_search_latency_minutes(slot,upper_ms,minute_at,samples)
	SELECT (extract(epoch FROM minute_at)::bigint / 60) % 120, batch.upper_ms, minute_at, batch.samples FROM instant CROSS JOIN batch
	ON CONFLICT (slot,upper_ms) DO UPDATE SET minute_at=excluded.minute_at,
		samples=CASE WHEN knowledge_search_latency_minutes.minute_at=excluded.minute_at
			THEN knowledge_search_latency_minutes.samples+excluded.samples ELSE excluded.samples END
	WHERE knowledge_search_latency_minutes.minute_at<=excluded.minute_at`, string(encoded)).Error
}

// HealthMetrics 接收统计时刻和 MCP 装配状态，返回已提交的终态、调用审计及检索延迟聚合。
func (s Store) HealthMetrics(ctx context.Context, at time.Time, mcpEnabled bool) (healthcheck.Metrics, error) {
	// 1. 解析按尝试终态、MCP 按已持久化工具调用统计，统一使用左闭右开的时间范围。
	at = at.UTC()
	boundary := at.Truncate(time.Minute)
	var done, attempts int64
	var calls, latency sql.NullInt64
	err := s.DB.WithContext(ctx).Raw(`WITH ingest AS (
		SELECT count(*) FILTER (WHERE status='completed') AS done,count(*) AS attempts
		FROM knowledge_document_attempts WHERE status IN ('completed','failed') AND finished_at>=? AND finished_at<?
	), buckets AS (
		SELECT upper_ms,sum(samples) AS samples FROM knowledge_search_latency_minutes
		WHERE minute_at>=? AND minute_at<? GROUP BY upper_ms
	), cumulative AS (
		SELECT upper_ms,sum(samples) OVER (ORDER BY upper_ms) AS covered,sum(samples) OVER () AS total FROM buckets
	)
	SELECT ingest.done,ingest.attempts,
		CASE WHEN ? THEN (
			SELECT count(*) FROM knowledge_governance_audit WHERE action='mcp.tool_call' AND created_at>=? AND created_at<?
		) END,
		(SELECT min(upper_ms) FROM cumulative WHERE covered>=ceil(total*0.95))
	FROM ingest`, at.Add(-24*time.Hour), at, boundary.Add(-time.Hour), boundary, mcpEnabled, at.Add(-time.Hour), at).
		Row().Scan(&done, &attempts, &calls, &latency)
	if err != nil {
		return healthcheck.Metrics{}, err
	}
	// 2. 只返回有依据的值。真实零值保留；没有解析或检索样本时省略对应指标。
	var summary healthcheck.Metrics
	if attempts > 0 {
		value := float64(done) / float64(attempts)
		summary.IngestSuccessRate = &value
	}
	if calls.Valid {
		summary.MCPCalls = &calls.Int64
	}
	if latency.Valid && latency.Int64 != latencyOverflow {
		summary.SearchP95MS = &latency.Int64
	}
	return summary, nil
}
