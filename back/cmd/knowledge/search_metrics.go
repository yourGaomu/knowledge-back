package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
	"myai-knowledge/internal/governance/pgstore"
)

const (
	searchMetricQueueSize = 2048 // 成功检索耗时的有界进程内缓冲。
	searchMetricBatchSize = 512  // 单次批量提交的最大样本数。
)

// searchLatencyRecorder 以有界队列批量持久化成功检索耗时，避免在请求路径写数据库。
type searchLatencyRecorder struct {
	store    pgstore.Store      // 权威 PostgreSQL 摘要存储。
	logger   *slog.Logger       // 统一脱敏日志工厂输出。
	samples  chan time.Duration // 成功检索的服务端耗时，不含查询和身份。
	dropped  atomic.Uint64      // 队列满时丢弃的样本数，仅用于脱敏运维提示。
	warnings *rate.Limiter      // 错误和过载状态的日志限频器。
}

// newSearchLatencyRecorder 创建固定容量的检索统计采集器。
func newSearchLatencyRecorder(store pgstore.Store, logger *slog.Logger) *searchLatencyRecorder {
	return &searchLatencyRecorder{store: store, logger: logger, samples: make(chan time.Duration, searchMetricQueueSize),
		warnings: rate.NewLimiter(rate.Every(time.Minute), 1)}
}

// Observe 非阻塞接收一次成功检索耗时；入参上下文不用于延长统计任务生命周期。
func (r *searchLatencyRecorder) Observe(_ context.Context, elapsed time.Duration) {
	// 1. 请求路径只尝试写入固定容量通道，队列满时舍弃指标而不影响检索响应。
	select {
	case r.samples <- elapsed:
	default:
		r.dropped.Add(1)
		if r.warnings.Allow() {
			r.logger.Warn("检索运行指标缓冲区已满", "event", "health.search_latency_dropped")
		}
	}
}

// Run 消费队列并批量写入 PostgreSQL；取消时有界排空剩余样本后退出。
func (r *searchLatencyRecorder) Run(ctx context.Context) {
	// 1. 使用短周期批量提交，减少数据库往返；周期性提交失败不重试旧样本。
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	batch := make([]time.Duration, 0, searchMetricBatchSize)
	flush := func(shutdown bool) {
		if len(batch) == 0 {
			return
		}
		timeout := time.Second
		if shutdown {
			timeout = 2 * time.Second
		}
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		if err := r.store.RecordSearchLatencies(writeCtx, batch); err != nil && r.warnings.Allow() {
			r.logger.Warn("检索运行指标批量写入失败", "event", "health.search_latency_write_failed", "cause_type", fmt.Sprintf("%T", err))
		}
		batch = batch[:0]
	}
	// 2. 只持有最多一批样本；退出前排空当前通道可容纳的有限剩余事件。
	for {
		select {
		case elapsed := <-r.samples:
			batch = append(batch, elapsed)
			if len(batch) == cap(batch) {
				flush(false)
			}
		case <-ticker.C:
			flush(false)
			if r.dropped.Load() > 0 && r.warnings.Allow() {
				dropped := r.dropped.Swap(0)
				if dropped > 0 {
					r.logger.Warn("检索运行指标有样本丢弃", "event", "health.search_latency_dropped_summary", "count", dropped)
				}
			}
		case <-ctx.Done():
			for {
				select {
				case elapsed := <-r.samples:
					batch = append(batch, elapsed)
					if len(batch) == cap(batch) {
						flush(true)
					}
				default:
					flush(true)
					return
				}
			}
		}
	}
}
