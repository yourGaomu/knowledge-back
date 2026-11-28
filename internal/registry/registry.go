// Package registry 提供启动期的显式工厂注册及按稳定标识解析。
package registry

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
)

var (
	validID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)
	// ErrInvalidRegistration 表示同一注册表有无效或冲突的工厂声明。
	ErrInvalidRegistration = errors.New("扩展工厂注册无效或重复")
	// ErrUnknownFactory 表示受信配置指向未装配的实现；不得静默回退。
	ErrUnknownFactory = errors.New("未注册指定的扩展工厂")
)

// ValidID 校验运维可观测性标签，不接受任意请求字符串。
func ValidID(id string) bool { return validID.MatchString(id) }

// Entry 将稳定标识绑定到一个由启动层提供的构造器。
type Entry[C, T any] struct {
	ID    string                                        // 受信配置中的实现标识。
	Spec  Spec                                          // 可发现的能力和运行契约。
	Build func(context.Context, C, *Monitor) (T, error) // 使用配置和共享运行边界构造实例。
}

// Registry 构造后只读，可安全地从多个调用方解析已注册的工厂。
type Registry[C, T any] struct {
	entries map[string]boundEntry[C, T] // 启动后只读的工厂声明和运行边界。
}

type boundEntry[C, T any] struct {
	entry   Entry[C, T] // 已验证的注册配置。
	monitor *Monitor    // 同一注册标识共享，不因重新构造实例而重置。
}

// New 构建独立注册表；任一声明重复、无效或缺少构造器时不发布注册表。
func New[C, T any](entries ...Entry[C, T]) (*Registry[C, T], error) {
	r := &Registry[C, T]{entries: make(map[string]boundEntry[C, T], len(entries))}
	for _, entry := range entries {
		if !validID.MatchString(entry.ID) || entry.Build == nil || r.entries[entry.ID].monitor != nil || !entry.Spec.valid() {
			return nil, ErrInvalidRegistration
		}
		entry.Spec.ID = entry.ID
		entry.Spec = entry.Spec.copy()
		r.entries[entry.ID] = boundEntry[C, T]{entry: entry, monitor: newMonitor(entry.Spec.Limits)}
	}
	return r, nil
}

// Describe 返回按 ID 排序的契约副本，不包含连接配置或密钥取值。
func (r *Registry[C, T]) Describe() []Spec {
	out := make([]Spec, 0, len(r.entries))
	for _, entry := range r.entries {
		out = append(out, entry.entry.Spec.copy())
	}
	slices.SortFunc(out, func(a, b Spec) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// Reports 返回所有注册工厂的进程内计数，标签仅由声明的 ID 和能力组成。
func (r *Registry[C, T]) Reports() []Report {
	out := make([]Report, 0, len(r.entries))
	for _, spec := range r.Describe() {
		out = append(out, Report{ID: spec.ID, Capability: spec.Capability, Calls: r.entries[spec.ID].monitor.Snapshot()})
	}
	return out
}

// Instrumentation 为需在构造前绑定出站的工厂返回同一条目的运行边界。
func (r *Registry[C, T]) Instrumentation(id string) *Monitor { return r.entries[id].monitor }

// Build 按指定标识创建实例；未知标识或构造失败不尝试别的实现。
func (r *Registry[C, T]) Build(ctx context.Context, id string, cfg C) (T, error) {
	if bound, ok := r.entries[id]; ok {
		if err := ctx.Err(); err != nil {
			var zero T
			return zero, err
		}
		return bound.entry.Build(ctx, cfg, bound.monitor)
	}
	var zero T
	return zero, ErrUnknownFactory
}
