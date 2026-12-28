package jsplugin

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistryIndexesNativeRoutesAndProtocolsInOneGeneration(t *testing.T) {
	registry := NewRegistry()
	plugin, err := CompilePlugin(routingTestPluginSource(
		"routing-alpha",
		50,
		`["video-alpha"]`,
		`routes: [
			{method: "POST", path: "/vendor/videos", type: "submit", action: "generate", decode: "decodeVideo", render: "videoCreated"},
			{method: "GET", path: "/vendor/videos/:task_id", type: "query", render: "videoStatus"}
		],
		protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],`,
		`export const native = {
			decodeVideo: function(ctx) { return {kind: "submit", model: "video-alpha", requestBody: ctx.body.value}; },
			videoCreated: function(ctx, task) { return task; },
			videoStatus: function(ctx, task) { return task; }
		};
		export const protocols = {openai_responses: {
			decodeRequest: function(ctx) { return {kind: "submit", model: ctx.model, requestBody: ctx.body.value}; },
			renderEvents: function() { return {events: [], state: null, done: false}; },
			renderFinal: function(ctx, task) { return task; }
		}};`,
	), Options{})
	require.NoError(t, err)

	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{plugin}))
	generation := registry.Generation()
	assert.Equal(t, uint64(1), generation.Number)

	byKey, ok := generation.Get("routing-alpha")
	require.True(t, ok)
	assert.Same(t, plugin, byKey)
	byType, ok := generation.GetByChannelType(50)
	require.True(t, ok)
	assert.Same(t, plugin, byType)
	byModel, ok := generation.GetByModel("video-alpha")
	require.True(t, ok)
	assert.Same(t, plugin, byModel)

	route, ok := generation.LookupDeclaredRoute("get", "/vendor/videos/:id")
	require.True(t, ok)
	assert.Equal(t, "routing-alpha", route.Plugin.Meta.Key)
	assert.Equal(t, "task_id", route.Route.TaskIDParam)
	matches := generation.LookupDeclaredRoutes("get", "/vendor/videos/:id")
	require.Equal(t, []RouteBinding{route}, matches)
	matches[0] = RouteBinding{}
	require.Equal(t, []RouteBinding{route}, generation.LookupDeclaredRoutes("GET", "/vendor/videos/:id"))
	require.Empty(t, generation.LookupDeclaredRoutes("POST", "/vendor/videos/:id"))

	endpoint, ok := generation.LookupEndpoint("POST", "/v1/responses", "video-alpha")
	require.True(t, ok)
	assert.Equal(t, "openai_responses", endpoint.Protocol)
	assert.Equal(t, []ProtocolBinding{endpoint}, generation.LookupEndpointCandidates("POST", "/v1/responses", "video-alpha"))
}

func TestRegistryIndexesSharedEndpointCandidatesForDistinctLegacyProviders(t *testing.T) {
	registry := NewRegistry()
	gemini := mustCompileRoutingPlugin(t, "gemini-provider", 24, `["shared-video"]`,
		`protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],`,
		routingProtocolExport("openai_responses"))
	vertex := mustCompileRoutingPlugin(t, "vertex-provider", 41, `["shared-video"]`,
		`protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],`,
		routingProtocolExport("openai_responses"))

	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{vertex, gemini}))
	candidates := registry.Generation().LookupEndpointCandidates("POST", "/v1/responses", "shared-video")
	require.Len(t, candidates, 2)
	assert.Equal(t, "gemini-provider", candidates[0].Plugin.Meta.Key)
	assert.Equal(t, "vertex-provider", candidates[1].Plugin.Meta.Key)
	assert.Empty(t, registry.RoutingErrors())
}

func TestSupportsRegisteredHostProtocols(t *testing.T) {
	assert.True(t, SupportsHostProtocol("openai_responses"))
	assert.True(t, SupportsHostProtocol("openai_video"))
	assert.True(t, SupportsHostProtocol(ProtocolOpenAIImage))
	assert.False(t, SupportsHostProtocol("plugin_owned_wire"))
}

func TestLookupHostProtocolOperationExcludesRetrieveWithoutModelField(t *testing.T) {
	_, _, ok := LookupHostProtocolOperation(http.MethodGet, "/v1/responses/:response_id")
	assert.False(t, ok)
	_, _, ok = LookupHostProtocolOperation(http.MethodPost, "/v1/responses")
	assert.True(t, ok)
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		protocol, operation, found := LookupHostProtocolOperation(http.MethodPost, path)
		require.True(t, found, path)
		assert.Equal(t, ProtocolOpenAIImage, protocol)
		assert.Equal(t, "model", operation.ModelField)
		assert.Empty(t, operation.Modes, "the synchronous image protocol has no request modes")
	}
}

// The OpenAI Images protocol is claimed in bare-string form, binds both image
// endpoints for every declared model, and requires the render hook that shapes
// the synchronous response.
func TestOpenAIImageProtocolClaimBindsBothEndpointsAndRequiresRender(t *testing.T) {
	exports := `export const protocols = {openai_image: {
		decodeRequest: function(ctx) { return {kind: "submit", model: ctx.model, requestBody: ctx.body.value}; },
		render: function(ctx, task) { return {data: []}; }
	}};`
	registry := NewRegistry()
	plugin := mustCompileRoutingPlugin(t, "image-plugin", 17, `["image-a", "image-b"]`, `protocols: ["openai_image"],`, exports)
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{plugin}))
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		for _, model := range []string{"image-a", "image-b"} {
			binding, ok := registry.Generation().LookupEndpoint(http.MethodPost, path, model)
			require.True(t, ok, path+" "+model)
			assert.Equal(t, ProtocolOpenAIImage, binding.Protocol)
			assert.Same(t, plugin, binding.Plugin)
		}
	}
	_, ok := registry.Generation().LookupEndpoint(http.MethodPost, "/v1/videos", "image-a")
	assert.False(t, ok, "an image claim must not bind the video endpoint")

	scoped := mustCompileRoutingPlugin(t, "image-scoped", 17, `["image-a", "image-b"]`, `protocols: [{name: "openai_image", models: ["image-a"]}],`, exports)
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{scoped}))
	_, ok = registry.Generation().LookupEndpoint(http.MethodPost, "/v1/images/generations", "image-b")
	assert.False(t, ok, "models narrows the image endpoint bindings")

	_, err := CompilePlugin(routingTestPluginSource("image-no-render", 17, `["image-a"]`, `protocols: ["openai_image"],`,
		`export const protocols = {openai_image: {decodeRequest: function(ctx) { return {kind: "submit", model: ctx.model}; }}};`), Options{})
	require.ErrorContains(t, err, `missing hook "render"`)
	_, err = CompilePlugin(routingTestPluginSource("image-modes", 17, `["image-a"]`, `protocols: [{name: "openai_image", supports: ["sync"]}],`, exports), Options{})
	require.ErrorContains(t, err, "does not define modes")
}

func TestFileReferenceRoundTripAddressesRepeatedFieldFiles(t *testing.T) {
	assert.Equal(t, "request_file:image[]", FileReference("image[]", 0))
	assert.Equal(t, "request_file:image[]#2", FileReference("image[]", 2))
	for _, tc := range []struct {
		ref   string
		field string
		index int
		ok    bool
	}{
		{"request_file:input_reference", "input_reference", 0, true},
		{"request_file:image[]#1", "image[]", 1, true},
		{"request_file:image[]#01", "", 0, false},
		{"request_file:image[]#-1", "", 0, false},
		{"request_file:#1", "", 0, false},
		{"request_file:", "", 0, false},
		{"image", "", 0, false},
	} {
		field, index, ok := ParseFileReference(tc.ref)
		assert.Equal(t, tc.ok, ok, tc.ref)
		assert.Equal(t, tc.field, field, tc.ref)
		assert.Equal(t, tc.index, index, tc.ref)
	}
}

func TestPerProtocolModelsNarrowEndpointBindings(t *testing.T) {
	registry := NewRegistry()
	plugin := mustCompileRoutingPlugin(t, "narrow-protocol", 50, `["gpt-5.5", "gpt-5.6"]`,
		`protocols: [{name: "openai_responses", models: ["gpt-5.5"], supports: ["stream", "sync", "background"]}],`,
		routingProtocolExport("openai_responses"))

	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{plugin}))
	generation := registry.Generation()

	bound, ok := generation.LookupEndpoint("POST", "/v1/responses", "gpt-5.5")
	require.True(t, ok)
	assert.Same(t, plugin, bound.Plugin)
	_, ok = generation.LookupEndpoint("POST", "/v1/responses", "gpt-5.6")
	assert.False(t, ok, "model outside the protocol claim must fall through to the Go relay")
	assert.Empty(t, generation.LookupEndpointCandidates("POST", "/v1/responses", "gpt-5.6"))
}

func TestPerProtocolModelsAllowDisjointPluginsOnSharedProtocol(t *testing.T) {
	registry := NewRegistry()
	left := mustCompileRoutingPlugin(t, "disjoint-left", 0, `["model-a"]`,
		`protocols: [{name: "openai_responses", models: ["model-a"], supports: ["stream", "sync", "background"]}],`,
		routingProtocolExport("openai_responses"))
	right := mustCompileRoutingPlugin(t, "disjoint-right", 0, `["model-b"]`,
		`protocols: [{name: "openai_responses", models: ["model-b"], supports: ["stream", "sync", "background"]}],`,
		routingProtocolExport("openai_responses"))

	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{left, right}))
	generation := registry.Generation()
	assert.Empty(t, registry.RoutingErrors())

	boundA, ok := generation.LookupEndpoint("POST", "/v1/responses", "model-a")
	require.True(t, ok)
	assert.Same(t, left, boundA.Plugin)
	boundB, ok := generation.LookupEndpoint("POST", "/v1/responses", "model-b")
	require.True(t, ok)
	assert.Same(t, right, boundB.Plugin)
}

func TestPreflightRoutingConflict(t *testing.T) {
	first := mustCompileRoutingPlugin(t, "preflight-first", 90, `["model-a"]`, "", "")
	second := mustCompileRoutingPlugin(t, "preflight-second", 90, `["model-b"]`, "", "")
	replacement := mustCompileRoutingPlugin(t, "preflight-first", 90, `["model-a-v2"]`, "", "")

	require.NoError(t, PreflightRoutingConflict(nil, first), "a lone candidate against a nil generation must be admitted")

	registry := NewLegacyRegistry()
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{first}))
	current := registry.Generation()

	err := PreflightRoutingConflict(current, second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "preflight-first")
	assert.Contains(t, err.Error(), "channelType 90 conflicts")

	require.NoError(t, PreflightRoutingConflict(current, replacement), "same-key re-upload must replace rather than self-conflict")

	left := mustCompileRoutingPlugin(t, "preflight-left", 0, `["shared-model"]`,
		`protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],`,
		routingProtocolExport("openai_responses"))
	right := mustCompileRoutingPlugin(t, "preflight-right", 0, `["shared-model"]`,
		`protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],`,
		routingProtocolExport("openai_responses"))
	protocolRegistry := NewRegistry()
	require.NoError(t, protocolRegistry.ReplaceOverrides([]*LoadedPlugin{left}))
	require.NoError(t, PreflightRoutingConflict(protocolRegistry.Generation(), right))
}

func TestPerProtocolModelsAcceptSharedPluginClaims(t *testing.T) {
	for _, channelType := range []int{0, 24} {
		t.Run(fmt.Sprintf("first_channel_type_%d", channelType), func(t *testing.T) {
			registry := NewRegistry()
			first := mustCompileRoutingPlugin(t, "overlap-first", channelType, `["shared-model"]`,
				`protocols: [{name: "openai_responses", models: ["shared-model"], supports: ["stream", "sync", "background"]}],`, routingProtocolExport("openai_responses"))
			second := mustCompileRoutingPlugin(t, "overlap-second", 0, `["shared-model"]`,
				`protocols: [{name: "openai_responses", models: ["shared-model"], supports: ["stream", "sync", "background"]}],`, routingProtocolExport("openai_responses"))
			require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{second, first}))
			assert.Empty(t, registry.RoutingErrors())
			generation := registry.Generation()
			candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "shared-model")
			require.Len(t, candidates, 2)
			assert.Same(t, first, candidates[0].Plugin)
			assert.Same(t, second, candidates[1].Plugin)
			assert.Equal(t, []*LoadedPlugin{first, second}, generation.PluginsByModel("shared-model"))
			metadata, ok := generation.GetByModel("shared-model")
			require.True(t, ok)
			assert.Same(t, first, metadata)
			copy := generation.PluginsByModel("shared-model")
			copy[0] = nil
			assert.Same(t, first, generation.PluginsByModel("shared-model")[0])
		})
	}
}

func TestProtocolClaimDecodeAndValidation(t *testing.T) {
	tests := []struct {
		name          string
		models        string
		metaFields    string
		exports       string
		errContains   string
		wantProtocols []ProtocolClaim
	}{
		{
			name:       "string and object entries mix",
			models:     `["gpt-5.5", "gpt-5.6"]`,
			metaFields: `protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}, {name: "openai_video", models: ["gpt-5.5"]}],`,
			exports: `export const protocols = {
				openai_responses: {
					decodeRequest: function(ctx) { return ctx; },
					renderEvents: function() { return {events: [], state: null, done: false}; },
					renderFinal: function(ctx, task) { return task; }
				},
				openai_video: {
					decodeRequest: function(ctx) { return ctx; },
					render: function(ctx, task) { return task; }
				}
			};
			export function listArtifacts() { return []; }
			export function buildContentRequest() { return {}; }`,
			wantProtocols: []ProtocolClaim{
				{Name: "openai_responses", Supports: []string{"stream", "sync", "background"}, objectForm: true},
				{Name: "openai_video", Models: []string{"gpt-5.5"}, objectForm: true},
			},
		},
		{
			name:          "absent protocols is fine",
			models:        `["gpt-5.5"]`,
			wantProtocols: []ProtocolClaim{},
		},
		{
			name:        "object with unknown field",
			models:      `["gpt-5.5"]`,
			metaFields:  `protocols: [{name: "openai_responses", models: ["gpt-5.5"], extra: true}],`,
			errContains: `unknown field "extra"`,
		},
		{
			name:        "model outside meta models",
			models:      `["gpt-5.5"]`,
			metaFields:  `protocols: [{name: "openai_responses", models: ["gpt-9.9"], supports: ["stream", "sync", "background"]}],`,
			errContains: "is not declared in plugin meta models",
		},
		{
			name:        "duplicate models in claim",
			models:      `["gpt-5.5"]`,
			metaFields:  `protocols: [{name: "openai_responses", models: ["gpt-5.5", "gpt-5.5"], supports: ["stream", "sync", "background"]}],`,
			errContains: "models must be unique",
		},
		{
			name:        "blank model in claim",
			models:      `["gpt-5.5"]`,
			metaFields:  `protocols: [{name: "openai_responses", models: [" "], supports: ["stream", "sync", "background"]}],`,
			errContains: "non-empty canonical names",
		},
		{
			name:        "empty models rejected",
			models:      `["gpt-5.5"]`,
			metaFields:  `protocols: [{name: "openai_responses", models: []}],`,
			errContains: "models must contain at least one model",
		},
		{
			name:        "explicit null protocols",
			models:      `["gpt-5.5"]`,
			metaFields:  `protocols: null,`,
			errContains: "must be an array",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			exports := testCase.exports
			if exports == "" && testCase.errContains != "" {
				exports = routingProtocolExport("openai_responses")
			}
			plugin, err := CompilePlugin(
				routingTestPluginSource("claim-decode", 0, testCase.models, testCase.metaFields, exports),
				Options{},
			)
			if testCase.errContains != "" {
				require.ErrorContains(t, err, testCase.errContains)
				return
			}
			require.NoError(t, err)
			require.Equal(t, testCase.wantProtocols, plugin.Meta.Protocols)
		})
	}
}

func TestRouteModelsDecodeAndValidation(t *testing.T) {
	routeExports := `export const native = {
		decodeJob: function(ctx) { return {kind: "submit", model: "gpt-5.5", requestBody: ctx.body.value}; },
		jobCreated: function(ctx, task) { return task; },
		jobStatus: function(ctx, task) { return task; }
	};`
	tests := []struct {
		name        string
		models      string
		metaFields  string
		errContains string
	}{
		{
			name:       "submit route with models",
			models:     `["gpt-5.5", "gpt-5.6"]`,
			metaFields: `routes: [{method: "POST", path: "/v1/batch", type: "submit", models: ["gpt-5.5"], decode: "decodeJob", render: "jobCreated"}],`,
		},
		{
			name:        "query route rejects models",
			models:      `["gpt-5.5"]`,
			metaFields:  `routes: [{method: "GET", path: "/v1/batch/:task_id", type: "query", models: ["gpt-5.5"], render: "jobStatus"}],`,
			errContains: "must not declare models",
		},
		{
			name:        "model outside meta models",
			models:      `["gpt-5.5"]`,
			metaFields:  `routes: [{method: "POST", path: "/v1/batch", type: "submit", models: ["gpt-9.9"], decode: "decodeJob", render: "jobCreated"}],`,
			errContains: "is not declared in plugin meta models",
		},
		{
			name:        "duplicate models",
			models:      `["gpt-5.5"]`,
			metaFields:  `routes: [{method: "POST", path: "/v1/batch", type: "submit", models: ["gpt-5.5", "gpt-5.5"], decode: "decodeJob", render: "jobCreated"}],`,
			errContains: "models must be unique",
		},
		{
			name:        "blank model entry",
			models:      `["gpt-5.5"]`,
			metaFields:  `routes: [{method: "POST", path: "/v1/batch", type: "submit", models: [" "], decode: "decodeJob", render: "jobCreated"}],`,
			errContains: "non-empty canonical names",
		},
		{
			name:        "empty models rejected",
			models:      `["gpt-5.5"]`,
			metaFields:  `routes: [{method: "POST", path: "/v1/batch", type: "submit", models: [], decode: "decodeJob", render: "jobCreated"}],`,
			errContains: "models must contain at least one model",
		},
		{
			name:        "query route empty models rejected",
			models:      `["gpt-5.5"]`,
			metaFields:  `routes: [{method: "GET", path: "/v1/batch/:task_id", type: "query", models: [], render: "jobStatus"}],`,
			errContains: "models must contain at least one model",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			plugin, err := CompilePlugin(
				routingTestPluginSource("route-models", 0, testCase.models, testCase.metaFields, routeExports),
				Options{},
			)
			if testCase.errContains != "" {
				require.ErrorContains(t, err, testCase.errContains)
				return
			}
			require.NoError(t, err)
			require.Len(t, plugin.Meta.Routes, 1)
			assert.Equal(t, []string{"gpt-5.5"}, plugin.Meta.Routes[0].Models)
		})
	}
}

func TestRouteRetainResultDecodeAndValidation(t *testing.T) {
	routeExports := `export const native = {
		decodeJob: function(ctx) { return {kind: "submit", model: "gpt-5.5", requestBody: ctx.body.value}; },
		jobCreated: function(ctx, task) { return task; },
		jobStatus: function(ctx, task) { return task; }
	};`
	falseValue := false
	tests := []struct {
		name        string
		metaFields  string
		want        *bool
		errContains string
	}{
		{
			name:       "undeclared route retains",
			metaFields: `routes: [{method: "POST", path: "/v1/batch", type: "submit", decode: "decodeJob", render: "jobCreated"}],`,
		},
		{
			name:       "submit route declines retention",
			metaFields: `routes: [{method: "POST", path: "/v1/batch", type: "submit", decode: "decodeJob", render: "jobCreated", retainResult: false}],`,
			want:       &falseValue,
		},
		{
			name:        "query route rejects retainResult",
			metaFields:  `routes: [{method: "GET", path: "/v1/batch/:task_id", type: "query", render: "jobStatus", retainResult: true}],`,
			errContains: "must not declare retainResult",
		},
		{
			name:        "non-boolean value",
			metaFields:  `routes: [{method: "POST", path: "/v1/batch", type: "submit", decode: "decodeJob", render: "jobCreated", retainResult: "no"}],`,
			errContains: "retainResult must be a boolean",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			plugin, err := CompilePlugin(
				routingTestPluginSource("route-retain", 0, `["gpt-5.5"]`, testCase.metaFields, routeExports),
				Options{},
			)
			if testCase.errContains != "" {
				require.ErrorContains(t, err, testCase.errContains)
				return
			}
			require.NoError(t, err)
			require.Len(t, plugin.Meta.Routes, 1)
			assert.Equal(t, testCase.want, plugin.Meta.Routes[0].RetainResult)
		})
	}
}

func TestRouteRequestContextKeepsFormAndMultipartValuesAcrossDecoderWrites(t *testing.T) {
	plugin, err := CompilePlugin(routingTestPluginSource("route-request-writes", 0, `["gpt-5.5"]`, "", `
export function decodeJob(ctx) {
	const seen = {
		prompt: ctx.body.fields.prompt[0],
		filename: ctx.body.files[0].filename,
		params: Object.keys(ctx.params).length,
		query: Object.keys(ctx.query).length
	};
	ctx.body.fields.prompt[0] = "mutated";
	ctx.body.files[0].filename = "mutated.png";
	return seen;
}`), Options{})
	require.NoError(t, err)
	fields := map[string][]string{"prompt": {"original"}}
	files := []map[string]any{{"ref": "request_file:image", "filename": "safe.png"}}
	request := RouteRequestContext{Body: map[string]any{"kind": "multipart", "fields": fields, "files": files}}
	for range 2 {
		seen, err := plugin.Engine.Call(context.Background(), "decodeJob", request.JSValue())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"prompt": "original", "filename": "safe.png", "params": int64(0), "query": int64(0)}, seen)
	}
	assert.Equal(t, "original", fields["prompt"][0])
	assert.Equal(t, "safe.png", files[0]["filename"])
}

func mustCompileRoutingPlugin(t *testing.T, key string, channelType int, models, metaFields, exports string) *LoadedPlugin {
	t.Helper()
	plugin, err := CompilePlugin(routingTestPluginSource(key, channelType, models, metaFields, exports), Options{})
	require.NoError(t, err)
	return plugin
}

func routingTestPluginSource(key string, channelType int, models, metaFields, exports string) string {
	channelTypesField := ""
	if channelType > 0 && channelType != constant.ChannelTypeTaskPlugin {
		channelTypesField = fmt.Sprintf("channelTypes: [%d],", channelType)
	}
	return fmt.Sprintf(`
export const meta = {
	apiVersion: 1,
	key: %q,
	name: %q,
	version: "1.0.0",
	author: {name: "Test"},
	%s
	models: %s,
	fetchMode: "per_task",
	%s
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
%s
`, key, key, channelTypesField, models, metaFields, exports)
}

func routingProtocolExport(name string) string {
	return fmt.Sprintf(`export const protocols = {%s: {
		decodeRequest: function(ctx) { return ctx; },
		renderEvents: function() { return {events: [], state: null, done: false}; },
		renderFinal: function(ctx, task) { return task; }
	}};`, name)
}
