package middleware

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/model"
	pluginruntime "github.com/186526/new-api/pkg/jsplugin"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

const contextKeyTaskPluginEndpointModel = "task_plugin_endpoint_model_request"

const contextKeyTaskPluginEndpointSelection = "task_plugin_endpoint_channel_selection"

type taskPluginEndpointSelection struct {
	Generation *pluginruntime.RoutingGeneration
	Channel    *model.Channel
	Model      string
}

var errTaskPluginUnsupportedMediaType = errors.New("unsupported task plugin media type")

const taskPluginInvalidRouteResult = "plugin returned an invalid route result"

// PrepareTaskPluginRoute resolves and executes the pinned declarative route.
// Query requests terminate here so channel distribution and billing are never
// entered; submit requests continue through the remaining route handlers.
func PrepareTaskPluginRoute() gin.HandlerFunc {
	return PrepareTaskPluginRouteWithArtifacts(nil)
}

func PrepareTaskPluginRouteWithArtifacts(project TaskPluginArtifacts) gin.HandlerFunc {
	return func(c *gin.Context) {
		pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedRoute)
		pinned, ok := pinnedValue.(pluginruntime.PinnedRoute)
		if !exists || !ok || pinned.Plugin == nil {
			abortTaskPluginRouteErrorDetail(c, http.StatusInternalServerError, "")
			return
		}
		c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{
			Generation: pinned.Generation,
			Plugin:     pinned.Plugin,
		})
		generation := uint64(0)
		if pinned.Generation != nil {
			generation = pinned.Generation.Number
		}
		logger.LogDebug(
			c,
			"task_plugin subsystem=route event=prepare_start generation=%d plugin=%q method=%q declared_type=%q",
			generation,
			pinned.Plugin.Meta.Key,
			pinned.Route.Method,
			pinned.Route.Type,
		)

		requestContext, err := buildTaskPluginRouteRequest(c)
		c.Set(pluginruntime.ContextKeyRouteRequest, requestContext)
		if err != nil {
			logger.LogWarn(
				c,
				common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=request_decode reason=invalid_request err=%q",
					generation,
					pinned.Plugin.Meta.Key,
					err.Error()),
			)
			status := invalidRequestStatus(err)
			if errors.Is(err, errTaskPluginUnsupportedMediaType) {
				status = http.StatusUnsupportedMediaType
			}
			abortTaskPluginRouteErrorDetail(c, status, err.Error())
			return
		}
		bodyObject, _ := requestContext.Body.(map[string]any)
		bodyKind, _ := bodyObject["kind"].(string)
		// Submit routes hand JSON and multipart bodies to the decoder, which
		// rejects the kinds its vendor format does not use. A route scoped to
		// models reads the model from a JSON body, so it takes JSON only.
		submitBody := bodyKind == string(pluginruntime.BodyJSON) || bodyKind == string(pluginruntime.BodyMultipart) && len(pinned.Route.Models) == 0
		if pinned.Route.Type == pluginruntime.RouteTypeQuery && bodyKind != string(pluginruntime.BodyNone) || pinned.Route.Type != pluginruntime.RouteTypeQuery && !submitBody {
			logger.LogWarn(
				c,
				common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=request_decode reason=body_kind_mismatch body_kind=%q",
					generation,
					pinned.Plugin.Meta.Key,
					bodyKind),
			)
			detail := "this route requires a JSON or multipart body"
			if len(pinned.Route.Models) > 0 {
				detail = "this route requires a JSON body"
			}
			if pinned.Route.Type == pluginruntime.RouteTypeQuery {
				detail = "unsupported request body for this operation"
			}
			abortTaskPluginRouteErrorDetail(c, http.StatusUnsupportedMediaType, detail)
			return
		}
		if pinned.Route.Type == pluginruntime.RouteTypeQuery {
			if len(pinned.Candidates) > 1 {
				requestContext.Params = pluginruntime.RouteParams(c.Params, pinned.Route)
			}
			taskID := requestContext.Params[pinned.Route.TaskIDParam]
			if pinned.Route.TaskIDInQuery() {
				values := requestContext.Query[pinned.Route.TaskIDParam]
				if len(values) != 1 || strings.TrimSpace(values[0]) == "" || len(values[0]) > 191 {
					abortTaskPluginRouteError(c, http.StatusBadRequest)
					return
				}
				taskID = values[0]
			}
			project.render(c, pinned, requestContext, taskQuery{ids: []string{taskID}})
			return
		}

		if len(pinned.Route.Models) > 0 {
			bodyValue, _ := bodyObject["value"].(map[string]any)
			claimedModel, _ := bodyValue["model"].(string)
			if claimedModel == "" || !slices.Contains(pinned.Route.Models, claimedModel) {
				logger.LogWarn(
					c,
					common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=model_not_allowed model=%q",
						generation,
						pinned.Plugin.Meta.Key,
						claimedModel),
				)
				abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, fmt.Sprintf("model %q is not allowed on this route", claimedModel))
				return
			}
		}

		hookStarted := time.Now()
		resolvedValue, requestBodyText, err := pinned.Plugin.Engine.CallPathWithMemberJSON(
			c.Request.Context(), 0, pinned.Plugin.Meta.JSONTextMember("requestBody"),
			"native", []string{pinned.Route.Decode}, requestContext.JSValueFor(pinned.Plugin.Meta),
		)
		if err != nil {
			logger.LogWarn(
				c,
				common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=hook_failed err=%q elapsed_ms=%d",
					generation,
					pinned.Plugin.Meta.Key,
					err.Error(),
					time.Since(hookStarted).Milliseconds()),
			)
			abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, taskPluginHookDetail(err))
			return
		}
		resolved, ok := resolvedValue.(map[string]any)
		if !ok {
			logger.LogWarn(
				c,
				common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=result_not_object elapsed_ms=%d",
					generation,
					pinned.Plugin.Meta.Key,
					time.Since(hookStarted).Milliseconds()),
			)
			abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, taskPluginInvalidRouteResult)
			return
		}
		kind, ok := resolved["kind"].(string)
		if !ok {
			logger.LogWarn(
				c,
				common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=missing_kind elapsed_ms=%d",
					generation,
					pinned.Plugin.Meta.Key,
					time.Since(hookStarted).Milliseconds()),
			)
			abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, taskPluginInvalidRouteResult)
			return
		}
		if _, forbidden := resolved["renderer"]; forbidden {
			logger.LogWarn(c, common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=forbidden_renderer", generation, pinned.Plugin.Meta.Key))
			abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, taskPluginInvalidRouteResult)
			return
		}

		switch kind {
		case string(pluginruntime.RouteTypeSubmit):
			modelName, valid := resolved["model"].(string)
			if !valid || strings.TrimSpace(modelName) == "" {
				logger.LogWarn(
					c,
					common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=invalid_model",
						generation,
						pinned.Plugin.Meta.Key),
				)
				abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, "decoded request is missing a model")
				return
			}
			owned := slices.Contains(pinned.Plugin.Meta.Models, modelName)
			if !owned {
				logger.LogWarn(
					c,
					common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=model_not_owned model=%q",
						generation,
						pinned.Plugin.Meta.Key,
						modelName),
				)
				abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, fmt.Sprintf("model %q is not served by this plugin", modelName))
				return
			}
			if len(pinned.Route.Models) > 0 && !slices.Contains(pinned.Route.Models, modelName) {
				logger.LogWarn(
					c,
					common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=resolved_model_not_allowed model=%q",
						generation,
						pinned.Plugin.Meta.Key,
						modelName),
				)
				abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, fmt.Sprintf("model %q is not allowed on this route", modelName))
				return
			}
			action := pinned.Route.Action
			if resolvedAction, present := resolved["action"]; present {
				actionValue, actionOK := resolvedAction.(string)
				if !actionOK {
					logger.LogWarn(
						c,
						common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=invalid_action",
							generation,
							pinned.Plugin.Meta.Key),
					)
					abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, taskPluginInvalidRouteResult)
					return
				}
				if strings.TrimSpace(actionValue) != "" {
					action = actionValue
				}
			}
			if replacementBody, present := resolved["requestBody"]; present {
				requestContext.RequestBody = replacementBody
				c.Set(pluginruntime.ContextKeyRouteRequest, requestContext)
			}
			c.Set("task_request", requestContext.RequestBody)
			if requestBodyText != nil {
				c.Set(pluginruntime.ContextKeyRequestBodyText, requestBodyText)
			}
			c.Set("resolved_task_model", modelName)
			c.Set("expected_task_plugin_key", pinned.Plugin.Meta.Key)
			c.Set("task_plugin_key", pinned.Plugin.Meta.Key)
			c.Set("platform", pinned.Plugin.Meta.Key)
			service.AppendTaskPluginIdentityFilter(c, pinned.Plugin.Meta.Key)
			if action != "" {
				c.Set("task_action", action)
			}
			c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
			if intentErr := applyOriginTaskIntent(c, resolved, pinned.Plugin.Meta); intentErr != nil {
				logger.LogWarn(
					c,
					common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=origin_task reason=%s",
						generation,
						pinned.Plugin.Meta.Key,
						intentErr.Code),
				)
				abortTaskPluginRouteErrorDetail(c, intentErr.StatusCode, intentErr.Message)
				return
			}
			_, bodyReplaced := resolved["requestBody"]
			logger.LogDebug(
				c,
				"task_plugin subsystem=route event=resolved generation=%d plugin=%q kind=submit model=%q action_present=%t request_body_replaced=%t distribute=true elapsed_ms=%d",
				generation,
				pinned.Plugin.Meta.Key,
				modelName,
				action != "",
				bodyReplaced,
				time.Since(hookStarted).Milliseconds(),
			)
			c.Next()
		case string(pluginruntime.RouteTypeQuery):
			if pinned.Route.Type != pluginruntime.RouteTypeDynamic {
				logger.LogWarn(
					c,
					common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=query_from_non_dynamic_route",
						generation,
						pinned.Plugin.Meta.Key),
				)
				abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, taskPluginInvalidRouteResult)
				return
			}
			taskIDs, valid := resolvedTaskPluginIDs(resolved["taskIds"])
			if !valid {
				logger.LogWarn(
					c,
					common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=invalid_query_result",
						generation,
						pinned.Plugin.Meta.Key),
				)
				abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, taskPluginInvalidRouteResult)
				return
			}
			logger.LogDebug(
				c,
				"task_plugin subsystem=route event=resolved generation=%d plugin=%q kind=query renderer=%q task_count=%d distribute=false elapsed_ms=%d",
				generation,
				pinned.Plugin.Meta.Key,
				pinned.Route.Render,
				len(taskIDs),
				time.Since(hookStarted).Milliseconds(),
			)
			project.render(c, pinned, requestContext, taskQuery{ids: taskIDs, multiple: true})
		default:
			logger.LogWarn(
				c,
				common.LogText("task_plugin subsystem=route event=prepare_rejected generation=%d plugin=%q stage=resolve_request reason=unsupported_kind",
					generation,
					pinned.Plugin.Meta.Key),
			)
			abortTaskPluginRouteErrorDetail(c, http.StatusBadRequest, taskPluginInvalidRouteResult)
		}
	}
}
func PrepareTaskPluginSubmit() gin.HandlerFunc {
	return func(c *gin.Context) {
		pluginKey := strings.TrimSpace(c.Param("key"))
		generation := pluginruntime.DefaultRegistry.Generation()
		plugin, ok := generation.Get(pluginKey)
		if !ok {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "task plugin not found", "type": "invalid_request_error"}})
			return
		}
		c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{
			Generation: generation,
			Plugin:     plugin,
		})
		logger.LogDebug(
			c,
			"task_plugin subsystem=route event=legacy_entry_pinned generation=%d plugin=%q version=%q",
			generation.Number,
			plugin.Meta.Key,
			plugin.Meta.Version,
		)
		var requestBody map[string]any
		if err := common.UnmarshalBodyReusable(c, &requestBody); err != nil {
			c.AbortWithStatusJSON(invalidRequestStatus(err), gin.H{"error": gin.H{"message": err.Error(), "type": "invalid_request_error"}})
			return
		}
		modelName, _ := requestBody["model"].(string)
		if strings.TrimSpace(modelName) == "" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "model is required", "type": "invalid_request_error"}})
			return
		}
		exactOwned := slices.Contains(plugin.Meta.Models, modelName)
		exactAlias := false
		if target, resolved := model.ResolveTaskModelAlias(generation, modelName); resolved && target.Alias == modelName && target.PluginKey == plugin.Meta.Key {
			exactAlias = true
		}
		if !exactOwned && !exactAlias {
			folded := ""
			if declared, ok := generation.CanonicalModel(modelName); ok && slices.Contains(plugin.Meta.Models, declared) && declared != modelName {
				folded = declared
			} else if target, resolved := model.ResolveTaskModelAlias(generation, modelName); resolved && target.PluginKey == plugin.Meta.Key && target.Alias != "" && target.Alias != modelName {
				folded = target.Alias
			}
			if folded != "" {
				if rewriteErr := rewriteTaskPluginJSONModel(c, folded); rewriteErr != nil {
					c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": rewriteErr.Error(), "type": "invalid_request_error"}})
					return
				}
				requestBody["model"] = folded
				modelName = folded
			}
		}
		c.Set("task_request", requestBody)
		if plugin.Meta.PreservesJSONOrder() {
			// The body as stored after any model rewrite: the text hooks get.
			storage, err := common.GetBodyStorage(c)
			var raw []byte
			if err == nil {
				raw, err = storage.Bytes()
			}
			if err != nil {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error(), "type": "invalid_request_error"}})
				return
			}
			c.Set(pluginruntime.ContextKeyRequestBodyText, json.RawMessage(raw))
		}
		c.Set("resolved_task_model", modelName)
		c.Set("expected_task_plugin_key", pluginKey)
		service.AppendTaskPluginIdentityFilter(c, pluginKey)
		c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
		logger.LogDebug(
			c,
			"task_plugin subsystem=route event=resolved generation=%d plugin=%q kind=submit model=%q distribute=true entry=legacy",
			generation.Number,
			plugin.Meta.Key,
			modelName,
		)
		c.Next()
	}
}
