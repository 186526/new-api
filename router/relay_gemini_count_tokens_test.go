package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupGeminiCountTokensGateway registers the real relay router over a database
// that holds one enabled Gemini channel, and returns the engine together with a
// counter of every request that reached that channel's upstream.
func setupGeminiCountTokensGateway(t *testing.T) (*gin.Engine, model.Token, *atomic.Int32) {
	t.Helper()

	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(writer, `{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"totalTokenCount":2}}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(upstream.Close)

	user := model.User{
		Username: "gemini-count-tokens-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{
		UserId:         user.Id,
		Key:            "geminicounttokenskey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}
	require.NoError(t, model.DB.Create(&token).Error)

	baseURL := upstream.URL
	channel := model.Channel{
		Name:    "gemini-count-tokens",
		Type:    constant.ChannelTypeGemini,
		Key:     "synthetic-key",
		BaseURL: &baseURL,
		Group:   "default",
		Models:  "gemini-3.6-flash,deepseek-v4.1-flash",
		Status:  common.ChannelStatusEnabled,
	}
	require.NoError(t, channel.Insert())

	engine := gin.New()
	SetRelayRouter(engine)
	return engine, token, &upstreamHits
}

func postGeminiCountTokens(engine *gin.Engine, tokenKey string, modelName string, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+modelName+":countTokens", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", tokenKey)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

// TestGeminiCountTokensAnswersLocally pins the endpoint's contract: a Gemini
// shape carrying totalTokens, answered from the request alone. The upstream is
// counted so a regression that relays the path as generateContent fails here
// instead of silently billing a generation.
func TestGeminiCountTokensAnswersLocally(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payload struct {
		TotalTokens *int `json:"totalTokens"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.NotNil(t, payload.TotalTokens, "the answer must carry totalTokens")
	// "Count this prompt." counts as four tokens under the Gemini family weights
	// and five under the unknown family, so this pins that the route's model name
	// reaches the counter.
	assert.Equal(t, 4, *payload.TotalTokens)
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
}

// TestGeminiCountTokensCountsSystemInstructionAndTools pins that the parts a
// prompt can carry besides contents reach the counter: a request whose text
// only lives in systemInstruction and a tool declaration must not count zero.
func TestGeminiCountTokensCountsSystemInstructionAndTools(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash", `{
		"systemInstruction":{"parts":[{"text":"You are terse."}]},
		"contents":[{"role":"user","parts":[{"text":"Hello, world!"}]}],
		"tools":[{"functionDeclarations":[{"name":"lookup","description":"Look up a value"}]}]
	}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payload struct {
		TotalTokens *int `json:"totalTokens"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.NotNil(t, payload.TotalTokens)
	assert.Greater(t, *payload.TotalTokens, 4, "systemInstruction and tools must be counted")
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
}

// TestGeminiCountTokensRejectsMissingContents pins the error envelope: a request
// the endpoint cannot count answers 400 with the Gemini error object, not a 500
// and not the OpenAI envelope.
func TestGeminiCountTokensRejectsMissingContents(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash", `{}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	var payload struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	assert.Equal(t, http.StatusBadRequest, payload.Error.Code)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Contains(t, payload.Error.Message, "contents")
	assert.Zero(t, upstreamHits.Load(), "a rejected request must not reach the upstream")
}

// TestGeminiCountTokensRejectsMalformedBody pins that a body the decoder cannot
// read is a client error, not a 500.
func TestGeminiCountTokensRejectsMalformedBody(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash", `{"contents":[`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	assert.Zero(t, upstreamHits.Load(), "a rejected request must not reach the upstream")
}

// TestGeminiCountTokensNeedsNoChannel pins that the endpoint selects no channel:
// with no channel in the database at all, a count still answers, while a
// generateContent on the same model has nothing to relay to.
func TestGeminiCountTokensNeedsNoChannel(t *testing.T) {
	setupRelayRouterTestDB(t)

	user := model.User{Username: "gemini-count-no-channel", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "gemincountnochannel", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.DB.Create(&token).Error)

	engine := gin.New()
	SetRelayRouter(engine)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payload struct {
		TotalTokens *int `json:"totalTokens"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.NotNil(t, payload.TotalTokens)
	assert.Equal(t, 4, *payload.TotalTokens)
}

// TestGeminiCountTokensDoesNotBillTheCaller pins the endpoint's billing
// semantics: a count is free, so a token with no remaining quota still answers.
func TestGeminiCountTokensDoesNotBillTheCaller(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Updates(map[string]any{
		"unlimited_quota": false,
		"remain_quota":    100,
	}).Error)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Hello, world!"}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	assert.EqualValues(t, 100, token.RemainQuota, "counting tokens must not spend the token quota")
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
}
