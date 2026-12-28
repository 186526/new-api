package model

import (
	"testing"

	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/stretchr/testify/require"
)

func TestPausedChannelExcluded(t *testing.T) {
	policy := gatewaypolicy.Get()
	defer gatewaypolicy.Publish(policy)
	policy.HealthEWMA = true
	gatewaypolicy.Publish(policy)
	routes := []ChannelRouteAbility{{Channel: &Channel{Id: 1}, Weight: 100}, {Channel: &Channel{Id: 2}, Weight: 10}}
	weights := ChannelWeighting(func([]*Channel) map[int]float64 { return map[int]float64{1: 0} })
	for _, memory := range []bool{false, true} {
		require.Equal(t, -1, weights.draw(routes[:1], memory))
		require.Equal(t, 1, weights.draw(routes, memory))
		require.Zero(t, ChannelWeighting(nil).draw(routes[:1], memory))
	}
}
