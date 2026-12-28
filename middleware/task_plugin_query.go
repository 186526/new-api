package middleware

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/dto"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/model"
	pluginruntime "github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

type TaskPluginArtifacts func(context.Context, *pluginruntime.LoadedPlugin, *model.Task) (map[string]any, error)

type taskQuery struct {
	ids      []string
	multiple bool
}

func queryPlatforms(pinned pluginruntime.PinnedRoute) []constant.TaskPlatform {
	if len(pinned.Candidates) < 2 {
		return taskPluginLegacyPlatforms(pinned.Plugin.Meta)
	}
	var platforms []constant.TaskPlatform
	for _, binding := range pinned.Candidates {
		platforms = append(platforms, taskPluginLegacyPlatforms(binding.Plugin.Meta)...)
	}
	return platforms
}

// A plugin prefix selects a renderer, but cannot establish ownership of
// a historical numeric platform now shared by multiple plugins.
func ambiguousQueryPlatform(generation *pluginruntime.RoutingGeneration, platform constant.TaskPlatform) bool {
	channelType, err := strconv.Atoi(string(platform))
	if err != nil {
		return false
	}
	plugins := generation.PluginsByChannelType(channelType)
	if len(plugins) == 0 {
		return false
	}
	named, found := generation.Get(string(platform))
	return len(plugins) > 1 || found && named != plugins[0]
}

func bindSharedQuery(c *gin.Context, pinned *pluginruntime.PinnedRoute, request *pluginruntime.RouteRequestContext, tasks []*model.Task) bool {
	if len(tasks) != 1 {
		return false
	}
	var owner pluginruntime.RouteBinding
	for _, candidate := range pinned.Candidates {
		if !slices.Contains(taskPluginLegacyPlatforms(candidate.Plugin.Meta), tasks[0].Platform) {
			continue
		}
		if owner.Plugin != nil {
			return false
		}
		owner = candidate
	}
	if owner.Plugin == nil {
		return false
	}
	pinned.Plugin, pinned.Route = owner.Plugin, owner.Route
	pinned.Candidates = nil
	request.Params = pluginruntime.RouteParams(c.Params, owner.Route)
	c.Set(pluginruntime.ContextKeyPinnedRoute, *pinned)
	c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Generation: pinned.Generation, Plugin: owner.Plugin})
	c.Set(pluginruntime.ContextKeyRouteRequest, *request)
	return true
}

func queryGeneration(pinned pluginruntime.PinnedRoute) uint64 {
	if pinned.Generation != nil {
		return pinned.Generation.Number
	}
	return 0
}

func (project TaskPluginArtifacts) render(
	c *gin.Context,
	pinned pluginruntime.PinnedRoute,
	requestContext pluginruntime.RouteRequestContext,
	query taskQuery,
) {
	generation := queryGeneration(pinned)
	tasksByID := query.lookup(c, &pinned, &requestContext, generation)
	if c.IsAborted() {
		return
	}
	views := query.views(c, tasksByID, pinned.Plugin.Meta.Key, generation)
	if c.IsAborted() {
		return
	}
	var rendererInput any = views
	if !query.multiple {
		rendererInput = views[0]
	}
	encoded, err := common.Marshal(rendererInput)
	if err != nil {
		abortTaskPluginRouteError(c, http.StatusInternalServerError)
		return
	}
	arguments := requestContext.JSValue()
	if project != nil && !query.multiple && pinned.Route.TaskIDInQuery() {
		artifacts, err := project(c.Request.Context(), pinned.Plugin, tasksByID[query.ids[0]])
		if err != nil {
			abortTaskPluginRouteError(c, http.StatusInternalServerError)
			return
		}
		if len(artifacts) > 0 {
			arguments["artifacts"] = artifacts
		}
	}
	query.write(c, pinned, arguments, encoded)
}

func (query taskQuery) lookup(c *gin.Context, pinned *pluginruntime.PinnedRoute, requestContext *pluginruntime.RouteRequestContext, generation uint64) map[string]*model.Task {
	taskIDs, multiple := query.ids, query.multiple
	logger.LogDebug(
		c,
		"task_plugin subsystem=query event=lookup_start generation=%d candidates=%d requested=%d multiple=%t",
		generation,
		max(1, len(pinned.Candidates)),
		len(taskIDs),
		multiple,
	)
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	platforms := queryPlatforms(*pinned)
	tasks, err := model.GetByTaskIdsForPlatforms(userID, platforms, taskIDs)
	if err != nil {
		logger.LogDebug(
			c,
			"task_plugin subsystem=query event=lookup_failed generation=%d plugin=%q reason=database_error requested=%d",
			generation,
			pinned.Plugin.Meta.Key,
			len(taskIDs),
		)
		abortTaskPluginRouteError(c, http.StatusInternalServerError)
		return nil
	}
	logger.LogDebug(
		c,
		"task_plugin subsystem=query event=lookup_complete generation=%d plugin=%q requested=%d found=%d",
		generation,
		pinned.Plugin.Meta.Key,
		len(taskIDs),
		len(tasks),
	)
	tasksByID := make(map[string]*model.Task, len(tasks))
	for _, task := range tasks {
		if tasksByID[task.TaskID] != nil || ambiguousQueryPlatform(pinned.Generation, task.Platform) {
			abortTaskPluginRouteError(c, http.StatusNotFound)
			return nil
		}
		tasksByID[task.TaskID] = task
	}
	if len(pinned.Candidates) > 1 && !bindSharedQuery(c, pinned, requestContext, tasks) {
		abortTaskPluginRouteError(c, http.StatusNotFound)
		return nil
	}
	return tasksByID
}

func (query taskQuery) views(c *gin.Context, tasksByID map[string]*model.Task, pluginKey string, generation uint64) []dto.TaskView {
	views := make([]dto.TaskView, 0, len(query.ids))
	for _, taskID := range query.ids {
		task := tasksByID[taskID]
		if task == nil || !task.ResultRetrievable() {
			logger.LogDebug(
				c,
				"task_plugin subsystem=query event=lookup_failed generation=%d plugin=%q reason=task_not_found requested=%d found=%d",
				generation,
				pluginKey,
				len(query.ids),
				len(tasksByID),
			)
			abortTaskPluginRouteError(c, http.StatusNotFound)
			return nil
		}
		view, viewErr := service.BuildTaskPluginView(task)
		if viewErr != nil {
			abortTaskPluginRouteError(c, http.StatusInternalServerError)
			return nil
		}
		views = append(views, view)
	}

	return views
}

func (query taskQuery) write(c *gin.Context, pinned pluginruntime.PinnedRoute, arguments map[string]any, encoded []byte) {
	generation := queryGeneration(pinned)
	renderer := pinned.Route.Render
	renderStarted := time.Now()
	result, err := pinned.Plugin.Engine.CallPath(c.Request.Context(), "native", []string{renderer}, arguments, pluginruntime.RawJSON(encoded))
	if err != nil {
		if !query.multiple && pinned.Route.TaskIDInQuery() && taskPluginHookDetail(err) == "artifact_not_found" {
			abortTaskPluginRouteError(c, http.StatusNotFound)
			return
		}
		logger.LogDebug(
			c,
			"task_plugin subsystem=query event=render_failed generation=%d plugin=%q renderer=%q reason=hook_failed elapsed_ms=%d",
			generation,
			pinned.Plugin.Meta.Key,
			renderer,
			time.Since(renderStarted).Milliseconds(),
		)
		abortTaskPluginRouteError(c, http.StatusInternalServerError)
		return
	}
	logger.LogDebug(
		c,
		"task_plugin subsystem=query event=render_complete generation=%d plugin=%q renderer=%q task_count=%d elapsed_ms=%d",
		generation,
		pinned.Plugin.Meta.Key,
		renderer,
		len(query.ids),
		time.Since(renderStarted).Milliseconds(),
	)
	c.Abort()
	c.JSON(http.StatusOK, result)
}
