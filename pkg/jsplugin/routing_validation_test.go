package jsplugin

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeclarativeRouteValidationProtectsNamespacesAndCanonicalSyntax(t *testing.T) {
	tests := []struct {
		name          string
		route         Route
		expectedError string
	}{
		{
			name:          "core API",
			route:         Route{Method: "POST", Path: "/api/plugin", Type: RouteTypeSubmit},
			expectedError: "reserved namespace /api",
		},
		{
			name:          "generic task management",
			route:         Route{Method: "GET", Path: "/v1/tasks/:task_id", Type: RouteTypeQuery, Render: "native"},
			expectedError: "reserved namespace /v1/tasks",
		},
		{
			name:          "SPA root",
			route:         Route{Method: "POST", Path: "/console/jobs", Type: RouteTypeSubmit},
			expectedError: "reserved namespace /console",
		},
		{
			name:          "dynamic root can claim reserved subtree",
			route:         Route{Method: "POST", Path: "/:root/jobs", Type: RouteTypeSubmit},
			expectedError: "intersects reserved namespace",
		},
		{
			name:          "dynamic v1 namespace can claim task management",
			route:         Route{Method: "POST", Path: "/v1/:namespace", Type: RouteTypeSubmit},
			expectedError: "reserved namespace /v1/tasks",
		},
		{
			name:          "root catch-all can claim reserved subtree",
			route:         Route{Method: "POST", Path: "/*rest", Type: RouteTypeSubmit},
			expectedError: "intersects reserved namespace",
		},
		{
			name:          "repeated slash",
			route:         Route{Method: "POST", Path: "/vendor//jobs", Type: RouteTypeSubmit},
			expectedError: "empty segments",
		},
		{
			name:          "noncanonical method",
			route:         Route{Method: " post ", Path: "/vendor/jobs", Type: RouteTypeSubmit},
			expectedError: "canonical uppercase",
		},
		{
			name:          "non-terminal catch-all",
			route:         Route{Method: "POST", Path: "/vendor/*rest/jobs", Type: RouteTypeSubmit},
			expectedError: "invalid catch-all",
		},
		{
			name:          "query id mismatch",
			route:         Route{Method: "GET", Path: "/vendor/jobs/:id", Type: RouteTypeQuery, Render: "native"},
			expectedError: "must contain :task_id",
		},
		{
			name:          "query declares decoder",
			route:         Route{Method: "GET", Path: "/vendor/jobs/:task_id", Type: RouteTypeQuery, Decode: "decode", Render: "show"},
			expectedError: "must not declare decode",
		},
		{
			name:          "submit missing presenter",
			route:         Route{Method: "POST", Path: "/vendor/jobs", Type: RouteTypeSubmit, Decode: "decode"},
			expectedError: "must declare decode and render",
		},
		{
			name:          "dynamic missing decoder",
			route:         Route{Method: "POST", Path: "/vendor/query", Type: RouteTypeDynamic, Render: "show"},
			expectedError: "must declare decode and render",
		},
		{
			name:          "dynamic missing presenter",
			route:         Route{Method: "POST", Path: "/vendor/query", Type: RouteTypeDynamic, Decode: "decode"},
			expectedError: "must declare decode and render",
		},
		{
			name:          "query declares action",
			route:         Route{Method: "GET", Path: "/vendor/jobs/:task_id", Type: RouteTypeQuery, Render: "show", Action: "retrieve"},
			expectedError: "must not declare action",
		},
		{
			name:          "submit declares task id parameter",
			route:         Route{Method: "POST", Path: "/vendor/jobs", Type: RouteTypeSubmit, Decode: "decode", Render: "created", TaskIDParam: "task_id"},
			expectedError: "must not declare taskIdParam",
		},
		{
			name:          "dynamic declares task id parameter",
			route:         Route{Method: "POST", Path: "/vendor/query", Type: RouteTypeDynamic, Decode: "decode", Render: "show", TaskIDParam: "task_id"},
			expectedError: "must not declare taskIdParam",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			meta := Meta{APIVersion: 1, Key: "validation", Name: "Validation", Version: "1.0.0", Author: AuthorMeta{Name: "Test"}, Models: []string{"model"}, FetchMode: "per_task", Routes: []Route{testCase.route}}
			require.ErrorContains(t, ValidateV1Meta(meta), testCase.expectedError)
		})
	}
}

func TestRemovedEndpointsAndProtocolHooksAreValidatedAtCompileTime(t *testing.T) {
	removed := routingTestPluginSource(
		"removed-endpoint",
		0,
		`["model"]`,
		`endpoints: [{method: "POST", path: "/v1/chat/completions", protocol: "chat"}],`,
		routingProtocolExport("chat"),
	)
	_, err := CompilePlugin(removed, Options{})
	require.ErrorContains(t, err, "endpoints is no longer supported")

	unknown := routingTestPluginSource("unknown-protocol", 0, `["model"]`, `protocols: ["chat"],`, ``)
	_, err = CompilePlugin(unknown, Options{})
	require.ErrorContains(t, err, `protocol "chat" is unknown`)

	missingHook := routingTestPluginSource(
		"bad-protocol",
		0,
		`["model"]`,
		`protocols: ["openai_responses"],`,
		`export const protocols = {openai_responses: {
			decodeRequest: function() { return {}; },
			renderEvents: function() { return {events: [], done: false}; }
		}};`,
	)
	_, err = CompilePlugin(missingHook, Options{})
	require.ErrorContains(t, err, `plugin bad-protocol protocol "openai_responses" must declare supports; replace the bare string with {name: "openai_responses", supports: [...]} choosing from "stream", "sync", "background"`)

	for _, removedExport := range []string{"renderers", "renderError", "resolveRequest"} {
		t.Run("removed export "+removedExport, func(t *testing.T) {
			source := routingTestPluginSource("removed-export", 0, `["model"]`, "", `export const `+removedExport+` = {};`)
			_, compileErr := CompilePlugin(source, Options{})
			require.ErrorContains(t, compileErr, `export "`+removedExport+`" is no longer supported`)
		})
	}

	t.Run("removed route renderer", func(t *testing.T) {
		source := routingTestPluginSource(
			"removed-route-renderer", 0, `["model"]`,
			`routes: [{method:"GET",path:"/vendor/:task_id",type:"query",render:"show",renderer:"legacy"}],`,
			`export const native = {show: function(ctx, task) { return task; }};`,
		)
		_, compileErr := CompilePlugin(source, Options{})
		require.ErrorContains(t, compileErr, "field renderer is no longer supported")
	})
}

func TestRegistryRejectsPrototypeInheritedHooks(t *testing.T) {
	for _, member := range []string{"constructor", "toString", "__proto__"} {
		t.Run("native "+member, func(t *testing.T) {
			source := routingTestPluginSource(
				"inherited-renderer",
				0,
				`["model"]`,
				fmt.Sprintf(`routes: [{method: "GET", path: "/vendor/jobs/:task_id", type: "query", render: %q}],`, member),
				`const nativePrototype = {
					constructor: function(task) { return task; },
					toString: function(task) { return task; },
					["__proto__"]: function(task) { return task; },
				};
				export const native = Object.create(nativePrototype);`,
			)

			_, err := CompilePlugin(source, Options{})
			require.ErrorContains(t, err, fmt.Sprintf(`references missing native render %q`, member))
		})
	}

	t.Run("protocol object", func(t *testing.T) {
		source := routingTestPluginSource(
			"inherited-protocol",
			0,
			`["model"]`,
			`protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],`,
			`const protocol = {
				decodeRequest: function(ctx) { return ctx; },
				renderEvents: function() { return {events: [], state: null, done: false}; },
				renderFinal: function(ctx, task) { return task; },
			};
			export const protocols = Object.create({openai_responses: protocol});`,
		)

		_, err := CompilePlugin(source, Options{})
		require.ErrorContains(t, err, `protocol "openai_responses" is missing hook "decodeRequest"`)
	})

	t.Run("protocol hook", func(t *testing.T) {
		source := routingTestPluginSource(
			"inherited-protocol-hook",
			0,
			`["model"]`,
			`protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],`,
			`const protocolPrototype = {
				decodeRequest: function(ctx) { return ctx; },
				renderEvents: function() { return {events: [], state: null, done: false}; },
				renderFinal: function(ctx, task) { return task; },
			};
			export const protocols = {openai_responses: Object.create(protocolPrototype)};`,
		)

		_, err := CompilePlugin(source, Options{})
		require.ErrorContains(t, err, `protocol "openai_responses" is missing hook "decodeRequest"`)
	})
}

func TestMetaDecoderRejectsLossyOrUnknownRoutingFields(t *testing.T) {
	tests := []struct {
		name          string
		metaFields    string
		expectedError string
	}{
		{
			name:          "fractional channel type",
			metaFields:    `channelTypes: [50.5],`,
			expectedError: "channelTypes element 1 must be an integer",
		},
		{
			name:          "non-string model",
			metaFields:    `models: ["model", 2],`,
			expectedError: "models must be an array of strings",
		},
		{
			name:          "unknown route field",
			metaFields:    `routes: [{method: "POST", path: "/vendor/jobs", type: "submit", auth: false}],`,
			expectedError: `unknown field "auth"`,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			source := fmt.Sprintf(`
export const meta = {
	apiVersion: 1, key: "strict-meta", name: "Strict", version: "1.0.0",
	author: {name: "Test"},
	models: ["model"], fetchMode: "per_task", %s
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
export function resolveRequest() { return {kind: "submit", model: "model"}; }
`, testCase.metaFields)
			_, err := CompilePlugin(source, Options{})
			require.ErrorContains(t, err, testCase.expectedError)
		})
	}
}

func TestProtocolHookInspectionIsDeadlineBounded(t *testing.T) {
	source := `
export const meta = {
	apiVersion: 1, key: "getter-timeout", name: "Getter", version: "1.0.0",
	author: {name: "Test"},
	models: ["model"], fetchMode: "per_task",
	protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
export const protocols = {
	get openai_responses() { while (true) {} }
};
`
	_, err := CompilePlugin(source, Options{Timeout: 20 * time.Millisecond})
	require.ErrorContains(t, err, "inspection interrupted")
}

func TestReservedNamespaceChecksUseSegmentBoundaries(t *testing.T) {
	meta := Meta{
		APIVersion: 1,
		Key:        "apiary",
		Name:       "Apiary",
		Version:    "1.0.0",
		Author:     AuthorMeta{Name: "Test"},
		Models:     []string{"model"},
		FetchMode:  "per_task",
		Routes:     []Route{{Method: "POST", Path: "/apiary/jobs", Type: RouteTypeSubmit, Decode: "decode", Render: "render"}},
	}
	require.NoError(t, ValidateV1Meta(meta))
}

func TestResolveRouteActionPrefersResolvedAction(t *testing.T) {
	route := Route{Action: "manifest-action"}
	assert.Equal(t, "hook-action", ResolveRouteAction(route, "hook-action"))
	assert.Equal(t, "manifest-action", ResolveRouteAction(route, ""))
}
