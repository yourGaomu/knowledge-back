package ingest

import (
	"context"
	"errors"
	"time"
)

const (
	// ParserStrategyGRPCV1 表示复用常驻 Python gRPC 服务的解析策略。
	ParserStrategyGRPCV1 = "grpc_v1"
	// ParserStrategyOpenSandboxV1 表示每个任务创建一次隔离沙盒的解析策略。
	ParserStrategyOpenSandboxV1 = "opensandbox_v1"
)

var (
	// ErrParserStrategyUnavailable 表示策略没有完成部署或当前不可用。
	ErrParserStrategyUnavailable = errors.New("parser_strategy_unavailable")
	// ErrParserStrategyConflict 表示管理员更新时使用了过期配置版本。
	ErrParserStrategyConflict = errors.New("parser_strategy_version_conflict")
)

// ParserStrategy 描述一个可在管理端展示的解析策略，不包含连接地址和密钥。
type ParserStrategy struct {
	ID          string `json:"id"`           // 策略稳定标识。
	DisplayName string `json:"display_name"` // 管理端显示名称。
	Available   bool   `json:"available"`    // 当前进程是否已经装配该策略。
	Status      string `json:"status"`       // ready 或 unconfigured。
}

// ParserSettings 是 PostgreSQL 中保存的当前解析策略配置快照。
type ParserSettings struct {
	ActiveStrategyID string    `json:"active_strategy_id"`   // 新建 Attempt 使用的策略标识。
	Version          int64     `json:"version"`              // 乐观并发版本号。
	UpdatedBy        string    `json:"updated_by,omitempty"` // 最近修改配置的账号 UUID。
	UpdatedAt        time.Time `json:"updated_at"`           // 最近修改时间。
}

// ParserSettingsStore 保存当前解析策略；实现位于 PostgreSQL 适配器。
type ParserSettingsStore interface {
	// ParserSettings 读取当前权威配置，不返回任何外部服务密钥。
	ParserSettings(context.Context) (ParserSettings, error)
	// SetParserSettings 按 expectedVersion 原子切换策略并递增版本号。
	SetParserSettings(context.Context, int64, string, string) (ParserSettings, error)
}

// ParserProbe 为策略提供轻量连通性检查；没有实现时由 Router 执行合成文档解析。
type ParserProbe interface {
	// Check 只验证解析依赖可用，不发送用户文档或业务数据。
	Check(context.Context) error
}

// ParserResolver 按持久化 Attempt 中的策略快照解析原件。
type ParserResolver interface {
	// Resolve 按策略 ID 返回固定实现，未知或不可用策略不得隐式回退。
	Resolve(context.Context, string) (Parser, error)
	// Strategies 返回可供管理端展示的策略状态。
	Strategies() []ParserStrategy
	// Check 检查指定策略的连通性。
	Check(context.Context, string) error
}
