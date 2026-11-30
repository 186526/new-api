package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupEndpointSupportTest(t *testing.T) {
	t.Helper()
	originalDB := model.DB
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.Channel{}))
	model.DB = database
	t.Cleanup(func() { model.DB = originalDB })
}

func endpointSupportTestChannel(t *testing.T, channelType int, status int, models string) *model.Channel {
	t.Helper()
	channel := &model.Channel{Type: channelType, Status: status, Models: models, Name: "endpoint-support-test", Key: "sk-test"}
	require.NoError(t, model.DB.Create(channel).Error)
	return channel
}

// performEndpointSupportRequest runs handler on a request built from method,
// target and body, and answers with the recorder the handler wrote to.
func performEndpointSupportRequest(t *testing.T, method, target, body string, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(method, target, strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	handler(ctx)
	return recorder
}

func decodeEndpointSupportBody(t *testing.T, recorder *httptest.ResponseRecorder, data any) bool {
	t.Helper()
	var response struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	if data != nil && len(response.Data) > 0 {
		require.NoError(t, json.Unmarshal(response.Data, data))
	}
	return response.Success
}

func TestGetChannelEndpointSupportReportsTheBridgeTable(t *testing.T) {
	setupEndpointSupportTest(t)
	codex := endpointSupportTestChannel(t, constant.ChannelTypeCodex, common.ChannelStatusEnabled, "gpt-5-codex")

	target := "/api/channel/endpoint-support?channelId=" + strconv.Itoa(codex.Id)
	recorder := performEndpointSupportRequest(t, http.MethodGet, target, "", GetChannelEndpointSupport)

	var support channelEndpointSupport
	require.True(t, decodeEndpointSupportBody(t, recorder, &support))
	assert.Equal(t, codex.Id, support.ChannelID)
	assert.Equal(t, constant.ChannelTypeCodex, support.ChannelType)
	// The Codex adaptor refuses Chat Completions itself, but the protocol bridge
	// converts the request into the Responses body it does serve, so the endpoint
	// the operator sees is the one the gateway forwards.
	assert.True(t, support.Chat)
	assert.True(t, support.Responses)
	assert.True(t, support.Claude)
	assert.True(t, support.Gemini)
}

// A channel with no native relay format has nothing for the bridge to convert
// to, so the endpoint reports every cell false and the operator sees the same
// refusal the relay applies.
func TestGetChannelEndpointSupportReportsNoProtocolsWithoutANativeFormat(t *testing.T) {
	setupEndpointSupportTest(t)
	moka := endpointSupportTestChannel(t, constant.ChannelTypeMokaAI, common.ChannelStatusEnabled, "m3e-base")

	target := "/api/channel/endpoint-support?channelId=" + strconv.Itoa(moka.Id)
	recorder := performEndpointSupportRequest(t, http.MethodGet, target, "", GetChannelEndpointSupport)

	var support channelEndpointSupport
	require.True(t, decodeEndpointSupportBody(t, recorder, &support))
	assert.False(t, support.Chat)
	assert.False(t, support.Responses)
	assert.False(t, support.Claude)
	assert.False(t, support.Gemini)
}

func TestGetChannelEndpointSupportRejectsAnUnknownChannel(t *testing.T) {
	setupEndpointSupportTest(t)
	recorder := performEndpointSupportRequest(t, http.MethodGet, "/api/channel/endpoint-support?channelId=9999", "", GetChannelEndpointSupport)

	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.False(t, decodeEndpointSupportBody(t, recorder, nil))
}

func TestGetChannelEndpointSupportRejectsAMissingChannelID(t *testing.T) {
	setupEndpointSupportTest(t)
	recorder := performEndpointSupportRequest(t, http.MethodGet, "/api/channel/endpoint-support", "", GetChannelEndpointSupport)

	assert.False(t, decodeEndpointSupportBody(t, recorder, nil))
}

func setCoveragePolicy(t *testing.T, policy model_setting.ChatCompletionsToResponsesPolicy) {
	t.Helper()
	settings := model_setting.GetGlobalSettings()
	previous := settings.ChatCompletionsToResponsesPolicy
	settings.ChatCompletionsToResponsesPolicy = policy
	t.Cleanup(func() { settings.ChatCompletionsToResponsesPolicy = previous })
}

func countCoverage(t *testing.T, body string) (bool, service.ChatResponsesCoverage) {
	t.Helper()
	recorder := performEndpointSupportRequest(t, http.MethodPost, "/api/channel/chat-responses-coverage", body, CountChatResponsesCoverage)
	var coverage service.ChatResponsesCoverage
	success := decodeEndpointSupportBody(t, recorder, &coverage)
	return success, coverage
}

func TestCountChatResponsesCoverageCountsAnAllChannelsPolicy(t *testing.T) {
	setupEndpointSupportTest(t)
	setCoveragePolicy(t, model_setting.ChatCompletionsToResponsesPolicy{})
	endpointSupportTestChannel(t, constant.ChannelTypeOpenAI, common.ChannelStatusEnabled, "gpt-4o,gpt-4o-mini")
	endpointSupportTestChannel(t, constant.ChannelTypeDeepSeek, common.ChannelStatusEnabled, "deepseek-chat")
	endpointSupportTestChannel(t, constant.ChannelTypeMistral, common.ChannelStatusEnabled, "mistral-large")
	endpointSupportTestChannel(t, constant.ChannelTypeMistral, common.ChannelStatusManuallyDisabled, "mistral-large")

	success, coverage := countCoverage(t, `{"enabled":true,"all_channels":true,"model_patterns":[".*"]}`)

	require.True(t, success)
	assert.Equal(t, service.ChatResponsesCoverage{
		TotalChannels:      3,
		UpgradeChannels:    2,
		PolicyOnlyChannels: 1,
		SkippedChannels:    0,
	}, coverage, "the disabled Mistral channel is outside every count")
}

func TestCountChatResponsesCoverageCountsAChannelIDWhitelist(t *testing.T) {
	setupEndpointSupportTest(t)
	setCoveragePolicy(t, model_setting.ChatCompletionsToResponsesPolicy{})
	matched := endpointSupportTestChannel(t, constant.ChannelTypeOpenAI, common.ChannelStatusEnabled, "gpt-4o")
	endpointSupportTestChannel(t, constant.ChannelTypeOpenAI, common.ChannelStatusEnabled, "gpt-4o-mini")
	endpointSupportTestChannel(t, constant.ChannelTypeMistral, common.ChannelStatusEnabled, "mistral-large")

	body := `{"enabled":true,"all_channels":false,"channel_ids":[` + strconv.Itoa(matched.Id) + `],"model_patterns":["^gpt-4o$"]}`
	success, coverage := countCoverage(t, body)

	require.True(t, success)
	assert.Equal(t, service.ChatResponsesCoverage{
		TotalChannels:      3,
		UpgradeChannels:    1,
		PolicyOnlyChannels: 0,
		SkippedChannels:    2,
	}, coverage)
}

func TestCountChatResponsesCoverageFallsBackToTheSavedPolicy(t *testing.T) {
	setupEndpointSupportTest(t)
	setCoveragePolicy(t, model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       true,
		AllChannels:   true,
		ModelPatterns: []string{"^gpt-4o$"},
	})
	endpointSupportTestChannel(t, constant.ChannelTypeOpenAI, common.ChannelStatusEnabled, "gpt-4o")
	endpointSupportTestChannel(t, constant.ChannelTypeMistral, common.ChannelStatusEnabled, "mistral-large")

	success, coverage := countCoverage(t, `{"model_patterns":["^mistral"]}`)

	require.True(t, success)
	assert.Equal(t, 0, coverage.UpgradeChannels, "the draft pattern no longer matches the GPT channel")
	assert.Equal(t, 1, coverage.PolicyOnlyChannels, "enabled and all_channels keep their saved values")
	assert.Equal(t, 1, coverage.SkippedChannels)
}

func TestCountChatResponsesCoverageCountsAnEmptyBodyAsTheSavedPolicy(t *testing.T) {
	setupEndpointSupportTest(t)
	setCoveragePolicy(t, model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       true,
		AllChannels:   true,
		ModelPatterns: []string{".*"},
	})
	endpointSupportTestChannel(t, constant.ChannelTypeOpenAI, common.ChannelStatusEnabled, "gpt-4o")
	endpointSupportTestChannel(t, constant.ChannelTypeMistral, common.ChannelStatusEnabled, "mistral-large")

	success, coverage := countCoverage(t, "")

	require.True(t, success)
	assert.Equal(t, service.ChatResponsesCoverage{
		TotalChannels:      2,
		UpgradeChannels:    1,
		PolicyOnlyChannels: 1,
		SkippedChannels:    0,
	}, coverage, "an absent body counts the saved policy")
}

func TestCountChatResponsesCoveragePutsAdvancedCustomInPolicyOnly(t *testing.T) {
	setupEndpointSupportTest(t)
	setCoveragePolicy(t, model_setting.ChatCompletionsToResponsesPolicy{})
	endpointSupportTestChannel(t, constant.ChannelTypeAdvancedCustom, common.ChannelStatusEnabled, "custom-model")

	success, coverage := countCoverage(t, `{"enabled":true,"all_channels":true,"model_patterns":[".*"]}`)

	require.True(t, success)
	assert.Equal(t, service.ChatResponsesCoverage{
		TotalChannels:      1,
		UpgradeChannels:    0,
		PolicyOnlyChannels: 1,
		SkippedChannels:    0,
	}, coverage, "whether an advancedcustom channel converts depends on the route, so it cannot be counted as upgrading")
}

func TestCountChatResponsesCoverageRejectsMalformedPolicy(t *testing.T) {
	setupEndpointSupportTest(t)
	success, _ := countCoverage(t, `{"enabled":`)
	assert.False(t, success)
}
