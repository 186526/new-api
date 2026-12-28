package router

import (
	"strings"

	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
)

// Shared prefixes require consistent wildcard names across Gin registrations.
// Translate each positional wildcard back before the plugin sees the request.
func restorePluginParams(route jsplugin.Route) gin.HandlerFunc {
	var names []string
	for segment := range strings.SplitSeq(route.Path, "/") {
		if strings.HasPrefix(segment, ":") || strings.HasPrefix(segment, "*") {
			names = append(names, segment[1:])
		}
	}
	return func(ctx *gin.Context) {
		for index, name := range names {
			ctx.Params[index].Key = name
		}
		ctx.Next()
	}
}

// Never register the vendor's top-level /api route in the public router.
// Only the plugin-key copy is reachable, even for unknown host API paths.
func skipVendorAPIPaths(generation *jsplugin.RoutingGeneration) *jsplugin.RoutingGeneration {
	var skipped []jsplugin.SkippedRoute
	for _, binding := range generation.Routes() {
		if binding.Route.VendorAPIRoute() {
			skipped = append(skipped, jsplugin.SkippedRoute{PluginKey: binding.Plugin.Meta.Key, Route: binding.Route, Reason: "host_route"})
		}
	}
	return generation.WithSkippedRoutes(skipped)
}
