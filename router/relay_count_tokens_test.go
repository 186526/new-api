package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupCountTokensTestToken creates a user, a token for it and one enabled
// channel serving the model both tests count, and answers the token key.
func setupCountTokensTestToken(t *testing.T, modelName string) string {
	t.Helper()
	setupRelayRouterTestDB(t)

	user := model.User{
		Username: "count-tokens-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	key := "counttokenstestkey"
	require.NoError(t, model.DB.Create(&model.Token{
		UserId:         user.Id,
		Key:            key,
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)

	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	require.NoError(t, model.DB.Create(&model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "synthetic-key", Status: common.ChannelStatusEnabled,
		Name: "count-tokens-channel", Models: modelName, Group: "default",
	}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group: "default", Model: modelName, ChannelId: 1, Enabled: true,
	}).Error)
	model.InitChannelCache()

	return key
}

// TestRelayRouterCountsClaudeTokensThroughTheRealRoute pins that
// POST /v1/messages/count_tokens is reachable end to end: token auth, the
// distributor, and the handler, all through the routes the server registers.
// The route was commented out without a recorded reason, so a test that only
// calls controller.CountClaudeTokens cannot notice it disappearing again.
func TestRelayRouterCountsClaudeTokensThroughTheRealRoute(t *testing.T) {
	key := setupCountTokensTestToken(t, "gemini-3.6-flash")

	originalCountToken := constant.CountToken
	constant.CountToken = false
	originalMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		constant.CountToken = originalCountToken
		common.MemoryCacheEnabled = originalMemoryCache
	})

	engine := gin.New()
	SetRelayRouter(engine)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/messages/count_tokens?beta=true",
		strings.NewReader(`{
			"model":"gemini-3.6-flash",
			"messages":[{"role":"user","content":"count this prompt"}]
		}`),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-api-key", key)
	request.Header.Set("anthropic-version", "2023-06-01")
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response struct {
		InputTokens int `json:"input_tokens"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Positive(t, response.InputTokens)
}

// TestRelayRouterCountTokensAnswersTheAnthropicErrorEnvelope pins the shape the
// endpoint returns for a request it refuses. A client reads this route the way
// it reads the Messages API, so a rejected count must be the Anthropic error
// envelope instead of the OpenAI one every other relay path answers with.
func TestRelayRouterCountTokensAnswersTheAnthropicErrorEnvelope(t *testing.T) {
	key := setupCountTokensTestToken(t, "gemini-3.6-flash")

	engine := gin.New()
	SetRelayRouter(engine)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/messages/count_tokens",
		strings.NewReader(`{"model":"gemini-3.6-flash"}`),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-api-key", key)
	request.Header.Set("anthropic-version", "2023-06-01")
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	var response struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, "error", response.Type)
	assert.Equal(t, "invalid_request_error", response.Error.Type)
	assert.Contains(t, response.Error.Message, "messages")
}
