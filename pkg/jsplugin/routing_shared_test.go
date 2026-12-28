package jsplugin

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLocalizedFactoryNameSnapshotAndDisabledLookup(t *testing.T) {
	registry := NewRegistry()
	plugin, err := registry.RegisterFactory(routingTestPluginSource("localized", 0, `["model"]`, `name:{en:" English ","zh-cn":"中文"},`, ""), Options{})
	require.NoError(t, err)
	snapshot := registry.Snapshot()
	require.Equal(t, "English", snapshot.Factory[0].Name)
	snapshot.Factory[0].NameI18n["zh-CN"] = "changed"
	require.Equal(t, "中文", plugin.Meta.NameI18n["zh-CN"])
	registry.SetEnabled(false)
	_, visible := registry.Get("localized")
	require.False(t, visible)
	hidden, found := registry.GetIgnoringMasterSwitch("localized")
	require.True(t, found)
	require.Same(t, plugin, hidden)
	registry.SetDisabledFactoryKeys([]string{"localized"})
	_, found = registry.GetIgnoringMasterSwitch("localized")
	require.False(t, found)
	registry.SetEnabled(true)
	require.True(t, registry.Generation().FactoryKey("localized"))
	_, found = registry.Get("localized")
	require.False(t, found)
}

func TestSharedQueryRequiresSameSource(t *testing.T) {
	query := func(path, param string) RouteBinding {
		return RouteBinding{Route: Route{Method: "GET", Type: RouteTypeQuery, Path: path, TaskIDParam: param}}
	}
	path := query("/media/:task_id/:key", "task_id")
	require.True(t, path.SharesQuery(query("/media/:id/:name", "id")))
	require.False(t, path.SharesQuery(query("/media/:id/:name", "name")))
	require.False(t, query("/media", "task_id").SharesQuery(query("/media", "id")))
	pinned := path
	pinned.Pinned = true
	require.False(t, path.SharesQuery(pinned))
}

func TestRegistrySharedModeRetainsPinnedExclusiveGeneration(t *testing.T) {
	registry := NewLegacyRegistry()
	alpha := mustCompileRoutingPlugin(t, "alpha", 26, `["first"]`, "", "")
	beta := mustCompileRoutingPlugin(t, "beta", 26, `["second"]`, "", "")
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{alpha}))
	old := registry.Generation()
	require.Error(t, PreflightRoutingConflict(old, beta))
	require.NoError(t, registry.EnableSharedRouting())
	require.NoError(t, PreflightRoutingConflict(registry.Generation(), beta))
	require.NoError(t, registry.ReplaceOverrides([]*LoadedPlugin{beta, alpha}))
	require.Equal(t, []*LoadedPlugin{alpha, beta}, registry.PluginsByChannelType(26))
	require.Equal(t, []*LoadedPlugin{alpha}, old.PluginsByChannelType(26))
	_, found := registry.GetByChannelType(26)
	require.False(t, found)
}
