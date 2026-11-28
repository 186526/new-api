package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/mcp"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

func SetMCPRouter(router *gin.Engine) {
	group := router.Group("/mcp", middleware.RouteTag("relay"), requireMCPOrigin, middleware.SystemPerformanceCheck(), middleware.TokenAuth())
	handler := controller.MCPHandler{Execute: mcp.ExecuteTool}
	group.POST("", middleware.ModelRequestRateLimit(), handler.Handle)
	group.GET("", mcpNotAllowed)
}

// requireMCPOrigin keeps a browser page on another host from driving the
// endpoint (DNS rebinding). An Origin that names this server, or the address an
// admin configured for it, passes; anything else is refused. Clients that send
// no Origin — command-line Harnesses — pass, because they cannot be rebound.
func requireMCPOrigin(c *gin.Context) {
	origins := c.Request.Header.Values("Origin")
	if len(origins) == 0 {
		return
	}
	if len(origins) == 1 {
		origin, originErr := common.NormalizeOrigin(origins[0])
		if originErr == nil && (origin == mcpRequestOrigin(c) || origin == mcpServerOrigin()) {
			return
		}
	}
	c.AbortWithStatus(http.StatusForbidden)
}

func mcpRequestOrigin(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	origin, err := common.NormalizeOrigin(scheme + "://" + c.Request.Host)
	if err != nil {
		return ""
	}
	return origin
}

func mcpServerOrigin() string {
	origin, err := common.NormalizeOrigin(system_setting.ServerAddress)
	if err != nil {
		return ""
	}
	return origin
}

func mcpNotAllowed(c *gin.Context) {
	c.Header("Allow", http.MethodPost)
	c.Status(http.StatusMethodNotAllowed)
}
