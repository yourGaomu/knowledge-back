package registry

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRegistryRejectsConflictsAndNeverFallsBack(t *testing.T) {
	ctx := t.Context()
	broken := errors.New("适配器配置无效")
	called := 0
	spec := Spec{Version: 1, Capability: "test", Health: LocalReady, Limits: Limits{InputBudget: "一个测试数值"}}
	ok := Entry[int, int]{ID: "valid", Spec: spec, Build: func(_ context.Context, cfg int, _ *Monitor) (int, error) { called++; return cfg * 2, nil }}
	for _, entries := range [][]Entry[int, int]{{ok, ok}, {{ID: "missing"}}, {{ID: "missing_spec", Build: ok.Build}}, {{ID: "Bad", Spec: spec, Build: ok.Build}}} {
		if _, err := New(entries...); !errors.Is(err, ErrInvalidRegistration) {
			t.Fatalf("接受了冲突或无效注册：%v", err)
		}
	}
	r, err := New(ok, Entry[int, int]{ID: "broken", Spec: spec, Build: func(context.Context, int, *Monitor) (int, error) { return 0, broken }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Build(ctx, "missing", 8); !errors.Is(err, ErrUnknownFactory) {
		t.Fatalf("未知标识未被拒绝：%v", err)
	}
	if _, err := r.Build(ctx, "broken", 8); !errors.Is(err, broken) || called != 0 {
		t.Fatalf("构造失败时发生回退：%v", err)
	}
	if n, err := r.Build(ctx, "valid", 8); err != nil || n != 16 || called != 1 {
		t.Fatalf("未使用准确构造器与配置：%v / %v", n, err)
	}
}

func TestRegistryProtectsDeclarationAndSharesLimiterAcrossInstances(t *testing.T) {
	fields := []Field{{Name: "private_key", Type: "string", Secret: true, Rule: "受控的测试引用"}}
	r, err := New(Entry[struct{}, *Monitor]{ID: "fixture", Spec: Spec{Version: 1, Capability: "test", Fields: fields, Health: DependencyProbe,
		Limits: Limits{InputBudget: "一个测试值", Timeout: time.Second, MaxInFlight: 1, PerSecond: 1, Burst: 1}},
		Build: func(_ context.Context, _ struct{}, m *Monitor) (*Monitor, error) { return m, nil }})
	if err != nil {
		t.Fatal(err)
	}
	fields[0].Name = "changed"
	r.Describe()[0].Fields[0].Secret = false
	if shown := r.Describe()[0]; shown.ID != "fixture" || shown.Fields[0].Name != "private_key" || !shown.Fields[0].Secret {
		t.Fatal("工厂描述被调用方更改")
	}
	a, err := r.Build(t.Context(), "fixture", struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.Build(t.Context(), "fixture", struct{}{})
	if err != nil || b != a || r.Instrumentation("fixture") != a {
		t.Fatal("工厂重建时未共享运行边界")
	}
	_, err = Run(t.Context(), a, false, nil, func(ctx context.Context) (int, error) {
		_, blocked := Run(ctx, b, false, nil, func(context.Context) (int, error) {
			t.Error("超并发调用进入执行")
			return 1, nil
		})
		if !errors.Is(blocked, ErrLimited) || a.Snapshot().InFlight != 1 {
			t.Errorf("未限制并发：%v", blocked)
		}
		return 1, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 使用固定的低速令牌恢复率测试超速，不依赖当前机器执行速度。
	a.rate.SetLimitAt(time.Now(), 0)
	a.rate.SetBurstAt(time.Now(), 0)
	_, err = Run(t.Context(), b, true, nil, func(context.Context) (int, error) { t.Error("超速的探针进入执行"); return 1, nil })
	stats := r.Reports()[0].Calls
	if !errors.Is(err, ErrLimited) || stats.Work.OK != 1 || stats.Work.Limited != 1 || stats.Health.Limited != 1 || stats.InFlight != 0 {
		t.Fatalf("计数未汇集或健康计数与执行混算：%+v / %v", stats, err)
	}
}

func TestMonitorDiscardsExpiredResultAndClassifiesErrors(t *testing.T) {
	m := newMonitor(Limits{Timeout: time.Millisecond})
	n, err := Run(t.Context(), m, false, nil, func(ctx context.Context) (int, error) { <-ctx.Done(); return 123, nil })
	if n != 0 || !errors.Is(err, context.DeadlineExceeded) || m.Snapshot().Work.Timeout != 1 {
		t.Fatalf("超时结果未丢弃：%d %v", n, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = Run(ctx, m, true, nil, func(context.Context) (int, error) { t.Error("取消后仍执行"); return 1, nil })
	if !errors.Is(err, context.Canceled) || m.Snapshot().Health.Canceled != 1 {
		t.Fatalf("取消未被正确分类：%v", err)
	}
}

func TestMonitorCapsSimultaneousCalls(t *testing.T) {
	const slots, calls = 4, 32
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m := newMonitor(Limits{MaxInFlight: slots})
	started := make(chan struct{}, calls)
	release := make(chan struct{})
	done := make(chan error, calls)
	for range calls {
		go func() {
			_, err := Run(ctx, m, false, nil, func(ctx context.Context) (struct{}, error) {
				started <- struct{}{}
				select {
				case <-release:
					return struct{}{}, nil
				case <-ctx.Done():
					return struct{}{}, ctx.Err()
				}
			})
			done <- err
		}()
	}
	// 1. 已获得名额的调用暂不释放，其他调用必须立即拒绝。
	for range calls - slots {
		select {
		case err := <-done:
			if !errors.Is(err, ErrLimited) {
				t.Fatalf("超出并发预算的调用未被拒绝：%v", err)
			}
		case <-ctx.Done():
			t.Fatal("超出并发预算的调用未立即返回")
		}
	}
	for range slots {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("未获得全部期望的并发名额")
		}
	}
	if got := m.Snapshot().InFlight; got != slots {
		t.Errorf("执行中的调用数 %d，不等于并发上限 %d", got, slots)
	}
	close(release)
	for range slots {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("预算内调用失败：%v", err)
			}
		case <-ctx.Done():
			t.Fatal("预算内调用没有退出")
		}
	}
	stats := m.Snapshot()
	if stats.Work.OK != slots || stats.Work.Limited != calls-slots || stats.InFlight != 0 {
		t.Errorf("并发计数或限额异常：%+v", stats)
	}
}
