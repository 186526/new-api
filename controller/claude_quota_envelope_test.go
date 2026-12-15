package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const claudeQuotaModel = "claude-quota-model"

// TestRelayAnswersAnExhaustedQuotaAsRateLimit covers a Messages client whose
// balance cannot cover the request. The refusal is not the client's request
// being wrong: Anthropic answers a spend cap with rate_limit_error, so a client
// that reads it waits or tops up instead of rewriting a body that was fine.
//
// The request runs the real chain — TokenAuth, Distribute and Relay — so the
// envelope is the one a client receives, and the upstream is never called
// because the reservation fails first.
func TestRelayAnswersAnExhaustedQuotaAsRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	user, token := setupResponsesWSRequestTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.Log{}))

	// The wallet path is the one that refuses a balance before the upstream is
	// called, so the preference is fixed rather than left to the default.
	require.NoError(t, model.DB.Model(user).Updates(map[string]any{
		"quota": 0, "setting": `{"billing_preference":"wallet_only"}`,
	}).Error)
	require.NoError(t, model.DB.Model(token).Updates(map[string]any{
		"remain_quota": 50000, "unlimited_quota": false,
	}).Error)

	previousPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices)) })
	price, err := common.Marshal(map[string]float64{claudeQuotaModel: 0.02})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(string(price)))

	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"model":"`+claudeQuotaModel+`","stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":1}}`)
	}))
	defer upstream.Close()

	channel := &model.Channel{
		Name: "claude-quota", Type: constant.ChannelTypeAnthropic, Key: "claude-quota-key",
		Status: common.ChannelStatusEnabled, Models: claudeQuotaModel, Group: "default",
		BaseURL: &upstream.URL,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: claudeQuotaModel, Group: "default", Enabled: true}).Error)
	t.Cleanup(func() {
		require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, model.DB.Unscoped().Delete(channel).Error)
	})

	engine := gin.New()
	engine.POST("/v1/messages", middleware.RequestId(), middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		Relay(c, types.RelayFormatClaude)
	})
	gateway := httptest.NewServer(engine)
	defer gateway.Close()

	request, err := http.NewRequest(http.MethodPost, gateway.URL+"/v1/messages",
		strings.NewReader(`{"model":"`+claudeQuotaModel+`","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	request.Header.Set("x-api-key", token.Key)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept-Language", "en")
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())

	require.Equal(t, http.StatusForbidden, response.StatusCode, string(body))
	var document struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(body, &document), string(body))
	assert.Equal(t, "error", document.Type)
	assert.Equal(t, types.ClaudeErrorTypeRateLimit, document.Error.Type,
		"an exhausted balance is the spend cap Anthropic answers with rate_limit_error: %s", body)
	assert.NotEmpty(t, document.Error.Message)
	assert.Empty(t, document.Error.Code, "the Messages API error object has no code member")
	assert.NotContains(t, string(body), "new_api_error")
	assert.Zero(t, attempts.Load(), "the reservation fails before the upstream is called")
}
