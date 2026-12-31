package router

import (
	"github.com/186526/new-api/controller"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func registerDecision(group *gin.RouterGroup, path string, format types.RelayFormat, playground bool) {
	route := group.Group(path)
	if playground {
		route.Use(middleware.PlaygroundGroupMiddleware())
	}
	route.Use(middleware.SystemOneBodyLimit(), middleware.DecisionEntry(string(format)), middleware.GatewayHook())
	if !playground {
		route.Use(middleware.ModelRequestRateLimit())
	}
	route.POST("", func(c *gin.Context) {
		if playground {
			controller.PlaygroundRelay(c, format)
			return
		}
		controller.Relay(c, format)
	})
}
