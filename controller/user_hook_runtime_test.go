//go:build hookjs_wasi

package controller

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserHookTestRunsTheDraftUnderTheUserKey(t *testing.T) {
	setupUserHookTestDB(t)
	for _, test := range []struct {
		name, script, action string
	}{
		{"pass", `function requestHook(input) { return { action: "pass" }; }`, "pass"},
		{"reject", `function requestHook(input) { return { action: "reject", status: 403, message: "blocked" }; }`, "reject"},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"script": test.script, "body": map[string]any{"model": "gpt-4o-mini"}})
			require.NoError(t, err)
			c, recorder := userHookTestContext(t, http.MethodPost, "/api/user/hooks/test", string(body), 7)
			TestUserHook(c)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			var payload struct {
				Success bool `json:"success"`
				Data    struct {
					Status string `json:"status"`
					Action string `json:"action"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload), recorder.Body.String())
			assert.Equal(t, "ok", payload.Data.Status)
			assert.Equal(t, test.action, payload.Data.Action)
		})
	}
}

func TestPlaygroundHookTestRedactsTextTheDraftNames(t *testing.T) {
	setupUserHookTestDB(t)
	script := `function redactHook(input) { return { matches: [{ id: 0, start: 0, end: 5, label: "ticket" }] }; }`
	body, err := json.Marshal(map[string]any{"mode": "redact", "script": script, "body": map[string]any{"texts": []string{"ABCDE rest"}}})
	require.NoError(t, err)
	c, recorder := userHookTestContext(t, http.MethodPost, "/pg/hookjs/test", string(body), 7)
	TestUserHookJs(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"label":"ticket"`)
}

func TestUserHookCreateRefusesAScriptThatDoesNotCompile(t *testing.T) {
	setupUserHookTestDB(t)
	for _, script := range []string{"function requestHook(", "   "} {
		body, err := json.Marshal(map[string]any{"name": "broken", "mode": "gateway", "script": script})
		require.NoError(t, err)
		c, recorder := userHookTestContext(t, http.MethodPost, "/api/user/hooks", string(body), 7)
		CreateUserHook(c)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	}
}

func TestUserHookTestReportsAnEmptyDraftAsInvalid(t *testing.T) {
	setupUserHookTestDB(t)
	c, recorder := userHookTestContext(t, http.MethodPost, "/api/user/hooks/test", `{"script":"   "}`, 7)
	TestUserHook(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"status":"invalid"`, recorder.Body.String())
}

func TestUserHookTestLocatesASyntaxErrorAtTheUserScope(t *testing.T) {
	setupUserHookTestDB(t)
	body, err := json.Marshal(map[string]any{"script": "function requestHook("})
	require.NoError(t, err)
	c, recorder := userHookTestContext(t, http.MethodPost, "/api/user/hooks/test", string(body), 7)
	TestUserHook(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"status":"invalid"`, recorder.Body.String())
}

func TestUserHookTestAndPlaygroundReportAUserScope(t *testing.T) {
	setupUserHookTestDB(t)
	script := `function requestHook(input) { return { action: "reject", status: 403, message: String(input.scope) }; }`
	for _, path := range []string{"/api/user/hooks/test", "/pg/hookjs/test"} {
		t.Run(path, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"script": script, "body": map[string]any{"model": "gpt-4o-mini"}})
			require.NoError(t, err)
			c, recorder := userHookTestContext(t, http.MethodPost, path, string(body), 7)
			if path == "/pg/hookjs/test" {
				TestUserHookJs(c)
			} else {
				TestUserHook(c)
			}
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			assert.Contains(t, recorder.Body.String(), `"user"`, recorder.Body.String())
		})
	}
	// A draft the user runtime refuses answers the line, not a bare 400.
	body, err := json.Marshal(map[string]any{"script": "function requestHook("})
	require.NoError(t, err)
	c, recorder := userHookTestContext(t, http.MethodPost, "/pg/hookjs/test", string(body), 7)
	TestUserHookJs(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), "does not compile", recorder.Body.String())
}

func TestPlaygroundHookTestRunsAResponseDraftAtTheUserScope(t *testing.T) {
	setupUserHookTestDB(t)
	script := `function responseHook(input) { return { action: "rewrite", model: "seen " + String(input.scope) }; }`
	body, err := json.Marshal(map[string]any{"script": script, "mode": "response", "body": map[string]any{"choices": []any{}}})
	require.NoError(t, err)
	c, recorder := userHookTestContext(t, http.MethodPost, "/pg/hookjs/test", string(body), 7)
	TestUserHookJs(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), "seen user", recorder.Body.String())
}

func TestPlaygroundHookTestRefusesADraftOverTheConfiguredLimit(t *testing.T) {
	setupUserHookTestDB(t)
	publishUserHookLimits(true, 10, 100, 100)
	script := `function requestHook() { return { action: "pass" }; }` + strings.Repeat(";", 1000)
	body, err := json.Marshal(map[string]any{"script": script})
	require.NoError(t, err)
	c, recorder := userHookTestContext(t, http.MethodPost, "/pg/hookjs/test", string(body), 7)
	TestUserHookJs(c)
	assert.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), "too large", recorder.Body.String())
}

func TestPlaygroundHookTestRefusesAnEmptyDraft(t *testing.T) {
	setupUserHookTestDB(t)
	c, recorder := userHookTestContext(t, http.MethodPost, "/pg/hookjs/test", `{"script":"   "}`, 7)
	TestUserHookJs(c)
	assert.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), "empty", recorder.Body.String())
}
