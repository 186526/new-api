package service

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/upstreamhealth"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHealthWeightingOnlyEligiblePriority(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const name = "routing-test"
	for id := 7001; id <= 7004; id++ {
		createChannelSelectAutoGroupsChannel(t, db, id, "vip", name)
	}
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 7004).Update("priority", -1).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 7004).Update("priority", -1).Error)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 7001).Update("model_mapping", `{"routing-test":"mapped-model"}`).Error)
	model.InitChannelCache()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	for range 20 {
		upstreamhealth.Record(t.Context(), upstreamhealth.Route{ChannelID: 7001, Model: "mapped-model", Protocol: "claude"}, "empty", 0)
	}
	filter := []dto.ChannelFilter{{Kind: dto.FilterExcludedChannels, ExcludedChannelIDs: []int{7003}}}
	for _, memory := range []bool{true, false} {
		common.MemoryCacheEnabled = memory
		called := false
		weighting := model.ChannelWeighting(func(channels []*model.Channel) map[int]float64 {
			called = true
			weights := healthWeights(ctx, name, HealthProtocol(ctx.Request.URL.Path))(channels)
			require.Equal(t, map[int]float64{7001: .1, 7002: 1}, weights)
			require.Equal(t, 1., healthWeights(ctx, name, "openai")(channels)[7001])
			return weights
		})
		selected, err := weighting.Choose("vip", name, 0, filter)
		require.NoError(t, err)
		require.True(t, called)
		require.Contains(t, []int{7001, 7002}, selected.Id)
		selected, err = weighting.Choose("vip", name, 1, filter)
		require.NoError(t, err)
		require.Equal(t, 7004, selected.Id)
	}
}

func TestHealthMistralLedgerBoundary(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	channel := &model.Channel{Id: 961, Key: "test", Type: constant.ChannelTypeMistral}
	route := upstreamhealth.Route{ChannelID: 961, Protocol: "openai", Model: "mistral"}
	require.Equal(t, "api", HealthCandidate(ctx, channel, route).Ledger)
	channel.Setting = common.GetPointer(`{"mistral_billing_ledger":"vibe"}`)
	require.Empty(t, HealthCandidate(ctx, channel, route).Account)
	ctx.Request.Header.Set("User-Agent", constant.MistralVibeUserAgent)
	require.Equal(t, "vibe", HealthCandidate(ctx, channel, route).Ledger)
	channel.Setting = common.GetPointer(`{"pass_through_body_enabled":true}`)
	require.Empty(t, HealthCandidate(ctx, channel, route).Account)
}

func TestHealthZeroWeightReport(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const name = "health-zero"
	createChannelSelectAutoGroupsChannel(t, db, 7011, "vip", name)
	createChannelSelectAutoGroupsChannel(t, db, 7012, "vip", name)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 7011).Updates(map[string]any{
		"weight": 0, "model_mapping": `{"health-zero":"mapped"}`,
	}).Error)
	model.InitChannelCache()
	channel, err := model.CacheGetChannel(7011)
	require.NoError(t, err)
	require.Zero(t, HealthBaseWeight(channel, "mapped"))
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 7012).Update("priority", -1).Error)
	model.InitChannelCache()
	require.Equal(t, 100., HealthBaseWeight(channel, "mapped"))
	common.MemoryCacheEnabled = false
	require.Equal(t, 10., HealthBaseWeight(channel, "mapped"))
}
