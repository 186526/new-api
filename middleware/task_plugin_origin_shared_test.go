package middleware

import (
	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSharedChannelOriginRequiresUnambiguousPlatform(t *testing.T) {
	setupOriginTaskDB(t)
	channel := insertOriginTaskChannel(t, common.ChannelStatusEnabled)
	insertOriginOwnedTask(t, "original", 42, channel.Id, "54")
	registry := jsplugin.NewRegistry()
	alpha := &jsplugin.LoadedPlugin{Meta: jsplugin.Meta{Key: "alpha", ChannelTypes: []int{constant.ChannelTypeDoubaoVideo}}}
	beta := &jsplugin.LoadedPlugin{Meta: jsplugin.Meta{Key: "beta", ChannelTypes: []int{constant.ChannelTypeDoubaoVideo}}}
	require.NoError(t, registry.ReplaceOverrides([]*jsplugin.LoadedPlugin{alpha, beta}))
	ctx := originTaskTestContext(42)
	ctx.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: registry.Generation(), Plugin: alpha})
	require.NoError(t, registry.ReplaceOverrides([]*jsplugin.LoadedPlugin{alpha}))
	problem := applyOriginTaskIntent(ctx, map[string]any{"originTaskIds": []string{"original"}}, alpha.Meta)
	require.NotNil(t, problem)
	require.Equal(t, "origin_task_platform_mismatch", problem.Code)
	_, pinned := resolvedOriginPin(ctx)
	require.False(t, pinned)
}
