package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"myai-knowledge/internal/governance/pgstore"
)

// TestSearchLatencyObserverIsBoundedAndNonBlocking 验证统计队列满载时不阻塞业务请求。
func TestSearchLatencyObserverIsBoundedAndNonBlocking(t *testing.T) {
	// 1. 构建不会启动消费者的固定容量采集器，模拟持久化 Worker 暂停。
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	recorder := newSearchLatencyRecorder(pgstore.Store{}, logger)
	started := time.Now()

	// 2. 持续投递超出队列容量的合成耗时，不应访问数据库或阻塞。
	for range searchMetricQueueSize + 256 {
		recorder.Observe(context.Background(), 12*time.Millisecond)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("指标观察阻塞过久：%s", elapsed)
	}
	if len(recorder.samples) != searchMetricQueueSize || recorder.dropped.Load() != 256 {
		t.Fatalf("队列长度或丢弃计数不符：queue=%d dropped=%d", len(recorder.samples), recorder.dropped.Load())
	}
}
