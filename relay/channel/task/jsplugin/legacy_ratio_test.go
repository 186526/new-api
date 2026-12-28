package jsplugin

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestLegacyVideoRatio(t *testing.T) {
	facts := map[string]any{"size": "1792x1024", "resolution": "4k"}
	models := []string{"veo-3.1-fast-generate", "alias"}
	ratios := map[string]float64{"seconds": 8}
	applyLegacyVideoRatio("third-party", models, facts, ratios)
	require.Len(t, ratios, 1)
	applyLegacyVideoRatio("vertex-ai", models, facts, ratios)
	require.Equal(t, 2.333333, ratios["resolution"])
	require.NotContains(t, ratios, "size")
	applyLegacyVideoRatio("sora", models, facts, ratios)
	require.Equal(t, 1.666667, ratios["size"])
	require.Equal(t, "1792x1024", facts["size"])
}
