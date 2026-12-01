package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// runtimeConfigView 返回平台管理员可见的脱敏运行配置；不返回任何凭证或内部连接串。
// 1. 先验证平台管理员身份；2. 原样返回启动期冻结的配置快照，避免请求期间读取环境变量。
func (h *handler) runtimeConfigView(c *gin.Context) {
	if !h.requirePlatformAdmin(c) {
		return
	}
	writeJSON(c.Writer, http.StatusOK, h.runtime)
}
