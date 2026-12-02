package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/ingest"
)

type parserStrategyResponse struct {
	ID          string `json:"id"`           // 解析策略稳定标识。
	DisplayName string `json:"display_name"` // 管理端显示名称。
	Available   bool   `json:"available"`    // 当前服务是否已装配该策略。
	Status      string `json:"status"`       // ready 或 unconfigured。
}

type parserSettingsResponse struct {
	ActiveMode      string                   `json:"active_mode"`      // 新建 Attempt 使用的策略。
	SettingsVersion int64                    `json:"settings_version"` // 管理员切换用的乐观并发版本。
	UpdatedAt       time.Time                `json:"updated_at"`       // 配置最近修改时间。
	AvailableModes  []parserStrategyResponse `json:"available_modes"`  // 可选策略状态。
}

type parserSwitchRequest struct {
	StrategyID      string `json:"strategy_id"`      // 目标解析策略 ID。
	ExpectedVersion int64  `json:"expected_version"` // 读取页面时的配置版本。
}

type parserTestRequest struct {
	StrategyID string `json:"strategy_id"` // 要测试的策略 ID。
}

// registerParser 注册仅限平台管理员的解析服务配置接口。
func (h *handler) registerParser(api *gin.RouterGroup) {
	httpserverRead(api, "/admin/parser", h.getParser)
	api.PUT("/admin/parser", h.switchParser)
	api.POST("/admin/parser/test", h.testParser)
}

// getParser 返回当前策略和可用实现，不返回 OpenSandbox 地址、镜像或 API Key。
func (h *handler) getParser(c *gin.Context) {
	if !h.requirePlatformAdmin(c) {
		return
	}
	view, err := h.parser.View(c.Request.Context())
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, parserSettingsDTO(view))
}

// switchParser 按 expected_version 原子切换解析策略，正在执行的 Attempt 不受影响。
func (h *handler) switchParser(c *gin.Context) {
	identity, ok := h.platformAdmin(c)
	if !ok {
		return
	}
	var in parserSwitchRequest
	if !h.decode(c.Writer, c.Request, &in) || in.ExpectedVersion < 1 || in.StrategyID == "" {
		h.fail(c.Writer, c.Request, governance.ErrValidation)
		return
	}
	view, err := h.parser.Switch(c.Request.Context(), in.ExpectedVersion, in.StrategyID, identity.User.ID)
	if errors.Is(err, ingest.ErrParserStrategyConflict) {
		err = governance.ErrConflict
	}
	if errors.Is(err, ingest.ErrParserStrategyUnavailable) {
		err = governance.ErrValidation
	}
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	h.logger.Info("解析策略已切换", "event", "parser.strategy_switched", "request_id", requestID(c.Request), "strategy_id", view.Settings.ActiveStrategyID, "settings_version", view.Settings.Version)
	writeJSON(c.Writer, http.StatusOK, parserSettingsDTO(view))
}

// testParser 使用合成文档检查指定解析依赖，失败时不改变当前激活策略。
func (h *handler) testParser(c *gin.Context) {
	if !h.requirePlatformAdmin(c) {
		return
	}
	var in parserTestRequest
	if !h.decode(c.Writer, c.Request, &in) || in.StrategyID == "" {
		h.fail(c.Writer, c.Request, governance.ErrValidation)
		return
	}
	if err := h.parser.Test(c.Request.Context(), in.StrategyID); err != nil {
		if errors.Is(err, ingest.ErrParserStrategyUnavailable) {
			h.fail(c.Writer, c.Request, governance.ErrValidation)
			return
		}
		h.fail(c.Writer, c.Request, governance.ErrConflict)
		return
	}
	writeJSON(c.Writer, http.StatusOK, map[string]any{"ok": true, "strategy_id": in.StrategyID})
}

func (h *handler) requirePlatformAdmin(c *gin.Context) bool {
	_, ok := h.platformAdmin(c)
	return ok
}

func (h *handler) platformAdmin(c *gin.Context) (governance.Identity, bool) {
	identity, err := h.service.Identity(c.Request.Context(), cookieSecret(c.Request))
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return governance.Identity{}, false
	}
	if identity.User.Role != governance.PlatformAdmin {
		h.fail(c.Writer, c.Request, governance.ErrForbidden)
		return governance.Identity{}, false
	}
	return identity, true
}

func parserSettingsDTO(view ingest.ParserControlView) parserSettingsResponse {
	modes := make([]parserStrategyResponse, 0, len(view.Strategies))
	for _, mode := range view.Strategies {
		modes = append(modes, parserStrategyResponse{ID: mode.ID, DisplayName: mode.DisplayName, Available: mode.Available, Status: mode.Status})
	}
	return parserSettingsResponse{ActiveMode: view.Settings.ActiveStrategyID, SettingsVersion: view.Settings.Version, UpdatedAt: view.Settings.UpdatedAt.UTC(), AvailableModes: modes}
}
