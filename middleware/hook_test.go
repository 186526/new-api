package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func hookTestContext(t *testing.T, body string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	storage, err := common.CreateBodyStorage([]byte(body))
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRawBodyStorage, storage)
	return c
}

func TestApplyRequestRewriteStoresTheBodyItRewrites(t *testing.T) {
	original := `{"model":"old-model","messages":[{"role":"user","content":"hi"}]}`
	gin.SetMode(gin.TestMode)
	c := hookTestContext(t, original)
	previousDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Ability{}))
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "new-model", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "old-model", ChannelId: 1, Enabled: true}).Error)
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })
	if sqlDB, sqlErr := db.DB(); sqlErr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	c.Set(string(constant.ContextKeyUsingGroup), "default")
	c.Set(string(constant.ContextKeyUserGroup), "default")
	// The distributor writes both keys before the hook runs.
	c.Set("original_model", "old-model")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "old-model")
	applyRequestRewrite(c, []byte(original), hookjs.RequestHookResult{
		Action: hookjs.RequestActionRewrite,
		Model:  "new-model",
	})

	assert.Equal(t, "new-model", c.GetString("original_model"))
	assert.Equal(t, "new-model", common.GetContextKeyString(c, constant.ContextKeyOriginalModel))
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	body, err := storage.Bytes()
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(body, &document))
	assert.Equal(t, "new-model", document["model"])
	// A model rewrite alone has to reach the storage too, not only the reader
	// the distributor opens later.
	assert.Equal(t, int64(len(body)), c.Request.ContentLength)
	readBack, err := c.Request.GetBody()
	require.NoError(t, err)
	_ = readBack.Close()
}

func TestHookResponseWriterGetsItsOwnDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	writer := &hookResponseWriter{ResponseWriter: c.Writer, model: "m"}
	_, _ = writer.Write([]byte(`{"answer":"ok"}`))
	// The request hook's one-second deadline has already elapsed; the answer
	// still has to reach the client through a fresh deadline of its own.
	expired, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	cancel()
	<-expired.Done()
	writer.finish(expired, c)
	assert.JSONEq(t, `{"answer":"ok"}`, recorder.Body.String())
}

// The request hook and the response hook read the same read-only facts: the
// token that paid, whether tools were declared and how much text was sent.
func TestHookFactsReachTheRequestAndTheResponseHook(t *testing.T) {
	tests := []struct {
		name         string
		body         string
		hasTools     bool
		contextChars int
	}{
		{
			name:         "tools and chat messages",
			body:         `{"model":"chat","tools":[],"messages":[{"role":"user","content":"你好"}]}`,
			hasTools:     true,
			contextChars: 6,
		},
		{
			name:         "no tools and responses input",
			body:         `{"model":"chat","input":[{"role":"user","content":[{"type":"input_text","text":"abc"}]}]}`,
			hasTools:     false,
			contextChars: 17,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := hookTestContext(t, test.body)
			c.Set(string(constant.ContextKeyUserGroup), "vip")
			c.Set(string(constant.ContextKeyTokenId), 42)

			body, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			raw, err := body.Bytes()
			require.NoError(t, err)
			request := requestHookInfo(c, "chat", "vip", raw)
			assert.Equal(t, "vip", request.TokenGroup)
			assert.Equal(t, 42, request.TokenID)
			assert.Equal(t, test.hasTools, request.HasTools)
			assert.Equal(t, test.contextChars, request.ContextChars)

			facts, cached := readHookFacts(c)
			require.True(t, cached, "the body is readable, so the facts are cached")
			_, found := c.Get(hookFactsKey)
			require.True(t, found, "the request hook caches the facts for later phases")
			response := facts.fill(hookjs.HookInfo{Model: "chat", Group: "vip"})
			assert.Equal(t, request.TokenGroup, response.TokenGroup)
			assert.Equal(t, request.TokenID, response.TokenID)
			assert.Equal(t, request.HasTools, response.HasTools)
			assert.Equal(t, request.ContextChars, response.ContextChars)
			assert.Equal(t, "chat", response.Model)
		})
	}
}

func hookTestContextWithRecorder(t *testing.T, body string) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	storage, err := common.CreateBodyStorage([]byte(body))
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRawBodyStorage, storage)
	return recorder, c
}
