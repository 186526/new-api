package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hookJSTestContext(t *testing.T, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/option/hookjs/test", strings.NewReader(body))
	return c, recorder
}

func TestHookJSTestParsesTheDraftBeforeItCompiles(t *testing.T) {
	c, recorder := hookJSTestContext(t, `{"hookjs":{"fields":[{"key":"chat","path":"","mode":"exact","script":{}}],"size":1}}`)
	TestHookJSScript(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payload struct {
		Success bool
		Data    struct {
			Status string
			Field  string
			Line   int
		}
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	assert.Equal(t, "invalid", payload.Data.Status)
}

func TestHookJSTestAnswersInvalidWhenTheRuntimeIsNotBundled(t *testing.T) {
	// The default build carries no QuickJS payload; the handler still answers
	// one well-formed result instead of an error status.
	c, recorder := hookJSTestContext(t, `{"hookjs":{"fields":[{"key":"chat","path":"","mode":"exact","script":"function requestHook(){return {action:'pass'}}"}],"size":1},"key":"chat"}`)
	TestHookJSScript(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payload struct {
		Success bool
		Data    struct {
			Status  string
			Message string
		}
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	if hookjs.Bundled() {
		// The hookjs_wasi build compiles and runs the draft.
		assert.Equal(t, hookJSTestOK, payload.Data.Status)
		return
	}
	assert.Equal(t, "invalid", payload.Data.Status)
	assert.NotEmpty(t, payload.Data.Message)
}

func hookJSTestResponseDraft(t *testing.T, script string) hookJSTestResult {
	t.Helper()
	draft, err := json.Marshal(map[string]any{
		"hookjs": map[string]any{
			"fields": []map[string]any{{"key": "chat", "path": "", "mode": "exact", "script": script}},
			"size":   1,
		},
		"key":  "chat",
		"mode": "response",
	})
	require.NoError(t, err)
	c, recorder := hookJSTestContext(t, string(draft))
	TestHookJSScript(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payload struct {
		Data hookJSTestResult
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	return payload.Data
}

func TestHookJSTestRunsAResponseHookAgainstTheSampleAnswer(t *testing.T) {
	result := hookJSTestResponseDraft(t, `function responseHook(input) {
  return { action: 'rewrite', model: 'seen ' + input.body.choices[0].message.content }
}`)
	if !hookjs.Bundled() {
		assert.Equal(t, hookJSTestInvalid, result.Status)
		return
	}
	require.Equal(t, hookJSTestOK, result.Status, result.Message)
	assert.Equal(t, hookJSTestModeResponse, result.Mode)
	assert.Equal(t, "rewrite", result.Action)
	assert.Equal(t, "seen pong", result.Model)
}

func TestHookJSTestReportsAResponseHookThatThrows(t *testing.T) {
	result := hookJSTestResponseDraft(t, `function responseHook(input) {
  throw new Error('boom')
}`)
	if !hookjs.Bundled() {
		assert.Equal(t, hookJSTestInvalid, result.Status)
		return
	}
	require.Equal(t, hookJSTestError, result.Status, result.Message)
	assert.Contains(t, result.Message, "boom")
}

func TestHookJSTestRefusesAnEmptyRequest(t *testing.T) {
	c, recorder := hookJSTestContext(t, ``)
	TestHookJSScript(c)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestGetHookJSTypesServesTheContract(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	GetHookJSTypes(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.Contains(t, body, "declare function requestHook")
	assert.Contains(t, body, "type ObserveResult")
}

func TestAuthorLineRemovesTheWrapperLines(t *testing.T) {
	assert.Zero(t, authorLine(assert.AnError))
	assert.Equal(t, 2, authorLine(lineError(":2:")))
	assert.Equal(t, 3, authorLine(lineError(":3:")))
	assert.Equal(t, 6, authorLine(lineError(":6:")))
	assert.Equal(t, 7, authorLine(lineError(":7:12:")))
}

type lineError string

func (e lineError) Error() string {
	return "quickjs compile failed: chat: " + string(e) + " SyntaxError"
}
