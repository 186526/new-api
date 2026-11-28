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

func requireMCPOrigin(c *gin.Context) {
	origins := c.Request.Header.Values("Origin")
	if len(origins) == 0 {
		return
	}
	if len(origins) == 1 {
		origin, originErr := common.NormalizeOrigin(origins[0])
		serverOrigin, serverErr := common.NormalizeOrigin(system_setting.ServerAddress)
		if originErr == nil && serverErr == nil && origin == serverOrigin {
			return
		}
	}
	c.AbortWithStatus(http.StatusForbidden)
}

func mcpNotAllowed(c *gin.Context) {
	c.Header("Allow", http.MethodPost)
	c.Status(http.StatusMethodNotAllowed)
}
