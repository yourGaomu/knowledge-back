package ingest

import "context"

// ParserControlView 是管理员接口使用的脱敏解析服务视图。
type ParserControlView struct {
	Settings   ParserSettings   `json:"settings"`   // 当前 PostgreSQL 配置。
	Strategies []ParserStrategy `json:"strategies"` // 已注册策略及其可用状态。
}

// ParserController 组合策略路由和 PostgreSQL 配置，提供切换与测试用例。
type ParserController struct {
	store  ParserSettingsStore // 权威配置存储。
	router ParserResolver      // 解析策略路由器。
}

// NewParserController 创建解析策略控制器。
func NewParserController(store ParserSettingsStore, router ParserResolver) (*ParserController, error) {
	if store == nil || router == nil {
		return nil, ErrParserStrategyUnavailable
	}
	return &ParserController{store: store, router: router}, nil
}

// View 返回当前策略和可用策略，不暴露 OpenSandbox 地址、API Key 或镜像细节。
func (c *ParserController) View(ctx context.Context) (ParserControlView, error) {
	settings, err := c.store.ParserSettings(ctx)
	if err != nil {
		return ParserControlView{}, err
	}
	return ParserControlView{Settings: settings, Strategies: c.router.Strategies()}, nil
}

// Switch 按数据库版本原子切换策略；不可用策略和过期版本均直接失败。
func (c *ParserController) Switch(ctx context.Context, expectedVersion int64, strategyID, actorID string) (ParserControlView, error) {
	if expectedVersion < 1 || strategyID == "" {
		return ParserControlView{}, ErrParserStrategyUnavailable
	}
	if _, err := c.router.Resolve(ctx, strategyID); err != nil {
		return ParserControlView{}, err
	}
	settings, err := c.store.SetParserSettings(ctx, expectedVersion, strategyID, actorID)
	if err != nil {
		return ParserControlView{}, err
	}
	return ParserControlView{Settings: settings, Strategies: c.router.Strategies()}, nil
}

// Test 执行指定策略的合成文档检查，不读取对象存储中的用户原件。
func (c *ParserController) Test(ctx context.Context, strategyID string) error {
	return c.router.Check(ctx, strategyID)
}
