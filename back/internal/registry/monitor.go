package registry

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
)

// ErrLimited 表示当前工厂已用完进程内并发或速率预算，未执行本次操作。
var ErrLimited = errors.New("扩展工厂调用超出限额")

// Outcome 是固定的观测分类；禁止把错误原文当标签。
type Outcome uint8

const (
	OK Outcome = iota
	Invalid
	Denied
	Timeout
	Canceled
	Limited
	Failed
	outcomeCount
)

// Counts 是某项固定操作的进程内累计量。
type Counts struct {
	OK       uint64 // 成功次数。
	Invalid  uint64 // 配置、输入或结果契约不成立。
	Denied   uint64 // 授权拒绝次数。
	Timeout  uint64 // 超时次数。
	Canceled uint64 // 取消次数。
	Limited  uint64 // 配额拒绝或依赖限流次数。
	Failed   uint64 // 其他失败次数。
	Millis   uint64 // 总耗时，精度为毫秒。
}

// Report 以固定能力和 ID 归集正常调用与健康检查，内容不含请求或端点信息。
type Report struct {
	ID         string // 工厂注册标识。
	Capability string // 注册的单一能力。
	Calls      Stats  // 单进程累计状态。
}

type Stats struct {
	Work     Counts // 实际操作，包含被限流的尝试。
	Health   Counts // 健康检查，不与业务成功率混算。
	InFlight int    // 当前正在执行的业务和检查总数。
}

type counters struct {
	n     [outcomeCount]atomic.Uint64 // 固定错误分类计数。
	nanos atomic.Uint64               // 累计操作耗时。
}

// Monitor 被同一 Registry 条目的全部实例共享，不持有请求内容或租户标识。
type Monitor struct {
	limits Limits        // 注册后不变的运行阈值。
	rate   *rate.Limiter // 不等待的速率限制器，可为空。
	slots  chan struct{} // 不等待的并发控制，可为空。
	work   counters      // 正常调用计数。
	health counters      // 健康检查计数。
}

func newMonitor(l Limits) *Monitor {
	m := &Monitor{limits: l}
	if l.PerSecond != 0 {
		m.rate = rate.NewLimiter(rate.Limit(l.PerSecond), l.Burst)
	}
	if l.MaxInFlight != 0 {
		m.slots = make(chan struct{}, l.MaxInFlight)
	}
	return m
}

// Run 在有界上下文执行一次业务操作或健康检查，返回值只在成功时有效。
// classify 仅补充本适配器的领域错误；取消、超时及限流统一处理。
func Run[T any](ctx context.Context, m *Monitor, health bool, classify func(error) Outcome, call func(context.Context) (T, error)) (result T, err error) {
	start := time.Now()
	defer func() { m.record(health, category(err, classify), start) }()
	// 1. 拒绝已取消或超预算的请求，不排队，也不调用依赖。
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if m.slots != nil {
		select {
		case m.slots <- struct{}{}:
			defer func() { <-m.slots }()
		default:
			return result, ErrLimited
		}
	}
	if m.rate != nil && !m.rate.Allow() {
		return result, ErrLimited
	}
	if m.limits.Timeout != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.limits.Timeout)
		defer cancel()
	}
	// 2. 依赖即使忽略取消并返回结果，也不能把超期结果交给业务方。
	value, err := call(ctx)
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err != nil {
		return result, err
	}
	return value, nil
}

// Observe 供无上下文的已限输入本地策略记录一次调用，不应用远程限流。
func (m *Monitor) Observe(outcome Outcome, started time.Time) { m.record(false, outcome, started) }

func (m *Monitor) record(health bool, outcome Outcome, started time.Time) {
	if outcome >= outcomeCount {
		outcome = Failed
	}
	c := &m.work
	if health {
		c = &m.health
	}
	c.n[outcome].Add(1)
	c.nanos.Add(uint64(time.Since(started)))
}

func category(err error, classify func(error) Outcome) Outcome {
	switch {
	case err == nil:
		return OK
	case errors.Is(err, ErrLimited):
		return Limited
	case errors.Is(err, context.DeadlineExceeded):
		return Timeout
	case errors.Is(err, context.Canceled):
		return Canceled
	case classify != nil:
		if outcome := classify(err); outcome > OK && outcome < outcomeCount {
			return outcome
		}
	}
	return Failed
}

// Snapshot 读取计数和耗时，不读取调用参数；并发中的快照允许短暂不一致。
func (m *Monitor) Snapshot() Stats {
	return Stats{Work: m.work.snapshot(), Health: m.health.snapshot(), InFlight: len(m.slots)}
}

func (c *counters) snapshot() Counts {
	return Counts{OK: c.n[OK].Load(), Invalid: c.n[Invalid].Load(), Denied: c.n[Denied].Load(), Timeout: c.n[Timeout].Load(),
		Canceled: c.n[Canceled].Load(), Limited: c.n[Limited].Load(), Failed: c.n[Failed].Load(), Millis: c.nanos.Load() / uint64(time.Millisecond)}
}
