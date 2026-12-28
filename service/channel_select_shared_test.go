package service

import (
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSharedChannelFiltersIncludeOnlyPinnedCandidates(t *testing.T) {
	registry := jsplugin.NewRegistry()
	_, err := registry.Register(channelSelectTaskPluginSource("alpha", constant.ChannelTypeZhipu), jsplugin.Options{})
	require.NoError(t, err)
	for _, key := range []string{"gamma", "beta"} {
		_, err = registry.Register(channelSelectEndpointPluginSource(key, constant.ChannelTypeZhipu), jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	ctx, _ := gin.CreateTestContext(nil)
	ctx.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
		Generation: generation, Plugin: candidates[1].Plugin, Candidates: candidates,
	})
	AppendTaskPluginIdentityFilter(ctx, "gamma")
	filters := GetChannelConstraints(ctx).Filters
	require.Len(t, filters, 1)
	require.Equal(t, []int{constant.ChannelTypeZhipu}, filters[0].TaskPluginChannelTypes)
	require.Equal(t, []string{"beta", "gamma"}, filters[0].TaskPluginKeys)
}
