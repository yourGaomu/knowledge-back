package httpapi

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/healthcheck"
)

// HealthReporter 读取当前进程已装配依赖的脱敏健康状态。
type HealthReporter interface {
	// Snapshot 接收请求上下文；返回总体状态、组件、实际队列及 UTC 检测时间。
	Snapshot(context.Context) healthcheck.Report
}

// adminHealth 无请求参数；平台管理员可读取真实依赖健康状态及队列积压摘要。
func (h *handler) adminHealth(c *gin.Context) {
	// 1. 健康详情仅限平台管理员查看，普通空间成员不能探测服务端依赖拓扑。
	if !h.requirePlatformAdmin(c) {
		return
	}

	// 2. 返回收集器的脱敏快照；异常只写稳定状态和请求关联号，不记录依赖错误原文。
	report := h.health.Snapshot(c.Request.Context())
	h.logHealthState(report, requestID(c.Request))
	writeJSON(c.Writer, http.StatusOK, report)
}

// logHealthState 仅在脱敏组件状态变化时记录日志，避免定时轮询重复告警。
func (h *handler) logHealthState(report healthcheck.Report, requestID string) {
	// 1. 使用固定组件名和状态生成签名，不将依赖错误、连接信息或凭证写入日志。
	signature := report.Status
	for _, component := range report.Components {
		signature += "|" + component.Name + ":" + component.Status
	}

	// 2. 并发请求中只允许状态变化的首个请求写入日志。
	h.healthMu.Lock()
	if signature == h.healthState {
		h.healthMu.Unlock()
		return
	}
	previous := h.healthState
	h.healthState = signature
	h.healthMu.Unlock()

	// 3. 状态恢复时记信息日志，其余非正常状态记一次告警。
	if report.Status == "ok" {
		if previous != "" {
			h.logger.Info("平台依赖状态已恢复", "event", "health.recovered", "request_id", requestID)
		}
		return
	}
	h.logger.Warn("平台健康检查发现组件异常", "event", "health.degraded", "request_id", requestID, "status", report.Status)
}
