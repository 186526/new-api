package router

import (
	"net/http"
	"testing"

	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/plugins"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVendorAPIQueryDoesNotClaimHostNamespace(t *testing.T) {
	plugin := compileRouterPlugin(t, "apiworker", "1.0.0", `[
    {method:"GET",path:"/api/v1/tasks/:task_id",type:"query"},
    {method:"GET",path:"/api/not-registered/:task_id",type:"query"},
    {method:"POST",path:"/api/v3/submit",type:"submit"},
    {method:"POST",path:"/api/common/v3/get_result",type:"dynamic"}
    ]`)
	outer := newOuterPluginTestEngine()
	outer.GET("/api/v1/tasks/:id", func(ctx *gin.Context) { ctx.String(http.StatusOK, "host") })
	registry := jsplugin.NewRegistry()
	require.NoError(t, registry.ReplaceOverrides([]*jsplugin.LoadedPlugin{plugin}))
	handlers := testPluginRouteHandlers(func(ctx *gin.Context, _ *jsplugin.RoutingGeneration, binding jsplugin.RouteBinding) {
		ctx.String(http.StatusOK, binding.Plugin.Meta.Key)
	})
	builder := newPluginGenerationBuilder(outer.Routes(), nil, handlers)
	require.NoError(t, registry.SetGenerationPreparer(builder.prepare))
	require.Empty(t, registry.RoutingErrors())
	require.Len(t, registry.Generation().SkippedRoutes(), 4)
	outer.NoRoute((&pluginRouteDispatcher{registry: registry}).dispatch)
	require.Equal(t, "host", performPluginRequest(outer, "GET", "/api/v1/tasks/job").Body.String())
	require.Equal(t, http.StatusNotFound, performPluginRequest(outer, "GET", "/api/not-registered/job").Code)
	require.Equal(t, http.StatusNotFound, performPluginRequest(outer, "POST", "/api/v3/submit").Code)
	require.Equal(t, "apiworker", performPluginRequest(outer, "POST", "/apiworker/api/v3/submit").Body.String())
	require.Equal(t, http.StatusNotFound, performPluginRequest(outer, "POST", "/api/common/v3/get_result").Code)
	require.Equal(t, "apiworker", performPluginRequest(outer, "POST", "/apiworker/api/common/v3/get_result").Body.String())
	require.Equal(t, "apiworker", performPluginRequest(outer, "GET", "/apiworker/api/v1/tasks/job").Body.String())
}

func TestSharedRoutingRebuildsInstalledFactoryPlugins(t *testing.T) {
	registry := jsplugin.NewLegacyRegistry()
	installed := jsplugin.DefaultRegistry.Snapshot().Factory
	require.NotEmpty(t, installed)
	for _, meta := range installed {
		source, err := plugins.Source(meta.Key)
		require.NoError(t, err)
		_, err = registry.RegisterFactory(source, jsplugin.Options{Key: meta.Key})
		require.NoError(t, err)
	}
	before := registry.Generation()
	require.NoError(t, registry.EnableSharedRouting())
	require.False(t, before.SharedRouting())
	builder := newPluginGenerationBuilder(nil, nil, productionPluginRouteHandlers)
	require.NoError(t, registry.SetGenerationPreparer(builder.prepare))
	require.Empty(t, registry.RoutingErrors())
	require.Len(t, registry.Generation().Plugins(), len(installed))
}

func TestSharedQueryKeepsSingleSiblingParameters(t *testing.T) {
	alpha := compileRouterPlugin(t, "alpha", "1.0.0", `[
        {method:"GET",path:"/jobs/:task_id",type:"query"},
        {method:"GET",path:"/jobs/:task_id/content",type:"query"}
    ]`)
	beta := compileRouterPlugin(t, "beta", "1.0.0", `[
        {method:"GET",path:"/jobs/:id",type:"query",taskIdParam:"id"}
    ]`)
	handlers := testPluginRouteHandlers(func(ctx *gin.Context, _ *jsplugin.RoutingGeneration, binding jsplugin.RouteBinding) {
		ctx.String(http.StatusOK, ctx.Param(binding.Route.TaskIDParam))
	})
	outer, registry := newPluginRouterTest(t, []*jsplugin.LoadedPlugin{alpha, beta}, handlers)
	require.Empty(t, registry.RoutingErrors())
	outer.NoRoute((&pluginRouteDispatcher{registry: registry}).dispatch)
	require.Equal(t, "job", performPluginRequest(outer, "GET", "/jobs/job/content").Body.String())
}
