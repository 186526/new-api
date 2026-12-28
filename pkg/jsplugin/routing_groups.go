package jsplugin

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// RouteGroup is one method and path shape of the inner router with every
// binding that serves it, in ascending key order. GinPath names each wildcard
// by its segment position (:s2, *s3), so bindings that name the same position
// differently share one registration.
type RouteGroup struct {
	Method   string
	Shape    string
	GinPath  string
	Bindings []RouteBinding
}

// SkippedRoute is a declared top-level route the gateway does not register;
// the plugin's /{key} copy still serves it. Reason is host_route or
// key_namespace.
type SkippedRoute struct {
	PluginKey string
	Route     Route
	Reason    string
}

func routeHasOwnPrefix(key, routePath string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(routePath, "/"), "/")
	return first != "" && strings.HasPrefix(key, first)
}

// PluginRouteBindings returns the addresses plugin serves: each declared route
// and, unless the route lives under the plugin's own prefix, its /{key} copy.
// A plugin that declares the copy's address itself (TypeSafe 1.2.0 declares
// /v1/systemone and /typesafe/v1/systemone) serves it by that declaration.
func PluginRouteBindings(plugin *LoadedPlugin) []RouteBinding {
	key := plugin.Meta.Key
	declared := make(map[string]struct{}, len(plugin.Meta.Routes))
	for _, route := range plugin.Meta.Routes {
		// Declared paths were validated at load.
		shape, _ := routePathShape(route.Path)
		declared[route.Method+" "+shape] = struct{}{}
	}
	bindings := make([]RouteBinding, 0, 2*len(plugin.Meta.Routes))
	for _, route := range plugin.Meta.Routes {
		if !route.VendorAPIRoute() && routeHasOwnPrefix(key, route.Path) {
			bindings = append(bindings, RouteBinding{Plugin: plugin, Route: route, OwnPrefix: true})
			continue
		}
		bindings = append(bindings, RouteBinding{Plugin: plugin, Route: route})
		pinned := route
		pinned.Path = "/" + key + route.Path
		shape, _ := routePathShape(pinned.Path)
		if _, exists := declared[route.Method+" "+shape]; !exists {
			bindings = append(bindings, RouteBinding{Plugin: plugin, Route: pinned, Pinned: true})
		}
	}
	return bindings
}

// RouteGroups returns the inner router's registrations: one per method and
// path shape, without the skipped routes.
func (g *RoutingGeneration) RouteGroups() []RouteGroup {
	if g == nil {
		return nil
	}
	skipped := make(map[string]struct{}, len(g.skipped))
	for _, route := range g.skipped {
		skipped[route.PluginKey+" "+route.Route.Method+" "+route.Route.Path] = struct{}{}
	}
	groups := make([]RouteGroup, 0, len(g.routes))
	positions := make(map[string]int, len(g.routes))
	for _, binding := range g.routes {
		if _, skip := skipped[binding.Plugin.Meta.Key+" "+binding.Route.Method+" "+binding.Route.Path]; skip {
			continue
		}
		shape, err := routePathShape(binding.Route.Path)
		if err != nil {
			continue
		}
		indexKey := binding.Route.Method + " " + shape
		position, exists := positions[indexKey]
		if !exists {
			segments := strings.Split(strings.TrimPrefix(shape, "/"), "/")
			for index, segment := range segments {
				if segment == ":" || segment == "*" {
					segments[index] = segment + "s" + strconv.Itoa(index)
				}
			}
			position = len(groups)
			positions[indexKey] = position
			groups = append(groups, RouteGroup{Method: binding.Route.Method, Shape: shape, GinPath: "/" + strings.Join(segments, "/")})
		}
		groups[position].Bindings = append(groups[position].Bindings, binding)
	}
	return groups
}

// RouteParams names the inner router's positional wildcards after the
// parameters route declares.
func RouteParams(params gin.Params, route Route) map[string]string {
	named := make(map[string]string, len(params))
	for index, segment := range strings.Split(strings.TrimPrefix(route.Path, "/"), "/") {
		name, wildcard := strings.CutPrefix(segment, ":")
		if !wildcard {
			name, wildcard = strings.CutPrefix(segment, "*")
		}
		if !wildcard {
			continue
		}
		if value, found := params.Get("s" + strconv.Itoa(index)); found {
			named[name] = value
		}
	}
	return named
}

// FactoryKey reports whether key belongs to a built-in plugin, whether or not
// an override or the disabled list replaces it in this generation.
func (g *RoutingGeneration) FactoryKey(key string) bool {
	if g == nil {
		return false
	}
	_, found := g.factoryKeys[key]
	return found
}

// SkippedRoutes returns the declared top-level routes the gateway does not
// register.
func (g *RoutingGeneration) SkippedRoutes() []SkippedRoute {
	if g == nil {
		return nil
	}
	return slices.Clone(g.skipped)
}

// WithSkippedRoutes returns a shallow immutable copy that leaves the given
// routes out of RouteGroups. Callers use it before publication.
func (g *RoutingGeneration) WithSkippedRoutes(skipped []SkippedRoute) *RoutingGeneration {
	if g == nil {
		return nil
	}
	prepared := *g
	prepared.skipped = slices.Clone(skipped)
	return &prepared
}

func (route Route) VendorAPIRoute() bool {
	if !strings.HasPrefix(route.Path, "/api/") {
		return false
	}
	if route.Method == "GET" && route.Type == RouteTypeQuery {
		return true
	}
	if route.Method != "POST" || (route.Type != RouteTypeSubmit && route.Type != RouteTypeDynamic) {
		return false
	}
	path := strings.TrimPrefix(route.Path, "/api/")
	for segment := range strings.SplitSeq(path, "/") {
		suffix, versioned := strings.CutPrefix(segment, "v")
		if !versioned {
			continue
		}
		_, err := strconv.ParseUint(suffix, 10, 16)
		if err == nil {
			return true
		}
	}
	return false
}

func (g *RoutingGeneration) indexRoutes(plugin *LoadedPlugin) error {
	for _, binding := range PluginRouteBindings(plugin) {
		route := binding.Route
		if !g.shared && binding.Pinned {
			continue
		}
		if route.VendorAPIRoute() && !g.shared {
			return fmt.Errorf("plugin route path %q intersects reserved namespace /api", route.Path)
		}
		shape, err := routePathShape(route.Path)
		if err != nil {
			return err
		}
		key := route.Method + " " + shape
		entries := g.routeIndex[key]
		if len(entries) > 0 && (!g.shared || !entries[0].SharesQuery(binding)) {
			other := entries[0]
			return fmt.Errorf("plugin %s route %s %s conflicts with plugin %s route %s", plugin.Meta.Key, route.Method, route.Path, other.Plugin.Meta.Key, other.Route.Path)
		}
		g.routeIndex[key] = append(entries, binding)
		g.routes = append(g.routes, binding)
	}
	return nil
}

// SharesQuery permits a single owner lookup only when both declarations
// identify the task by the same field or wildcard position.
func (binding RouteBinding) SharesQuery(other RouteBinding) bool {
	left, right := binding.Route, other.Route
	if binding.Pinned || other.Pinned || binding.OwnPrefix || other.OwnPrefix ||
		left.Type != RouteTypeQuery || right.Type != RouteTypeQuery || left.Method != "GET" || right.Method != "GET" {
		return false
	}
	leftShape, err := routePathShape(left.Path)
	if err != nil {
		return false
	}
	rightShape, err := routePathShape(right.Path)
	if err != nil || leftShape != rightShape {
		return false
	}
	if left.TaskIDInQuery() || right.TaskIDInQuery() {
		return left.TaskIDInQuery() && right.TaskIDInQuery() && left.TaskIDParam == right.TaskIDParam
	}
	leftIndex := slices.Index(strings.Split(left.Path, "/"), ":"+left.TaskIDParam)
	rightIndex := slices.Index(strings.Split(right.Path, "/"), ":"+right.TaskIDParam)
	return leftIndex == rightIndex
}

func (g *RoutingGeneration) SharedRouting() bool {
	return g != nil && g.shared
}
