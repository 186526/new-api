package service

import (
	"net/http/httptest"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service/upstreamhealth"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func trafficRoute(t *testing.T) (*RetryParam, gatewaypolicy.TrafficExperiment) {
	t.Helper()
	db := setupChannelSelectAutoGroupsTest(t)
	name := t.Name() + common.GetUUID()
	previous := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(previous) })
	for _, id := range []int{7013, 7014, 7015} {
		createChannelSelectAutoGroupsChannel(t, db, id, "vip", name)
	}
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 7015).Update("priority", -1).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 7015).Update("priority", -1).Error)
	model.InitChannelCache()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	ctx.Set("id", 77)
	ctx.Set("token_id", 8)
	ctx.Set("gateway_scoped_session", "stable")
	param := &RetryParam{Ctx: ctx, TokenGroup: "vip", ModelName: name, RequestPath: "/v1/messages", Retry: new(int)}
	return param, gatewaypolicy.TrafficExperiment{Version: "v1", Mode: "canary", Percent: 100, Model: name, ChannelID: 7013, UserID: 77, TokenID: 8, Group: "vip"}
}

func TestTrafficEWMASkipsPausedPriority(t *testing.T) {
	param, experiment := trafficRoute(t)
	policy := gatewaypolicy.Defaults()
	policy.HealthEWMA = true
	policy.Experiments = []gatewaypolicy.TrafficExperiment{experiment}
	gatewaypolicy.Publish(policy)
	for _, id := range []int{7013, 7014} {
		for range 5 {
			upstreamhealth.Record(t.Context(), upstreamhealth.Route{ChannelID: id, Model: param.ModelName, Protocol: "claude"}, "empty", 0)
		}
	}
	for _, memory := range []bool{true, false} {
		common.MemoryCacheEnabled = memory
		for _, retry := range []int{0, 1} {
			param.Retry = &retry
			selected, _, err := CacheGetRandomSatisfiedChannel(param)
			require.NoError(t, err)
			require.NotNil(t, selected)
			require.Equal(t, 7015, selected.Id)
		}
		*param.Retry = 1
		param.AttemptedChannelIDs = []int{7015}
		selected, _, err := CacheGetRandomSatisfiedChannel(param)
		require.NoError(t, err)
		require.Nil(t, selected)
		param.AttemptedChannelIDs = nil
	}
}

func TestTrafficCanaryOnlyOnFirstEligibleRoute(t *testing.T) {
	param, experiment := trafficRoute(t)
	policy := gatewaypolicy.Defaults()
	for _, memory := range []bool{true, false} {
		common.MemoryCacheEnabled = memory
		for _, health := range []bool{true, false} {
			policy.Health = health
			policy.Experiments = []gatewaypolicy.TrafficExperiment{experiment}
			gatewaypolicy.Publish(policy)
			*param.Retry = 0
			param.AttemptedChannelIDs = nil
			for range 12 {
				selected, _, err := CacheGetRandomSatisfiedChannel(param)
				require.NoError(t, err)
				require.NotNil(t, selected)
				require.Equal(t, experiment.ChannelID, selected.Id)
			}
			param.AttemptedChannelIDs = []int{experiment.ChannelID}
			*param.Retry = 1
			selected, _, err := CacheGetRandomSatisfiedChannel(param)
			require.NoError(t, err)
			require.NotNil(t, selected)
			require.NotEqual(t, experiment.ChannelID, selected.Id)
		}
	}
}
