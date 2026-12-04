package healthcheck

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/hibiken/asynq"
)

const (
	statusOK        = "ok"                    // 依赖检查成功。
	statusDegraded  = "degraded"              // 依赖已配置但当前不可用或运行能力未就绪。
	statusDown      = "down"                  // API 或权威数据库不可用。
	statusUnknown   = "unknown"               // 当前部署未配置或尚无可验证探针。
	probeTimeout    = 2500 * time.Millisecond // 单项依赖探针上限。
	cacheDuration   = 10 * time.Second        // 管理端高频轮询的快照缓存时间。
	archivePageSize = 100                     // 单页最多扫描的已归档失败任务。
	archiveMaxPages = 5                       // 单次最多扫描的失败任务页数。
)

// Component 是单项运行依赖的脱敏健康状态。
type Component struct {
	Name      string `json:"name"`                 // 组件稳定标识，对应管理端健康卡片。
	Status    string `json:"status"`               // 状态为 ok、degraded、down 或 unknown。
	LatencyMS int64  `json:"latency_ms,omitempty"` // 探测耗时毫秒；未执行探测时省略。
	Version   string `json:"version,omitempty"`    // 可安全公开的版本；未知时省略。
	Message   string `json:"message,omitempty"`    // 脱敏中文状态说明；不得包含依赖错误原文。
}

// Queue 是 Asynq 队列的实时积压和近 24 小时终态失败统计。
type Queue struct {
	Name             string `json:"name"`                 // Asynq 实际队列名称。
	Pending          int    `json:"pending"`              // 等待 Worker 领取的任务数。
	Active           int    `json:"active"`               // 正在执行的任务数。
	Failed24H        int    `json:"failed_24h"`           // 最近 24 小时内进入终态归档的任务数。
	OldestPendingAge int64  `json:"oldest_pending_age_s"` // 最老待执行任务的等待秒数；无积压时为 0。
}

// Report 是供平台管理员查看的脱敏运行状态快照。
type Report struct {
	Status     string      `json:"status"`     // 总体状态为 ok、degraded 或 down。
	CheckedAt  time.Time   `json:"checked_at"` // 本次快照完成时间，使用 UTC。
	Components []Component `json:"components"` // 固定顺序的组件健康状态。
	Queues     []Queue     `json:"queues"`     // 当前部署启用的实际队列。
}

// CheckFunc 检查一个已配置依赖并可选返回安全版本字符串。
type CheckFunc func(context.Context) (string, error)

// QueueInspector 提供 Asynq 的只读队列观测能力。
type QueueInspector interface {
	// GetQueueInfo 返回队列积压快照；入参为 Asynq 队列名，出参为实时计数或错误。
	GetQueueInfo(string) (*asynq.QueueInfo, error)
	// ListArchivedTasks 返回指定页的终态归档任务；入参为队列名和分页选项，出参只用于读取失败时间。
	ListArchivedTasks(string, ...asynq.ListOption) ([]*asynq.TaskInfo, error)
}

// Dependencies 收集启动时实际装配的依赖探针和异步队列观察器。
type Dependencies struct {
	Postgres    CheckFunc      // PostgreSQL 连通性探针；未配置时为空。
	Redis       CheckFunc      // Redis 连通性探针；未配置时为空。
	ObjectStore CheckFunc      // S3/MinIO Bucket 权限探针；未配置时为空。
	OpenSearch  CheckFunc      // 已绑定 BM25 物理索引探针；未配置时为空。
	ParserLight CheckFunc      // Python 常驻解析器状态探针；未配置时为空。
	Neo4j       CheckFunc      // Neo4j 连通性探针；未配置时为空。
	ParserHeavy CheckFunc      // 独立重型解析节点探针；未配置时为空。
	WorkerReady func() bool    // Asynq Worker 启动状态；为空时报告未知。
	Inspector   QueueInspector // 队列只读观察器；为空时不返回队列数据。
	QueueNames  []string       // 当前实例实际启用的队列名。
}

// Reporter 并发运行有界依赖探针，并缓存短期队列快照以避免管理端轮询放大负载。
type Reporter struct {
	dependencies Dependencies // 当前进程真实装配的依赖。
	mu           sync.Mutex   // 串行生成快照，避免并发请求重复扫描归档任务。
	cachedAt     time.Time    // 最近一次快照的生成时间。
	cached       Report       // 最近一次完整生成的脱敏快照。
}

var componentOrder = []string{"api", "worker", "postgres", "redis", "opensearch", "neo4j", "object_storage", "parser_light", "parser_heavy"}

// NewReporter 创建运行状态收集器；不会主动连接依赖或读取用户数据。
func NewReporter(dependencies Dependencies) *Reporter {
	return &Reporter{dependencies: dependencies}
}

// Snapshot 并发探测当前装配的依赖并返回脱敏状态；取消时仍返回已获得的部分结果。
func (r *Reporter) Snapshot(ctx context.Context) Report {
	// 1. 使用短期互斥和缓存合并并发刷新，避免 15 秒轮询导致重复扫描队列归档记录。
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.cachedAt.IsZero() && time.Since(r.cachedAt) < cacheDuration {
		return cloneReport(r.cached)
	}

	// 2. 并发检查固定组件；每项使用独立超时，任一可选依赖失败不阻断其他状态返回。
	started := time.Now()
	checks := map[string]CheckFunc{
		"postgres":       r.dependencies.Postgres,
		"redis":          r.dependencies.Redis,
		"opensearch":     r.dependencies.OpenSearch,
		"neo4j":          r.dependencies.Neo4j,
		"object_storage": r.dependencies.ObjectStore,
		"parser_light":   r.dependencies.ParserLight,
		"parser_heavy":   r.dependencies.ParserHeavy,
	}
	components := make([]Component, len(componentOrder))
	var wg sync.WaitGroup
	for index := 2; index < len(componentOrder); index++ {
		name := componentOrder[index]
		index, name := index, name
		wg.Add(1)
		go func() {
			defer wg.Done()
			component := r.checkComponent(ctx, name, checks[name])
			if name == "postgres" && component.Status == statusDegraded {
				component.Status = statusDown
			}
			components[index] = component
		}()
	}
	if r.dependencies.WorkerReady == nil {
		components[1] = Component{Name: "worker", Status: statusUnknown, Message: "未接入 Worker 就绪状态探针"}
	} else if r.dependencies.WorkerReady() {
		components[1] = Component{Name: "worker", Status: statusOK, Message: "异步 Worker 已启动"}
	} else {
		components[1] = Component{Name: "worker", Status: statusDegraded, Message: "异步 Worker 尚未就绪"}
	}
	components[0] = Component{Name: "api", Status: statusOK, Message: "API 正常响应"}

	// 3. 读取实际队列的积压和滚动 24 小时失败数；队列错误只返回脱敏状态，不泄露任务内容。
	queues, queueIssue := r.queueSnapshot(ctx)
	wg.Wait()
	components[0].LatencyMS = time.Since(started).Milliseconds()
	if queueIssue {
		components[1].Status = statusDegraded
		components[1].Message = "部分队列状态无法完整读取或失败统计达到上限"
	}
	status := overallStatus(components)
	report := Report{Status: status, CheckedAt: time.Now().UTC(), Components: components, Queues: queues}
	r.cached, r.cachedAt = report, time.Now()
	return cloneReport(report)
}

// checkComponent 对单项依赖执行限时探测，并把异常归一化为稳定中文状态。
func (r *Reporter) checkComponent(parent context.Context, name string, check CheckFunc) Component {
	// 1. 没有装配探针时明确返回 unknown，不将“未配置”伪装成健康。
	if check == nil {
		return Component{Name: name, Status: statusUnknown, Message: unconfiguredMessage(name)}
	}

	// 2. 限制依赖调用时长，并只记录耗时、状态和安全版本信息。
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()
	started := time.Now()
	version, err := check(ctx)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		message := "依赖检查失败"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			message = "依赖检查超时"
		}
		return Component{Name: name, Status: statusDegraded, LatencyMS: latency, Message: message}
	}
	return Component{Name: name, Status: statusOK, LatencyMS: latency, Version: version, Message: "连接正常"}
}

// queueSnapshot 汇总配置队列的实时计数及 24 小时终态失败数。
func (r *Reporter) queueSnapshot(ctx context.Context) ([]Queue, bool) {
	// 1. 未装配队列观察器时不生成虚假的队列计数。
	if r.dependencies.Inspector == nil || len(r.dependencies.QueueNames) == 0 {
		return []Queue{}, false
	}

	// 2. 并发读取各队列并保留配置顺序；失败会在 Worker 状态中显示为降级。
	queues := make([]Queue, len(r.dependencies.QueueNames))
	issues := make([]bool, len(r.dependencies.QueueNames))
	var wg sync.WaitGroup
	for index, name := range r.dependencies.QueueNames {
		index, name := index, name
		wg.Add(1)
		go func() {
			defer wg.Done()
			queues[index], issues[index] = r.readQueue(ctx, name)
		}()
	}
	wg.Wait()
	for _, issue := range issues {
		if issue {
			return queues, true
		}
	}
	return queues, false
}

// readQueue 读取一条队列的即时积压与近 24 小时归档失败任务数。
func (r *Reporter) readQueue(ctx context.Context, name string) (Queue, bool) {
	result := Queue{Name: name}
	// 1. 获取待处理计数和最老任务延迟；不存在的空队列按零积压处理。
	info, err := r.dependencies.Inspector.GetQueueInfo(name)
	if errors.Is(err, asynq.ErrQueueNotFound) {
		return result, false
	}
	if err != nil || info == nil {
		return result, true
	}
	result.Pending = info.Pending
	result.Active = info.Active
	if info.Latency > 0 {
		result.OldestPendingAge = int64(info.Latency / time.Second)
	}

	// 2. 归档任务按最近失败时间倒序读取，遇到 24 小时以前的数据即结束。
	cutoff := time.Now().Add(-24 * time.Hour)
	for page := 1; page <= archiveMaxPages; page++ {
		if ctx.Err() != nil {
			return result, true
		}
		tasks, listErr := r.dependencies.Inspector.ListArchivedTasks(name, asynq.PageSize(archivePageSize), asynq.Page(page))
		if errors.Is(listErr, asynq.ErrQueueNotFound) {
			return result, false
		}
		if listErr != nil {
			return result, true
		}
		for _, task := range tasks {
			if task != nil && task.LastFailedAt.After(cutoff) {
				result.Failed24H++
				continue
			}
			return result, false
		}
		if len(tasks) < archivePageSize {
			return result, false
		}
	}

	// 3. 达到安全扫描上限时保留已知下界，并通过 Worker 降级状态提示统计不完整。
	return result, true
}

// overallStatus 按必需依赖和可选能力缺失情况计算总体运行状态。
func overallStatus(components []Component) string {
	// 1. API 或权威数据库不可用时标记整体 down；其他异常标记 degraded。
	degraded := false
	for _, component := range components {
		if component.Name == "api" || component.Name == "postgres" {
			if component.Status == statusDown || (component.Name == "postgres" && component.Status != statusOK) {
				return statusDown
			}
		}
		if component.Status != statusOK {
			degraded = true
		}
	}
	if degraded {
		return statusDegraded
	}
	return statusOK
}

// unconfiguredMessage 返回固定中文未配置说明，不暴露部署凭证或连接信息。
func unconfiguredMessage(name string) string {
	// 1. 为后续图谱和独立重型解析保留明确的未配置状态。
	switch name {
	case "opensearch":
		return "未配置关键词检索索引"
	case "neo4j":
		return "未配置知识图谱服务"
	case "parser_heavy":
		return "未配置独立重型解析节点"
	default:
		return "该组件尚未配置"
	}
}

// cloneReport 复制切片字段，避免调用方修改缓存中的共享快照。
func cloneReport(report Report) Report {
	// 1. 报告仅包含值类型数据，复制两个切片即可隔离缓存状态。
	report.Components = append([]Component(nil), report.Components...)
	report.Queues = append([]Queue(nil), report.Queues...)
	return report
}
