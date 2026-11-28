package registry

import (
	"slices"
	"time"
)

type HealthMode string

const (
	LocalReady      HealthMode = "validated_construction" // 本地实现构造成功后可用，不调用外部依赖。
	DependencyProbe HealthMode = "read_only_probe"        // 对已绑定的依赖执行不含业务正文的只读检查。
	PolicyPreflight HealthMode = "policy_preflight"       // 只复核授权及目的地；不保证供应商可用。
)

// Field 描述受信工厂配置的结构，只声明约束而不包含任何实际取值。
type Field struct {
	Name     string // 配置字段名；用点表示嵌套字段。
	Type     string // 类型：string、integer、duration、reference 或 object。
	Required bool   // 构造此实现时是否必需；条件必需写在 Rule。
	Secret   bool   // 是否为敏感配置，调用方不得回显。
	Rule     string // 由构造器执行的取值范围、格式或依赖条件。
}

// Limits 是单进程内共享的保护阈值，不替代租户配额或供应商额度。
type Limits struct {
	Timeout     time.Duration // 一次有上下文的操作上限；0 表示本地同步策略。
	MaxInFlight int           // 最大并发；0 表示由外层任务或输入预算约束。
	PerSecond   int           // 每秒恢复令牌数，0 表示不做时间限流。
	Burst       int           // 令牌桶容量，启用时间限流时必需。
	InputBudget string        // 契约实施的批量、候选或文本上限。
}

// Spec 是稳定工厂契约；运行错误按 Outcome 中有限的类别统计。
type Spec struct {
	ID         string     // 由 Registry 从注册标识填入。
	Version    int        // 本地协议或算法契约版本。
	Capability string     // 单一受信能力标识。
	Fields     []Field    // 类型化配置结构；空表示无可调参数。
	Health     HealthMode // 此工厂就绪检查的实际语义。
	Limits     Limits     // 生效的进程保护和输入预算。
}

func (s Spec) valid() bool {
	l := s.Limits
	if s.ID != "" || s.Version < 1 || !validID.MatchString(s.Capability) || l.Timeout < 0 || l.MaxInFlight < 0 || l.PerSecond < 0 || l.Burst < 0 ||
		(l.PerSecond == 0) != (l.Burst == 0) || l.InputBudget == "" ||
		(s.Health != LocalReady && s.Health != DependencyProbe && s.Health != PolicyPreflight) ||
		(s.Health != LocalReady && (l.Timeout <= 0 || l.MaxInFlight < 1 || l.PerSecond < 1)) {
		return false
	}
	names := make(map[string]bool, len(s.Fields))
	for _, f := range s.Fields {
		if f.Name == "" || f.Rule == "" || names[f.Name] {
			return false
		}
		switch f.Type {
		case "string", "integer", "duration", "reference", "object":
		default:
			return false
		}
		names[f.Name] = true
	}
	return true
}

func (s Spec) copy() Spec {
	s.Fields = slices.Clone(s.Fields)
	return s
}
