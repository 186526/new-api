package jsplugin

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFailedFactoryRetainsPublishedPlugin(t *testing.T) {
	registry := NewRegistry()
	require.NoError(t, registerTestPlugin(registry, "1.0.0", true))
	previous := registry.Generation()
	registry.RecordFactoryError("test", errors.New("worker closed"))
	registry.RefreshFactories(false, func(key string) (string, error) {
		require.Equal(t, "test", key)
		return "export const broken =", nil
	})
	require.Same(t, previous, registry.Generation())
	require.NotEmpty(t, registry.RoutingStatus().Errors["test"])
	require.NoError(t, registerTestPlugin(registry, "2.0.0", true))
	require.Empty(t, registry.FailedFactories())
	require.Empty(t, registry.RoutingErrors())
}
