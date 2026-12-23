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
	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestApplyRequestRewriteMovesTheBodyAndTheModel(t *testing.T) {
	original := `{"model":"old-model","messages":[{"role":"user","content":"hi"}]}`
	c := hookTestContext(t, original)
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
	writer.finish(expired)
	assert.JSONEq(t, `{"answer":"ok"}`, recorder.Body.String())
}
