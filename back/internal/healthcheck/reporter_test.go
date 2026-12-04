package healthcheck

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hibiken/asynq"
)

type inspectorFixture struct {
	queueInfo *asynq.QueueInfo
	tasks     []*asynq.TaskInfo
	queueErr  error
	listErr   error
	pages     int
}

func (f *inspectorFixture) GetQueueInfo(string) (*asynq.QueueInfo, error) {
	return f.queueInfo, f.queueErr
}

func (f *inspectorFixture) ListArchivedTasks(string, ...asynq.ListOption) ([]*asynq.TaskInfo, error) {
	f.pages++
	return f.tasks, f.listErr
}

func TestSnapshotReportsConfiguredAndMissingDependencies(t *testing.T) {
	// 1. 仅给当前部署真实装配可用探针，其余计划能力应明确返回 unknown。
	reporter := NewReporter(Dependencies{
		Postgres:    func(context.Context) (string, error) { return "", nil },
		Redis:       func(context.Context) (string, error) { return "", nil },
		WorkerReady: func() bool { return true },
	})
	report := reporter.Snapshot(context.Background())

	// 2. 核心检查均为真时，缺少的 OpenSearch、图谱及重型解析仍使总体状态降级。
	if report.Status != statusDegraded || len(report.Components) != len(componentOrder) {
		t.Fatalf("总体状态或组件数量错误：%+v", report)
	}
	if report.Components[0].Name != "api" || report.Components[0].Status != statusOK ||
		report.Components[1].Name != "worker" || report.Components[1].Status != statusOK {
		t.Fatalf("API/Worker 状态错误：%+v", report.Components[:2])
	}
	for index, name := range componentOrder {
		if report.Components[index].Name != name {
			t.Fatalf("组件顺序错误：第 %d 项为 %q，期望 %q", index, report.Components[index].Name, name)
		}
	}
	if report.Components[5].Status != statusUnknown || report.Components[5].Message != "未配置知识图谱服务" {
		t.Fatalf("未配置图谱状态错误：%+v", report.Components[5])
	}
}

func TestSnapshotMarksPostgresFailureAsDownAndHidesCause(t *testing.T) {
	// 1. 模拟数据库返回包含敏感连接信息的内部错误。
	reporter := NewReporter(Dependencies{
		Postgres: func(context.Context) (string, error) {
			return "", errors.New("postgres://secret-user:secret-password@db")
		},
	})
	report := reporter.Snapshot(context.Background())

	// 2. 总体状态因权威库失败标记 down，但响应只返回固定脱敏文案。
	if report.Status != statusDown {
		t.Fatalf("数据库不可用时总体状态 = %q，期望 down", report.Status)
	}
	component := report.Components[2]
	if component.Status != statusDown || component.Message != "依赖检查失败" {
		t.Fatalf("数据库探针泄露或状态错误：%+v", component)
	}
}

func TestQueueSnapshotCountsRollingArchivedFailures(t *testing.T) {
	// 1. 构造实时积压和近期/过期的终态任务，确保统计使用最近 24 小时窗口。
	inspector := &inspectorFixture{
		queueInfo: &asynq.QueueInfo{Pending: 3, Active: 2, Latency: 17 * time.Second},
		tasks: []*asynq.TaskInfo{
			{LastFailedAt: time.Now().Add(-time.Hour)},
			{LastFailedAt: time.Now().Add(-23 * time.Hour)},
			{LastFailedAt: time.Now().Add(-25 * time.Hour)},
		},
	}
	reporter := NewReporter(Dependencies{Inspector: inspector, QueueNames: []string{"knowledge-documents"}})

	// 2. 返回准确失败数和队列延迟；同一缓存周期内再次读取不得重扫归档任务。
	report := reporter.Snapshot(context.Background())
	if len(report.Queues) != 1 {
		t.Fatalf("队列数量 = %d，期望 1", len(report.Queues))
	}
	got := report.Queues[0]
	if got.Name != "knowledge-documents" || got.Pending != 3 || got.Active != 2 || got.Failed24H != 2 || got.OldestPendingAge != 17 {
		t.Fatalf("队列报告错误：%+v", got)
	}
	if inspector.pages != 1 {
		t.Fatalf("归档读取次数 = %d，期望 1", inspector.pages)
	}
	reporter.Snapshot(context.Background())
	if inspector.pages != 1 {
		t.Fatalf("缓存命中后重复扫描归档：%d", inspector.pages)
	}
}

func TestQueueSnapshotMarksIncompleteInspection(t *testing.T) {
	// 1. 模拟 Redis 队列观察失败，不向调用方或日志外泄底层错误。
	inspector := &inspectorFixture{queueErr: errors.New("redis://secret-password@cache")}
	reporter := NewReporter(Dependencies{Inspector: inspector, QueueNames: []string{"knowledge-documents"}})

	// 2. 队列数据保持安全零值并将 Worker 标记降级。
	report := reporter.Snapshot(context.Background())
	if report.Components[1].Status != statusDegraded || report.Components[1].Message != "部分队列状态无法完整读取或失败统计达到上限" {
		t.Fatalf("队列错误未被安全标记：%+v", report.Components[1])
	}
	if len(report.Queues) != 1 || report.Queues[0].Pending != 0 {
		t.Fatalf("队列错误时的安全响应错误：%+v", report.Queues)
	}
}
