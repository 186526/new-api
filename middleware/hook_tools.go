package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/setting/user_hook"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type HookToolExecutor func(*gin.Context, string, json.RawMessage) (json.RawMessage, error)

var gatewayTool HookToolExecutor

// RegisterHookTools is set once by the router. The MCP executor itself uses
// the distributor and cannot be imported by this package.
func RegisterHookTools(execute HookToolExecutor) { gatewayTool = execute }

func hookToolAllowed(user bool, policy user_hook.Setting, name string) bool {
	switch name {
	case "search":
		return !user || policy.AllowSearch
	case "fetch":
		return !user || policy.AllowFetch
	case "safeguard":
		return !user || policy.AllowSafeguard
	}
	return false
}

func requestHookContext(c *gin.Context, item hookScope, body []byte) (context.Context, context.CancelFunc) {
	budget := max(hookCallTimeout, hookjs.ScopeTimeout(item.scope))
	if item.user {
		budget = hookjs.UserCallBudget
	}
	policy := user_hook.Get()
	if gatewayTool == nil || c.Request.Method != http.MethodPost || (c.Request.URL.Path == "/mcp" && gjson.GetBytes(body, "method").String() != "tools/call") || (item.user && !policy.AllowSearch && !policy.AllowFetch && !policy.AllowSafeguard) {
		return context.WithTimeout(c.Request.Context(), budget)
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), budget+hookjs.MaxToolTime)
	execute := func(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
		if !hookToolAllowed(item.user, policy, name) {
			return nil, errors.New("tool access disabled")
		}
		child := c.Copy()
		child.Request = c.Request.Clone(ctx)
		child.Set(hookRunningKey, true)
		return gatewayTool(child, name, arguments)
	}
	return hookjs.WithTools(ctx, execute), cancel
}
