package httpserver

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type requestKey struct{}

var configureMode sync.Once

// New 创建共享 Gin 路由器。logger 来自日志工厂，用于记录脱敏的请求异常。
func New(logger *slog.Logger) *gin.Engine {
	// 1. 禁用默认日志、代理头信任和路径重定向，防止框架输出敏感请求或跳过边界。
	configureMode.Do(func() { gin.SetMode(gin.ReleaseMode) })
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	router.RedirectTrailingSlash = false
	// 2. 为路由和未命中请求统一生成服务端关联 ID，并在最外层收敛异常。
	router.Use(func(c *gin.Context) {
		id := uuid.NewString()
		c.Header("X-Request-ID", id)
		c.Header("Cache-Control", "no-store")
		c.Request.Pattern = c.FullPath()
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), requestKey{}, id))
		defer func() {
			if cause := recover(); cause != nil {
				logger.Error("HTTP 请求处理异常", "event", "http.request_panic", "request_id", id,
					"route_pattern", c.FullPath(), "cause_type", fmt.Sprintf("%T", cause))
				c.Abort()
				if !c.Writer.Written() {
					c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{
						"code": "internal", "message": "服务暂时不可用，请稍后重试", "request_id": id,
					}})
				}
			}
		}()
		c.Next()
	})
	return router
}

// RequestID 从请求上下文返回服务端生成的关联 ID；非 HTTP 上下文返回空字符串。
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestKey{}).(string)
	return id
}

// Within 判断 path 是否属于 prefix 或其子路由，避免将相似前缀纳入同组鉴权。
func Within(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// Read 为 path 注册 GET 与 HEAD，保持现有只读接口的请求方法范围。
func Read(routes gin.IRoutes, path string, handler gin.HandlerFunc) {
	routes.GET(path, handler)
	routes.HEAD(path, handler)
}
