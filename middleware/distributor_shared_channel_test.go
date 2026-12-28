package middleware

import (
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSharedChannelSelectsFirstPinnedCandidate(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"zulu", "alpha"} {
		_, err := registry.Register(distributorEndpointPluginSource(key, constant.ChannelTypeZhipu), jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	first, second := candidates[0].Plugin, candidates[1].Plugin
	require.Equal(t, "alpha", first.Meta.Key)
	require.NoError(t, registry.Unregister("zulu"))

	ctx, _ := gin.CreateTestContext(nil)
	channel := &model.Channel{Type: constant.ChannelTypeZhipu}
	ctx.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: second})
	require.True(t, channelMatchesExpectedTaskPlugin(ctx, channel, "zulu"))
	require.False(t, channelMatchesExpectedTaskPlugin(ctx, channel, "alpha"))
	ctx.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
		Generation: generation, Plugin: second, Candidates: candidates,
	})
	ctx.Set("expected_task_plugin_key", "zulu")
	require.False(t, channelMatchesExpectedTaskPlugin(ctx, channel, "unknown"))
	require.Nil(t, SetupContextForSelectedChannel(ctx, channel, "task-model"))
	require.Equal(t, "alpha", ctx.GetString("expected_task_plugin_key"))
	require.Same(t, first, ctx.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin)

	ctx.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
		Generation: generation, Plugin: second, Candidates: candidates[1:],
	})
	selected, ok := pinnedEndpointCandidateForChannel(ctx, channel, "zulu")
	require.True(t, ok)
	require.Same(t, second, selected.Plugin)
}
