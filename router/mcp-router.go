package router

import (
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/controller"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/service/mcp"
	"github.com/186526/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

func init() { middleware.RegisterHookTools(mcp.ExecuteHookTool) }

func SetMCPRouter(router *gin.Engine) {
	trusted, _, err := common.ResolveTrustedProxies(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		trusted = nil
	}
	group := router.Group("/mcp", middleware.RouteTag("relay"), mcpProxies(trusted).requireMCPOrigin, middleware.SystemPerformanceCheck(), middleware.TokenAuth())
	handler := controller.MCPHandler{Execute: mcp.ExecuteTool}
	group.POST("", middleware.GatewayHook(), middleware.ModelRequestRateLimit(), handler.Handle)
	group.GET("", mcpNotAllowed)
}

type mcpProxies []string

// requireMCPOrigin keeps a browser page on another host from driving the
// endpoint (DNS rebinding). An Origin that names this server, or the address an
// admin configured for it, passes; anything else is refused. Clients that send
// no Origin — command-line Harnesses — pass, because they cannot be rebound.
func (proxies mcpProxies) requireMCPOrigin(c *gin.Context) {
	origins := c.Request.Header.Values("Origin")
	if len(origins) == 0 {
		return
	}
	if len(origins) == 1 {
		origin, originErr := common.NormalizeOrigin(origins[0])
		if originErr == nil && (origin == proxies.requestOrigin(c) || origin == mcpServerOrigin()) {
			return
		}
	}
	c.AbortWithStatus(http.StatusForbidden)
}

// Only the immediate trusted peer may report the original scheme.
func (proxies mcpProxies) requestOrigin(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	forwarded := c.Request.Header.Values("X-Forwarded-Proto")
	if len(forwarded) > 0 && common.IsIpInCIDRList(net.ParseIP(c.RemoteIP()), proxies) {
		scheme = strings.ToLower(strings.TrimSpace(forwarded[0]))
		if len(forwarded) != 1 || (scheme != "http" && scheme != "https") {
			return ""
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
