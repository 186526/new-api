package controller

import (
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/stretchr/testify/require"
)

func TestSharedChannelDashboardUsesLivePluginModels(t *testing.T) {
	registry := jsplugin.NewRegistry()
	const channelType = constant.ChannelTypeZhipu
	alpha := &jsplugin.LoadedPlugin{Meta: jsplugin.Meta{
		Key: "alpha", ChannelTypes: []int{channelType}, Models: []string{"alpha-image", "both"},
	}}
	beta := &jsplugin.LoadedPlugin{Meta: jsplugin.Meta{
		Key: "beta", ChannelTypes: []int{channelType}, Models: []string{"both", "beta-video"},
	}}
	require.NoError(t, registry.ReplaceOverrides([]*jsplugin.LoadedPlugin{beta, alpha}))
	original := registry.Generation()
	models := dashboardModelsByChannel(original)
	require.Equal(t, []string{"alpha-image", "both", "beta-video"}, models[channelType])
	models[channelType][0] = "modified"
	require.Equal(t, "alpha-image", alpha.Meta.Models[0])

	require.NoError(t, registry.Unregister("alpha"))
	require.Equal(t, beta.Meta.Models, dashboardModelsByChannel(registry.Generation())[channelType])
	require.Equal(t, "alpha-image", dashboardModelsByChannel(original)[channelType][0])
	registry.SetEnabled(false)
	require.Equal(t, channelId2Models[channelType], dashboardModelsByChannel(registry.Generation())[channelType])
}
