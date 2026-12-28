// Package requestplugin executes one immutable extension generation per relay.
package requestplugin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/pluginkit"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/redaction"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const planKey = "request_plugin_plan"

type plan struct {
	instances []jsplugin.Instance
	client    pluginkit.TransformContext
	attempt   pluginkit.TransformContext
	root      *relaycommon.RelayInfo
	headers   http.Header
	rejection *types.NewAPIError
	reports   []jsplugin.Instance
	started   time.Time
}

func of(ctx *gin.Context) *plan {
	if ctx == nil {
		return nil
	}
	value, _ := ctx.Get(planKey)
	current, _ := value.(*plan)
	return current
}

func Active(ctx *gin.Context) bool { return of(ctx) != nil }

func failure(ctx *gin.Context, reject bool) *types.NewAPIError {
	key, code, status := i18n.MsgGatewayRequestPluginFailed, types.ErrorCode("request_plugin_failed"), http.StatusInternalServerError
	if reject {
		key, code, status = i18n.MsgGatewayRequestRejected, "request_rejected", http.StatusBadRequest
	}
	return types.NewErrorWithStatusCode(errors.New(i18n.T(ctx, key)), code, status, types.ErrOptionWithSkipRetry())
}

func Ingress(ctx *gin.Context, format types.RelayFormat) *types.NewAPIError {
	snapshot := jsplugin.CurrentExtensions()
	ctx.Set("plugin_extensions_snapshot", snapshot)
	if len(snapshot.Instances) == 0 || redaction.IsProtectedRequest(ctx.Request.Context()) || ctx.Request.Method != http.MethodPost {
		return nil
	}
	switch format {
	case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatClaude, types.RelayFormatGemini:
	default:
		return nil
	}
	model := common.GetContextKeyString(ctx, constant.ContextKeyOriginalModel)
	client := pluginkit.TransformContext{
		Path: ctx.Request.URL.Path, Model: model, Format: string(format), Group: common.GetContextKeyString(ctx, constant.ContextKeyUsingGroup),
		User: pluginkit.TransformUser{ID: ctx.GetInt("id"), Username: ctx.GetString("username")},
	}
	if id := ctx.GetInt("token_id"); id > 0 {
		client.Token = &pluginkit.TransformToken{ID: id, Name: ctx.GetString("token_name")}
	}
	current := &plan{client: client, attempt: client, started: time.Now()}
	for _, instance := range snapshot.Instances {
		if instance.Kind == "request" && (instance.Model == "" || instance.Model == model) {
			current.instances = append(current.instances, instance)
		}
	}
	if len(current.instances) == 0 {
		return nil
	}
	ctx.Set(planKey, current)
	current.reports = current.selectHooks(pluginkit.ReportHook)
	if len(current.selectHooks("ingress")) == 0 {
		return nil
	}
	return current.ingress(ctx)
}

func readClient(ctx *gin.Context) ([]byte, error) {
	storage, err := common.GetBodyStorage(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	if !gjson.ValidBytes(raw) || !gjson.ParseBytes(raw).IsObject() {
		return nil, errors.New("expected JSON object")
	}
	return raw, nil
}

func (current *plan) ingress(ctx *gin.Context) *types.NewAPIError {
	raw, err := readClient(ctx)
	if err != nil {
		return failure(ctx, false)
	}
	next, apiErr := current.transform(ctx, "ingress", raw)
	if apiErr != nil || bytes.Equal(next, raw) {
		return apiErr
	}
	storage, err := common.CreateBodyStorage(next)
	if err != nil {
		return failure(ctx, false)
	}
	// A rewrite becomes the new baseline for retry, pricing and image checks.
	// As in middleware.installHookBody, release the previous storage before
	// replacing both anchors and any independent reader.
	if ctx.Request.Body != nil {
		_ = ctx.Request.Body.Close()
	}
	common.CleanupBodyStorage(ctx)
	ctx.Set(common.KeyBodyStorage, storage)
	ctx.Set(common.KeyRawBodyStorage, storage)
	ctx.Set(common.KeyRequestBody, nil)
	ctx.Request.Body = io.NopCloser(storage)
	ctx.Request.GetBody = storage.NewReader
	ctx.Request.ContentLength = int64(len(next))
	ctx.Request.Header.Set("Content-Length", strconv.Itoa(len(next)))
	return nil
}

func (current *plan) selectHooks(stage string) []jsplugin.Instance {
	var matched []jsplugin.Instance
	channel := current.attempt.Channel
	for _, instance := range current.instances {
		if !slices.Contains(instance.Plugin.TransformHooks(), stage) {
			continue
		}
		if channel == nil {
			if !instance.Matches(current.client.Model, 0, 0) {
				continue
			}
		} else {
			if !instance.Matches(current.client.Model, channel.ID, channel.Type) {
				continue
			}
			if stage == "ingress" && instance.Matches(current.client.Model, 0, 0) {
				continue
			}
		}
		matched = append(matched, instance)
	}
	return matched
}

func (current *plan) contextFor(instance jsplugin.Instance, stage string) pluginkit.TransformContext {
	call := current.attempt
	call.Stage = stage
	call.Instance = pluginkit.TransformInstance{ID: strconv.FormatInt(instance.ID, 10), Name: instance.Name}
	call.Config = instance.Config
	if current.root != nil && current.root.ChannelMeta != nil {
		call.UpstreamModel = current.root.UpstreamModelName
		if stage == "outbound" || stage == "egress" {
			call.Format = string(current.root.GetFinalRequestRelayFormat())
		}
	}
	return call
}

func (current *plan) transform(ctx *gin.Context, stage string, raw []byte) ([]byte, *types.NewAPIError) {
	calls := current.selectHooks(stage)
	if len(calls) == 0 {
		return raw, nil
	}
	deadline, cancel := context.WithTimeout(ctx.Request.Context(), 2*time.Second)
	defer cancel()
	for _, instance := range calls {
		call := current.contextFor(instance, stage)
		req, media := transformRequest(raw)
		call.Media = media
		for name := range current.headers {
			req.Headers[name] = current.headers.Get(name)
		}
		result, err := instance.Plugin.CallTransform(deadline, call, req)
		if err == nil && result.Action == "reject" {
			return raw, failure(ctx, true)
		}
		if err == nil && len(result.Effects) > 0 {
			var next []byte
			next, err = current.apply(deadline, stage, raw, result.Effects)
			if err == nil {
				raw = next
			}
		}
		if err != nil && (!instance.Plugin.Meta.Optional || deadline.Err() != nil) {
			return raw, failure(ctx, false)
		}
	}
	return raw, nil
}

// Attempt binds the channel but keeps the generation captured before parsing.
// A copied Gin context for a child call cannot use the root's mutations.
func Attempt(ctx *gin.Context, info *relaycommon.RelayInfo) func() {
	current := of(ctx)
	if current == nil {
		return func() {}
	}
	current.root = info
	current.attempt = current.client
	current.attempt.Group = info.UsingGroup
	current.attempt.Channel = &pluginkit.TransformChannel{ID: ctx.GetInt("channel_id"), Type: ctx.GetInt("channel_type")}
	current.attempt.Attempt = info.RetryIndex
	current.headers = make(http.Header)
	current.rejection = nil
	current.reports = current.selectHooks(pluginkit.ReportHook)
	return current.reply(ctx)
}

func Refusal(ctx *gin.Context) *types.NewAPIError {
	if current := of(ctx); current != nil {
		return current.rejection
	}
	return nil
}
