package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// relayRetryAutoGroupGateway serves the retry model through an Auto token whose
// two groups both point at the same upstream: two channels in "default" and one
// in "vip". Cross-group retry is on, so the first group is used up before the
// request moves to the second one.
func relayRetryAutoGroupGateway(t *testing.T, upstreamURL string) (*httptest.Server, string) {
	t.Helper()
	_, token := setupResponsesWSRequestTest(t)
	disableRelayRetryPerfMetrics(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.UserSubscription{}))

	previousGroups := setting.UserUsableGroups2JSONString()
	previousRatios := ratio_setting.GetModelRatioCopy()
	previousCount := constant.CountToken
	previousLogConsume := common.LogConsumeEnabled
	previousRetries := common.RetryTimes
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	previousHeader := common.RelayResponseHeaderTimeout
	previousHeaderRetry := common.RelayResponseHeaderTimeoutRetry
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousGroups))
		ratios, err := json.Marshal(previousRatios)
		if err == nil {
			_ = ratio_setting.UpdateModelRatioByJSONString(string(ratios))
		}
		constant.CountToken = previousCount
		common.LogConsumeEnabled = previousLogConsume
		common.RetryTimes = previousRetries
		common.AutomaticDisableChannelEnabled = previousAutoDisable
		common.RelayResponseHeaderTimeout = previousHeader
		common.RelayResponseHeaderTimeoutRetry = previousHeaderRetry
	})

	// The token group must be a usable group of the user, and every Auto group
	// must carry a group ratio.
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP","auto":"Auto"}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"`+relayRetryModel+`":0}`))
	constant.CountToken = false
	common.LogConsumeEnabled = false
	common.AutomaticDisableChannelEnabled = true
	// The first attempt of a channel waits the channel's five seconds; a later
	// attempt waits the global retry second. The upstream answers only its third
	// attempt, after a delay longer than the retry wait, so a crossing attempt
	// that wrongly takes the first-attempt budget would let it answer 200. The
	// channel value keeps the fixture independent of whether the default HTTP
	// client was initialized, because the fallback to http.DefaultClient would
	// otherwise ignore the globals below.
	common.RetryTimes = 1
	common.RelayResponseHeaderTimeout = 1
	common.RelayResponseHeaderTimeoutRetry = 1

	require.NoError(t, db.Model(token).Updates(map[string]any{
		"group":             "auto",
		"cross_group_retry": true,
		"auto_groups":       `["default","vip"]`,
	}).Error)

	for index, group := range []string{"default", "default", "vip"} {
		baseURL := upstreamURL
		channel := &model.Channel{
			Name: fmt.Sprintf("relay-retry-auto-%d", index), Type: constant.ChannelTypeOpenAI, Key: "relay-retry-key",
			Status: common.ChannelStatusEnabled, Models: relayRetryModel, Group: group,
			BaseURL: &baseURL,
		}
		channel.SetSetting(dto.ChannelSettings{ResponseHeaderTimeoutSeconds: 5})
		require.NoError(t, db.Create(channel).Error)
		require.NoError(t, db.Create(&model.Ability{ChannelId: channel.Id, Model: relayRetryModel, Group: group, Enabled: true}).Error)
	}

	engine := gin.New()
	engine.Use(middleware.BodyStorageCleanup())
	engine.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		Relay(c, types.RelayFormatOpenAI)
	})
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)
	return gateway, token.Key
}

// A retry that crosses into the next Auto group keeps the shorter header wait
// of a later attempt. The retry counter restarts inside the new group, so sizing
// the wait from it would hand the crossing attempt the first-attempt budget and
// the slow upstream would answer 200 after the request should have given up.
func TestRelayRetryCrossGroupKeepsTheRetryHeaderBudget(t *testing.T) {
	upstream := newRelayRetryUpstream(t, func(attempt int32, w http.ResponseWriter, _ *http.Request) {
		if attempt < 3 {
			relayRetryFailure(w, http.StatusInternalServerError)
			return
		}
		time.Sleep(1500 * time.Millisecond)
		relayRetryAnswer(w)
	})
	gateway, tokenKey := relayRetryAutoGroupGateway(t, upstream.server.URL)

	status, payload := postRelayRetry(t, gateway.URL, tokenKey)

	assert.NotEqual(t, http.StatusOK, status, "a later attempt waits one second, so the slow upstream is cut off: %s", payload)
	assert.Equal(t, int32(3), upstream.attempts.Load(), "two failures in the first group and one cut-off attempt in the second")
}
