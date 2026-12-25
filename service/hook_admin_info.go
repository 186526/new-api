package service

import "github.com/gin-gonic/gin"

// hookAdminInfoKey is where the gateway Hook middleware records the entries it
// adds to other.admin_info. The service package reads it by name because the
// middleware imports this package for billing, so the two cannot import each
// other.
const hookAdminInfoKey = "gateway_hook_admin_info"

// hookAdminInfo answers the Hook's administrator-log entries.
func hookAdminInfo(c *gin.Context) map[string]any {
	entries, found := c.Get(hookAdminInfoKey)
	if !found {
		return nil
	}
	current, _ := entries.(map[string]any)
	return current
}
