package advancedcustom

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/pluginkit"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/requestplugin"
	requestpatch "github.com/186526/new-api/relay/requestplugin/patch"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/redaction"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const providerTimeout = 2 * time.Second
const extensionSnapshotKey = "plugin_extensions_snapshot"
const providerToolLimit = 64

type providerAttempt struct {
	plugin  *pluginkit.LoadedPlugin
	hook    pluginkit.HookContext
	path    string
	convert bool
	native  bool
	mu      sync.Mutex
	tools   map[string]int
}

func providerSnapshot(ctx *gin.Context) *jsplugin.Extensions {
	value, _ := ctx.Get(extensionSnapshotKey)
	if snapshot, ok := value.(*jsplugin.Extensions); ok {
		return snapshot
	}
	snapshot := jsplugin.CurrentExtensions()
	ctx.Set(extensionSnapshotKey, snapshot)
	return snapshot
}

func providerFailure(ctx *gin.Context) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New(i18n.T(ctx, i18n.MsgGatewayRequestPluginFailed)), types.ErrorCode("provider_plugin_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

// Both the manifest and the configured channel must authorize this route.
// Authentication and the actual destination remain owned by the channel.
func (a *Adaptor) bindProvider(ctx *gin.Context, info *relaycommon.RelayInfo) error {
	if ctx == nil || a.provider != nil || info.ChannelType != constant.ChannelTypeAdvancedCustom {
		return nil
	}
	for _, instance := range providerSnapshot(ctx).Instances {
		if instance.Kind != "provider" || !instance.Matches(info.OriginModelName, info.ChannelId, info.ChannelType) {
			continue
		}
		incoming := incomingRequestPath(ctx, info)
		meta := instance.Plugin.Meta
		route, ok := meta.ChannelRelayRoute(nil, incoming, info.OriginModelName)
		if !ok {
			return providerFailure(ctx)
		}
		hostConverter, convert := pluginkit.SplitProviderConverter(route.Converter)
		if hostConverter == "" {
			hostConverter = relayconvert.ConverterNone
		}
		configured, ok := meta.ChannelRelayConfig(instance.Config, nil).MatchPathForModel(incoming, info.OriginModelName)
		if !ok || hostConverter != a.converter || strings.TrimSpace(configured.UpstreamPath) != strings.TrimSpace(a.route.UpstreamPath) {
			return providerFailure(ctx)
		}
		if !convert && !instance.Plugin.HasProviderHook("prepareRequest") {
			return nil
		}
		if ctx.Request == nil || redaction.IsProtectedRequest(ctx.Request.Context()) {
			return providerFailure(ctx)
		}
		a.provider = &providerAttempt{
			plugin: instance.Plugin, convert: convert, native: !convert, path: configured.UpstreamPath,
			hook: pluginkit.HookContext{Config: instance.Config, Path: incoming},
		}
		return nil
	}
	return nil
}

func providerJSON(reader io.Reader) ([]byte, bool) {
	if reader == nil {
		return nil, false
	}
	limit := requestpatch.MaxBodyBytes()
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	return raw, err == nil && int64(len(raw)) <= limit && gjson.ValidBytes(raw) && gjson.ParseBytes(raw).IsObject()
}

func (attempt *providerAttempt) request(ctx *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (io.Reader, error) {
	if ctx.Request.Context().Err() != nil || ctx.Request.Method != http.MethodPost || !common.RequestIsJSON(ctx.Request) {
		return nil, providerFailure(ctx)
	}
	raw, ok := providerJSON(body)
	if !ok {
		return nil, providerFailure(ctx)
	}
	converted, valid := attempt.convertBody(ctx.Request.Context(), info, raw)
	if !valid {
		return nil, providerFailure(ctx)
	}
	return bytes.NewReader(converted), nil
}

func (attempt *providerAttempt) convertBody(parent context.Context, info *relaycommon.RelayInfo, raw []byte) ([]byte, bool) {
	call, cancel := context.WithTimeout(parent, providerTimeout)
	defer cancel()
	input := pluginkit.ConvertInput{Path: attempt.hook.Path, Body: raw, Model: info.UpstreamModelName, Stream: info.IsStream}
	if attempt.plugin.HasProviderHook("prepareRequest") {
		prepared, ok := attempt.prepare(call, input)
		if !ok {
			return nil, false
		}
		input.Body = prepared
	}
	if attempt.convert {
		result, err := attempt.plugin.CallConvertRequest(call, attempt.hook, input)
		if err != nil || !attempt.allowed(result, input.Stream) {
			return nil, false
		}
		attempt.hook.State = result.State
		attempt.native = result.NativeResponse
		input.Body = result.Body
	}
	if call.Err() != nil || !gjson.ValidBytes(input.Body) || !gjson.ParseBytes(input.Body).IsObject() || int64(len(input.Body)) > requestpatch.MaxBodyBytes() {
		return nil, false
	}
	if !bytes.Equal(raw, input.Body) && !requestplugin.SafeAfterBilling(info, raw, input.Body) {
		return nil, false
	}
	return input.Body, true
}

func (attempt *providerAttempt) prepare(ctx context.Context, input pluginkit.ConvertInput) ([]byte, bool) {
	prepared, err := attempt.plugin.CallPrepareRequest(ctx, attempt.hook, pluginkit.PrepareInput{
		Path: input.Path, UpstreamPath: attempt.path, Model: input.Model, Stream: input.Stream, Body: input.Body, Headers: map[string]string{},
	})
	if err != nil || prepared.URL != "" || prepared.Path != "" && prepared.Path != attempt.path {
		return nil, false
	}
	if len(prepared.Effects) == 0 {
		return input.Body, true
	}
	effects, err := requestpatch.DecodeTransformEffects(prepared.Effects, requestpatch.EffectJSONPatch)
	if err != nil {
		return nil, false
	}
	patched, _, err := requestpatch.Apply(input.Body, nil, effects, func(string) bool { return true })
	return patched, err == nil
}

func (attempt *providerAttempt) allowed(result pluginkit.ConvertedRequest, stream bool) bool {
	return result.Body != nil && result.URL == "" && (result.Path == "" || result.Path == attempt.path) &&
		(result.Method == "" || result.Method == http.MethodPost) && len(result.Headers) == 0 &&
		(result.ContentType == "" || common.IsJSONContentType(result.ContentType)) &&
		(result.Stream == nil || *result.Stream == stream)
}

func (attempt *providerAttempt) response(ctx *gin.Context, resp *http.Response, stream bool) *types.NewAPIError {
	if resp == nil || resp.Body == nil {
		return providerFailure(ctx)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	if resp.Header == nil {
		resp.Header = make(http.Header)
	}
	resp.Header.Del("Content-Length")
	resp.Header.Del("ETag")
	resp.Header.Del("Content-MD5")
	resp.ContentLength = -1
	if stream {
		resp.Body = attempt.stream(ctx, resp.Body)
		resp.Header.Set("Content-Type", "text/event-stream")
		return nil
	}
	raw, ok := providerJSON(resp.Body)
	resp.Body.Close()
	if !ok {
		return providerFailure(ctx)
	}
	call, cancel := context.WithTimeout(ctx.Request.Context(), providerTimeout)
	defer cancel()
	headers := map[string]string{"Content-Type": resp.Header.Get("Content-Type")}
	result, upstreamErr, err := attempt.plugin.CallConvertResponse(call, attempt.hook, resp.StatusCode, headers, raw)
	if err != nil || upstreamErr != nil || result.Next != nil || call.Err() != nil ||
		(result.ContentType != "" && !common.IsJSONContentType(result.ContentType)) ||
		!gjson.ValidBytes(result.Body) || !gjson.ParseBytes(result.Body).IsObject() {
		return providerFailure(ctx)
	}
	resp.Body = io.NopCloser(bytes.NewReader(result.Body))
	resp.ContentLength = int64(len(result.Body))
	resp.Header.Set("Content-Type", "application/json")
	if !attempt.recordTools(result.Tools) {
		return providerFailure(ctx)
	}
	return nil
}

// The SDK limits names per callback. Enforce that limit across the stream
// as well, before accepting any counts from an event.
func (attempt *providerAttempt) recordTools(tools map[string]int) bool {
	if len(tools) == 0 {
		return true
	}
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	names := len(attempt.tools)
	for name := range tools {
		if _, ok := attempt.tools[name]; !ok {
			names++
		}
	}
	if names > providerToolLimit {
		return false
	}
	if attempt.tools == nil {
		attempt.tools = make(map[string]int)
	}
	for name, count := range tools {
		attempt.tools[name] = min(attempt.tools[name]+count, relaycommon.MaxBillableToolCallCount)
	}
	return true
}

func (attempt *providerAttempt) applyTools(info *relaycommon.RelayInfo) {
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	for name, count := range attempt.tools {
		info.SetBillableToolCount(name, count)
	}
}
