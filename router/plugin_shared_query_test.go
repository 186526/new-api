package router

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func sharedQueryPlugin(t *testing.T, key, param string) *jsplugin.LoadedPlugin {
	t.Helper()
	routes := fmt.Sprintf(`[
		{method:"GET", path:"/media/jobs/:%s", type:"query", taskIdParam:%q},
		{method:"GET", path:"/media/status", type:"query", taskIdParam:"task_id"}
	]`, param, param)
	source := routerPluginSource(key, "1.0.0", routes)
	source = strings.Replace(source, "apiVersion: 1,", "apiVersion: 1, channelTypes: [26],", 1)
	source = strings.Replace(source, "export const native = {", fmt.Sprintf(`export const native = {error: function() {return {errorRenderer:%q};},`, key), 1)
	render := fmt.Sprintf(`return {plugin:%q, id:ctx.params[%q] || ctx.query.task_id[0]};`, key, param)
	plugin, err := jsplugin.CompilePlugin(strings.Replace(source, "return task;", render, 1), jsplugin.Options{})
	require.NoError(t, err)
	return plugin
}

func setupSharedQueryTasks(t *testing.T) {
	t.Helper()
	previousDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB = previousDB
		require.NoError(t, sqlDB.Close())
	})
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	require.NoError(t, db.Create(&[]model.Task{
		{UserId: 15, Platform: "alpha", TaskID: "first"},
		{UserId: 15, Platform: "beta", TaskID: "second"},
		{UserId: 16, Platform: "alpha", TaskID: "second"},
		{UserId: 16, Platform: "beta", TaskID: "foreign"},
		{UserId: 15, Platform: "alpha", TaskID: "duplicate"},
		{UserId: 15, Platform: "beta", TaskID: "duplicate"},
		{UserId: 15, Platform: "unknown", TaskID: "unrelated"},
		{UserId: 15, Platform: "26", TaskID: "legacy"},
		{UserId: 15, Platform: "beta", TaskID: "discarded", PrivateData: model.TaskPrivateData{ResultDiscarded: true}},
	}).Error)
}

func TestPluginSharedQuerySelectsTaskOwner(t *testing.T) {
	setupSharedQueryTasks(t)
	plugins := []*jsplugin.LoadedPlugin{sharedQueryPlugin(t, "beta", "id"), sharedQueryPlugin(t, "alpha", "task_id")}
	outer, registry := newPluginRouterTest(t, plugins, func(generation *jsplugin.RoutingGeneration, binding jsplugin.RouteBinding) []gin.HandlerFunc {
		handlers := productionPluginRouteHandlers(generation, binding)
		handlers[1] = func(ctx *gin.Context) { common.SetContextKey(ctx, constant.ContextKeyUserId, 15) }
		return handlers
	})
	require.Empty(t, registry.RoutingErrors())
	outer.NoRoute((&pluginRouteDispatcher{registry: registry}).dispatch)
	for _, test := range []struct {
		path, plugin, taskID string
	}{
		{"/media/jobs/first", "alpha", "first"},
		{"/media/jobs/second", "beta", "second"},
		{"/media/status?task_id=second", "beta", "second"},
		{"/alpha/media/jobs/duplicate", "alpha", "duplicate"},
		{"/beta/media/jobs/duplicate", "beta", "duplicate"},
	} {
		response := performPluginRequest(outer, http.MethodGet, test.path)
		require.Equal(t, http.StatusOK, response.Code, test.path)
		require.JSONEq(t, fmt.Sprintf(`{"plugin":%q,"id":%q}`, test.plugin, test.taskID), response.Body.String())
	}
	for _, path := range []string{
		"/alpha/media/jobs/legacy", "/beta/media/jobs/legacy",
		"/media/jobs/legacy", "/media/jobs/discarded", "/media/jobs/foreign", "/media/jobs/duplicate", "/media/jobs/unrelated", "/media/jobs/missing",
		"/alpha/media/jobs/second", "/beta/media/jobs/first", "/media/status?task_id=duplicate",
	} {
		response := performPluginRequest(outer, http.MethodGet, path)
		require.Equal(t, http.StatusNotFound, response.Code, path)
		if path == "/media/jobs/foreign" || path == "/media/jobs/duplicate" || path == "/media/jobs/missing" {
			require.NotContains(t, response.Body.String(), "errorRenderer", path)
		}
		if path == "/media/jobs/discarded" {
			require.JSONEq(t, `{"errorRenderer":"beta"}`, response.Body.String())
		}
	}
}
