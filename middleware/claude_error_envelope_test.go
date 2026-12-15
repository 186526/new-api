package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupClaudeEnvelopeDB migrates an empty set of channel abilities, so an
// unknown model is reported as unconfigured rather than as a capacity problem.
func setupClaudeEnvelopeDB(t *testing.T) {
	t.Helper()
	previousDB := model.DB
	previousType := common.MainDatabaseType()
	previousCache := common.MemoryCacheEnabled
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.Ability{}, &model.Channel{}))
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	// The memory cache is filled from a loaded channel table; without it the
	// selection reads the abilities table directly, which this test leaves empty.
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.MemoryCacheEnabled = previousCache
	})
}

// serveDistributeRequest drives one POST through the real distributor and
// answers with the response the chain wrote.
func serveDistributeRequest(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	router := gin.New()
	router.POST(path, RequestId(), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	}, Distribute(), func(c *gin.Context) {
		t.Fatalf("%s reached the relay handler instead of being refused", path)
	})
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept-Language", "en")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

// TestDistributeAnswersAnUnknownModelInTheClaudeEnvelope covers the refusal a
// Messages client reads before the request ever reaches the relay: the early
// aborts of the distributor wrote the OpenAI envelope for every path, and a
// Claude client parses error.type as one of the five types Anthropic defines.
// The envelope carries no code member, because the Messages API has none.
func TestDistributeAnswersAnUnknownModelInTheClaudeEnvelope(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupClaudeEnvelopeDB(t)

	recorder := serveDistributeRequest(t, "/v1/messages", `{"model":"no-such-model","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)

	require.Equal(t, http.StatusNotFound, recorder.Code, recorder.Body.String())
	var document struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &document), recorder.Body.String())
	assert.Equal(t, "error", document.Type)
	assert.Equal(t, "not_found_error", document.Error.Type)
	assert.NotEmpty(t, document.Error.Message)
	assert.Contains(t, document.Error.Message, recorder.Header().Get(common.RequestIdKey), "the request id still reaches the client")
	assert.Empty(t, document.Error.Code, "the Messages API error object has no code member")
	assert.NotContains(t, recorder.Body.String(), "new_api_error")
}

// TestDistributeKeepsTheOpenAIEnvelopeOnEveryOtherPath is the guard beside the
// Claude branch: the same refusal on an OpenAI path is written exactly as it was.
func TestDistributeKeepsTheOpenAIEnvelopeOnEveryOtherPath(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupClaudeEnvelopeDB(t)

	recorder := serveDistributeRequest(t, "/v1/chat/completions", `{"model":"no-such-model","messages":[{"role":"user","content":"hi"}]}`)

	require.Equal(t, http.StatusNotFound, recorder.Code, recorder.Body.String())
	var document struct {
		Error struct {
			Type string `json:"type"`
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &document), recorder.Body.String())
	assert.Equal(t, "new_api_error", document.Error.Type)
	assert.Equal(t, "model_not_found", document.Error.Code)
	assert.NotContains(t, recorder.Body.String(), `"type":"error"`)
}
