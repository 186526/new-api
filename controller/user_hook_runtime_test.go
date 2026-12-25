//go:build hookjs_wasi

package controller

import (
	"encoding/json"
	"net/http"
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
