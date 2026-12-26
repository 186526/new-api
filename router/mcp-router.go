package router

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/mcp"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

func init() { middleware.RegisterHookTools(mcp.ExecuteHookTool) }

func SetMCPRouter(router *gin.Engine) {
	group := router.Group("/mcp", middleware.RouteTag("relay"), requireMCPOrigin, middleware.SystemPerformanceCheck(), middleware.TokenAuth())
	handler := controller.MCPHandler{Execute: mcp.ExecuteTool}
	group.POST("", middleware.GatewayHook(), middleware.ModelRequestRateLimit(), handler.Handle)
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

// mcpRequestOrigin reconstructs the origin the browser addressed. A TLS
// terminator in front of this process leaves Request.TLS nil, so the proxy's
// X-Forwarded-Proto is the only witness of the scheme the page used.
func mcpRequestOrigin(c *gin.Context) string {
	scheme := strings.ToLower(strings.TrimSpace(strings.Split(c.Request.Header.Get("X-Forwarded-Proto"), ",")[0]))
	if scheme == "" {
		scheme = "http"
		if c.Request.TLS != nil {
			scheme = "https"
		}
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
