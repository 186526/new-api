package router

import (
	"fmt"
	"strings"

	"github.com/186526/new-api/pkg/jsplugin"
)

func publicPluginBindings(plugin *jsplugin.LoadedPlugin, shared bool) []jsplugin.RouteBinding {
	bindings := jsplugin.PluginRouteBindings(plugin)
	public := bindings[:0]
	for _, binding := range bindings {
		if binding.Route.VendorAPIRoute() || binding.Pinned && !shared {
			continue
		}
		public = append(public, binding)
	}
	return public
}

func (b *pluginGenerationBuilder) validatePlugin(plugin *jsplugin.LoadedPlugin, accepted map[string]*jsplugin.LoadedPlugin, shared bool) error {
	bindings := publicPluginBindings(plugin, shared)
	for index, binding := range bindings {
		route := binding.Route
		for _, staticRoute := range b.staticRoutes {
			if routeIntersectsStaticRoute(route.Path, staticRoute.Path) {
				return fmt.Errorf("route %s %s intersects static route %s %s", route.Method, route.Path, staticRoute.Method, staticRoute.Path)
			}
		}
		for _, peer := range bindings[index+1:] {
			if route.Method != peer.Route.Method {
				continue
			}
			if routePatternsIntersect(route.Path, peer.Route.Path) {
				return fmt.Errorf("routes %s %s and %s overlap", route.Method, route.Path, peer.Route.Path)
			}
			if !routesGinCompatible(route.Path, peer.Route.Path) {
				return fmt.Errorf("routes %s %s and %s use incompatible wildcard names", route.Method, route.Path, peer.Route.Path)
			}
		}
	}
	for _, other := range accepted {
		if other.Meta.Key == plugin.Meta.Key {
			continue
		}
		if err := validatePeerBindings(bindings, publicPluginBindings(other, shared), shared); err != nil {
			return err
		}
	}
	return nil
}

func validatePeerBindings(bindings, peers []jsplugin.RouteBinding, shared bool) error {
	for _, binding := range bindings {
		for _, peer := range peers {
			if shared && binding.SharesQuery(peer) {
				continue
			}
			route, otherRoute := binding.Route, peer.Route
			if routePatternsIntersect(route.Path, otherRoute.Path) {
				return fmt.Errorf("route %s %s overlaps plugin %s route %s %s", route.Method, route.Path, peer.Plugin.Meta.Key, otherRoute.Method, otherRoute.Path)
			}
			if !shared && route.Method == otherRoute.Method && !routesGinCompatible(route.Path, otherRoute.Path) {
				return fmt.Errorf("route %s %s is structurally incompatible with plugin %s route %s", route.Method, route.Path, peer.Plugin.Meta.Key, otherRoute.Path)
			}
		}
	}
	return nil
}

type routePatternSegment struct {
	value    string
	dynamic  bool
	catchAll bool
}

func parseRoutePattern(routePath string) []routePatternSegment {
	parts := strings.Split(strings.TrimPrefix(routePath, "/"), "/")
	segments := make([]routePatternSegment, 0, len(parts))
	for _, part := range parts {
		segments = append(segments, routePatternSegment{
			value:    part,
			dynamic:  strings.HasPrefix(part, ":") || strings.HasPrefix(part, "*"),
			catchAll: strings.HasPrefix(part, "*"),
		})
	}
	return segments
}

func routePatternsIntersect(leftPath, rightPath string) bool {
	left := parseRoutePattern(leftPath)
	right := parseRoutePattern(rightPath)
	for index := 0; ; index++ {
		leftDone := index >= len(left)
		rightDone := index >= len(right)
		if leftDone || rightDone {
			return leftDone && rightDone
		}
		if left[index].catchAll || right[index].catchAll {
			return true
		}
		if !left[index].dynamic && !right[index].dynamic && left[index].value != right[index].value {
			return false
		}
		if (left[index].dynamic && right[index].value == "") || (right[index].dynamic && left[index].value == "") {
			return false
		}
	}
}

func routesGinCompatible(leftPath, rightPath string) bool {
	left := parseRoutePattern(leftPath)
	right := parseRoutePattern(rightPath)
	limit := min(len(right), len(left))
	for index := range limit {
		leftSegment := left[index]
		rightSegment := right[index]
		if !leftSegment.dynamic && !rightSegment.dynamic {
			if leftSegment.value != rightSegment.value {
				return true
			}
			continue
		}
		if leftSegment.dynamic && rightSegment.dynamic {
			if leftSegment.value != rightSegment.value {
				return false
			}
			continue
		}
		return true
	}
	return true
}

func routeIntersectsStaticRoute(pluginPath, staticPath string) bool {
	if routePatternsIntersect(pluginPath, staticPath) {
		return true
	}
	if catchAllIndex := strings.LastIndex(staticPath, "/*"); catchAllIndex >= 0 && catchAllIndex+2 < len(staticPath) {
		prefix := staticPath[:catchAllIndex]
		if routePatternsIntersect(pluginPath, prefix) || routePatternsIntersect(pluginPath, prefix+"/") {
			return true
		}
		return false
	}
	if staticPath == "/" {
		return false
	}
	alternate := strings.TrimSuffix(staticPath, "/")
	if alternate == staticPath {
		alternate += "/"
	}
	return routePatternsIntersect(pluginPath, alternate)
}
