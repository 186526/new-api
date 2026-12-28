package jsplugin

import (
	"context"
	"fmt"
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistryNoOpMutationsKeepCurrentGeneration(t *testing.T) {
	registry := NewRegistry()
	plugin := mustCompileRoutingPlugin(t, "stable-generation", 0, `["model"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{plugin}))
	current := registry.Generation()

	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{plugin}))
	assert.Same(t, current, registry.Generation())

	require.NoError(t, registry.Unregister("missing"))
	assert.Same(t, current, registry.Generation())
}

func TestAdjacentNodeGenerationsKeepPinnedPluginExecutable(t *testing.T) {
	compileVersion := func(version string) *LoadedPlugin {
		source := fmt.Sprintf(`
export const meta = {
	apiVersion: 1, key: "adjacent-node", name: "Adjacent", version: %q,
	author: {name: "Test"},
	models: ["model"], fetchMode: "per_task"
};
export function buildSubmitRequest() { return {version: %q}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
`, version, version)
		plugin, err := CompilePlugin(source, Options{})
		require.NoError(t, err)
		return plugin
	}

	nodeA := NewRegistry()
	nodeB := NewRegistry()
	nodeAV1 := compileVersion("1.0.0")
	nodeBV1 := compileVersion("1.0.0")
	require.NoError(t, nodeA.ReplaceOverrides([]*LoadedPlugin{nodeAV1}))
	require.NoError(t, nodeB.ReplaceOverrides([]*LoadedPlugin{nodeBV1}))

	nodeAV2 := compileVersion("2.0.0")
	require.NoError(t, nodeA.ReplaceOverrides([]*LoadedPlugin{nodeAV2}))
	assert.Equal(t, nodeB.Generation().Number+1, nodeA.Generation().Number)

	pinned := PinnedPlugin{Generation: nodeB.Generation(), Plugin: nodeBV1}
	nodeBV2 := compileVersion("2.0.0")
	require.NoError(t, nodeB.ReplaceOverrides([]*LoadedPlugin{nodeBV2}))

	oldResult, err := pinned.Plugin.Engine.Call(context.Background(), "buildSubmitRequest")
	require.NoError(t, err)
	oldObject, ok := oldResult.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "1.0.0", oldObject["version"])
	current, ok := nodeB.Get("adjacent-node")
	require.True(t, ok)
	newResult, err := current.Engine.Call(context.Background(), "buildSubmitRequest")
	require.NoError(t, err)
	newObject, ok := newResult.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "2.0.0", newObject["version"])
	assert.Equal(t, uint64(1), pinned.Generation.Number)
	assert.Equal(t, uint64(2), nodeB.Generation().Number)
}

func TestRegistryReportsPartialAndFailedRebuildOutcomes(t *testing.T) {
	registry := NewLegacyRegistry()
	alpha := mustCompileRoutingPlugin(t, "outcome-alpha", 601, `["alpha"]`, "", "")
	beta := mustCompileRoutingPlugin(t, "outcome-beta", 601, `["beta"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{alpha, beta}))

	partial := registry.LastRebuildOutcome()
	assert.Equal(t, "partial", partial.Status)
	assert.Equal(t, registry.Generation().Number, partial.Generation)
	assert.Empty(t, partial.Error)

	err := registry.SetGenerationPreparer(func(_, _ *RoutingGeneration) (PreparedRoutingGeneration, error) {
		return PreparedRoutingGeneration{}, fmt.Errorf("runtime rebuild unavailable")
	})
	require.ErrorContains(t, err, "runtime rebuild unavailable")
	failed := registry.LastRebuildOutcome()
	assert.Equal(t, "failed", failed.Status)
	assert.Equal(t, registry.Generation().Number, failed.Generation)
	assert.Contains(t, failed.Error, "runtime rebuild unavailable")

	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{alpha}))
	success := registry.LastRebuildOutcome()
	assert.Equal(t, "success", success.Status)
	assert.Equal(t, registry.Generation().Number, success.Generation)
	assert.Empty(t, success.Error)
}

func TestRegistryExcludesConflictingPluginWithoutBlockingGeneration(t *testing.T) {
	tests := []struct {
		name          string
		first         *LoadedPlugin
		second        *LoadedPlugin
		expectedError string
	}{
		{
			name:          "legacy channel type",
			first:         mustCompileRoutingPlugin(t, "channel-alpha", 50, `["alpha"]`, "", ""),
			second:        mustCompileRoutingPlugin(t, "channel-beta", 50, `["beta"]`, "", ""),
			expectedError: "channelType 50 conflicts",
		},
		{
			name:          "overlapping channelTypes entry",
			first:         mustCompileRoutingPlugin(t, "channel-alpha", 0, `["alpha"]`, `channelTypes: [55, 1],`, ""),
			second:        mustCompileRoutingPlugin(t, "channel-beta", 0, `["beta"]`, `channelTypes: [1],`, ""),
			expectedError: "channelType 1 conflicts",
		},
		{
			name: "route shape",
			first: mustCompileRoutingPlugin(t, "route-alpha", 0, `["alpha"]`,
				`routes: [{method: "GET", path: "/vendor/jobs/:task_id", type: "query", render: "status"}],`,
				`export const native = {status: function(ctx, task) { return task; }};`),
			second: mustCompileRoutingPlugin(t, "route-beta", 0, `["beta"]`,
				`routes: [{method: "GET", path: "/vendor/jobs/:id", type: "query", render: "status", taskIdParam: "id"}],`,
				`export const native = {status: function(ctx, task) { return task; }};`),
			expectedError: "route GET /vendor/jobs/:id conflicts",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			registry := NewLegacyRegistry()
			require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{testCase.first}))
			before := registry.Generation()

			err := registry.ReplaceOverrides([]*LoadedPlugin{testCase.first, testCase.second})

			require.NoError(t, err)
			assert.Equal(t, before.Number+1, registry.Generation().Number)
			_, exists := registry.Get(testCase.second.Meta.Key)
			assert.False(t, exists)
			assert.Contains(t, registry.RoutingErrors()[testCase.second.Meta.Key], testCase.expectedError)
		})
	}
}

func TestRegistryRetainsIncumbentWhenUpdatedPluginConflicts(t *testing.T) {
	registry := NewLegacyRegistry()
	incumbent := mustCompileRoutingPlugin(t, "incumbent", 70, `["model-v1"]`, "", "")
	other := mustCompileRoutingPlugin(t, "other", 71, `["other-model"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{incumbent, other}))

	conflictingUpdate := mustCompileRoutingPlugin(t, "incumbent", 71, `["model-v2"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{conflictingUpdate, other}))

	active, ok := registry.Get("incumbent")
	require.True(t, ok)
	assert.Same(t, incumbent, active)
	assert.Same(t, conflictingUpdate, registry.OverridePlugins()["incumbent"])
	assert.Same(t, incumbent, registry.ActiveOverridePlugins()["incumbent"])
	require.Contains(t, registry.RoutingErrors(), "incumbent")

	fixedUpdate := mustCompileRoutingPlugin(t, "incumbent", 72, `["model-v2"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{fixedUpdate, other}))
	active, ok = registry.Get("incumbent")
	require.True(t, ok)
	assert.Same(t, fixedUpdate, active)
	assert.NotContains(t, registry.RoutingErrors(), "incumbent")
}

func TestRegistryAdmitsNewConflictsInDeterministicKeyOrder(t *testing.T) {
	registry := NewLegacyRegistry()
	alpha := mustCompileRoutingPlugin(t, "alpha", 80, `["alpha-model"]`, "", "")
	beta := mustCompileRoutingPlugin(t, "beta", 80, `["beta-model"]`, "", "")

	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{beta, alpha}))

	active, ok := registry.Get("alpha")
	require.True(t, ok)
	assert.Same(t, alpha, active)
	_, betaActive := registry.Get("beta")
	assert.False(t, betaActive)
	assert.Contains(t, registry.RoutingErrors()["beta"], "channelType 80 conflicts")
}

func TestRegistryPublishesHealthyUpdateAlongsideRejectedUpdate(t *testing.T) {
	registry := NewLegacyRegistry()
	healthyV1 := mustCompileRoutingPlugin(t, "healthy", 81, `["healthy-v1"]`, "", "")
	offenderV1 := mustCompileRoutingPlugin(t, "offender", 82, `["offender-v1"]`, "", "")
	owner := mustCompileRoutingPlugin(t, "owner", 83, `["owner"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{healthyV1, offenderV1, owner}))

	healthyV2 := mustCompileRoutingPlugin(t, "healthy", 84, `["healthy-v2"]`, "", "")
	offenderV2 := mustCompileRoutingPlugin(t, "offender", 83, `["offender-v2"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{healthyV2, offenderV2, owner}))

	activeHealthy, ok := registry.Get("healthy")
	require.True(t, ok)
	assert.Same(t, healthyV2, activeHealthy)
	activeOffender, ok := registry.Get("offender")
	require.True(t, ok)
	assert.Same(t, offenderV1, activeOffender)
	assert.Contains(t, registry.RoutingErrors()["offender"], "channelType 83 conflicts")
}

func TestRegistryAdmitsInterdependentUpdatesAsOneGeneration(t *testing.T) {
	tests := []struct {
		name       string
		firstType  int
		secondType int
	}{
		{name: "one update frees the type needed by another", firstType: 102, secondType: 103},
		{name: "two plugins swap types", firstType: 102, secondType: 101},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			registry := NewLegacyRegistry()
			firstV1 := mustCompileRoutingPlugin(t, "dependent-first", 101, `["first-v1"]`, "", "")
			secondV1 := mustCompileRoutingPlugin(t, "dependent-second", 102, `["second-v1"]`, "", "")
			require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{firstV1, secondV1}))

			firstV2 := mustCompileRoutingPlugin(t, "dependent-first", testCase.firstType, `["first-v2"]`, "", "")
			secondV2 := mustCompileRoutingPlugin(t, "dependent-second", testCase.secondType, `["second-v2"]`, "", "")
			require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{firstV2, secondV2}))

			activeFirst, ok := registry.Get("dependent-first")
			require.True(t, ok)
			assert.Same(t, firstV2, activeFirst)
			activeSecond, ok := registry.Get("dependent-second")
			require.True(t, ok)
			assert.Same(t, secondV2, activeSecond)
			assert.Empty(t, registry.RoutingErrors())
		})
	}
}

func TestRejectedUpdateDoesNotRestoreIncumbentAheadOfHealthyPeer(t *testing.T) {
	registry := NewLegacyRegistry()
	alphaV1 := mustCompileRoutingPlugin(t, "fallback-alpha", 111, `["alpha-v1"]`, "", "")
	betaV1 := mustCompileRoutingPlugin(t, "fallback-beta", 112, `["beta-v1"]`, "", "")
	owner := mustCompileRoutingPlugin(t, "fallback-owner", 113, `["owner"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{alphaV1, betaV1, owner}))

	alphaV2 := mustCompileRoutingPlugin(t, "fallback-alpha", 113, `["alpha-v2"]`, "", "")
	betaV2 := mustCompileRoutingPlugin(t, "fallback-beta", 111, `["beta-v2"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{alphaV2, betaV2, owner}))

	_, alphaActive := registry.Get("fallback-alpha")
	assert.False(t, alphaActive)
	activeBeta, ok := registry.Get("fallback-beta")
	require.True(t, ok)
	assert.Same(t, betaV2, activeBeta)
	activeOwner, ok := registry.Get("fallback-owner")
	require.True(t, ok)
	assert.Same(t, owner, activeOwner)
	assert.Contains(t, registry.RoutingErrors()["fallback-alpha"], "channelType 113 conflicts")
	assert.NotContains(t, registry.RoutingErrors(), "fallback-beta")
}

func TestRemovingOverrideNeverRetainsRemovedIncumbent(t *testing.T) {
	registry := NewLegacyRegistry()
	override := mustCompileRoutingPlugin(t, "fallback", 92, `["override"]`, "", "")
	owner := mustCompileRoutingPlugin(t, "owner", 91, `["owner"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{override, owner}))
	factory, err := registry.RegisterFactory(routingTestPluginSource("fallback", 91, `["factory"]`, "", ""), Options{})
	require.NoError(t, err)

	require.NoError(t, registry.Unregister("fallback"))

	_, fallbackActive := registry.Get("fallback")
	assert.False(t, fallbackActive)
	ownerActive, ok := registry.Get("owner")
	require.True(t, ok)
	assert.Same(t, owner, ownerActive)
	assert.NotContains(t, registry.OverridePlugins(), "fallback")
	assert.NotContains(t, registry.ActiveOverridePlugins(), "fallback")
	assert.Contains(t, registry.RoutingErrors()["fallback"], "channelType 91 conflicts")

	require.NoError(t, registry.Unregister("owner"))
	fallbackPlugin, ok := registry.Get("fallback")
	require.True(t, ok)
	assert.Same(t, factory, fallbackPlugin)
}

func TestRejectedNewOverrideRetainsFactoryIncumbent(t *testing.T) {
	registry := NewLegacyRegistry()
	factorySource := routingTestPluginSource("factory-fallback", 121, `["factory"]`, "", "")
	factory, err := registry.RegisterFactory(factorySource, Options{})
	require.NoError(t, err)
	owner := mustCompileRoutingPlugin(t, "factory-owner", 122, `["owner"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{owner}))

	conflictingOverride := mustCompileRoutingPlugin(t, "factory-fallback", 122, `["override"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{conflictingOverride, owner}))

	active, ok := registry.Get("factory-fallback")
	require.True(t, ok)
	assert.Same(t, factory, active)
	assert.Same(t, conflictingOverride, registry.OverridePlugins()["factory-fallback"])
	assert.NotContains(t, registry.ActiveOverridePlugins(), "factory-fallback")
	assert.Contains(t, registry.RoutingErrors()["factory-fallback"], "channelType 122 conflicts")
}

func TestGenericChannelTypesDoNotCreateLegacyIdentityConflicts(t *testing.T) {
	for _, channelType := range []int{0, constant.ChannelTypeTaskPlugin} {
		t.Run(fmt.Sprintf("channel_%d", channelType), func(t *testing.T) {
			registry := NewRegistry()
			first := mustCompileRoutingPlugin(t, "generic-alpha", channelType, `["alpha"]`, "", "")
			second := mustCompileRoutingPlugin(t, "generic-beta", channelType, `["beta"]`, "", "")

			require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{first, second}))
			_, found := registry.GetByChannelType(channelType)
			assert.False(t, found)
		})
	}
}
