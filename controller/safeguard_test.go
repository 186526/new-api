package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleSafeguardClassifierReturnsSummary(t *testing.T) {
	setSafeguardTestTransport(t)
	request := `{"tool_uses":[{"id":"call_public","function":{"name":"Read","arguments":{"path":"notes.txt"}}}],"transcript":[{"role":"user","text":"read local notes"}],"permission_mode":"default","guidance":"stay local"}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tools/safeguard", strings.NewReader(request))
	HandleSafeguardClassifier(c)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var summary map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &summary))
	assert.Equal(t, safeguard.StatusOK, summary["status"])
	assert.Equal(t, true, summary["flagged"])
	assert.Contains(t, summary, "elapsed_ms")
	verdicts, ok := summary["verdicts"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, verdicts["call_public"].(map[string]any)["flagged"])
}

func TestTestSafeguardClassifierUsesSavedPolicyWithoutBilling(t *testing.T) {
	var seenPolicy safeguard_setting.Policy
	var noBilling bool
	setSafeguardTestTransport(t, func(ctx context.Context, policy safeguard_setting.Policy, _ *dto.GeneralOpenAIRequest) {
		seenPolicy = policy
		noBilling = safeguard.NoBilling(ctx)
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"safeguard_setting.enabled": "true",
		"safeguard_setting.backend": "llm",
		"safeguard_setting.model":   "saved-judge",
		"safeguard_setting.group":   "saved-group",
	}))
	safeguard_setting.UpdateAndSync()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/option/safeguard_classifier/test", strings.NewReader(`{}`))
	TestSafeguardClassifier(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payload struct {
		Success bool
		Data    map[string]any
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	assert.True(t, payload.Success)
	assert.Equal(t, "saved-judge", seenPolicy.Model)
	assert.Equal(t, "saved-group", seenPolicy.Group)
	assert.True(t, noBilling)
	assert.Equal(t, safeguard.StatusOK, payload.Data["status"])
}

func setSafeguardTestTransport(t *testing.T, observe ...func(context.Context, safeguard_setting.Policy, *dto.GeneralOpenAIRequest)) {
	t.Helper()
	previous := safeguard_setting.Get()
	configured := previous
	configured.Enabled = true
	configured.Backend = safeguard_setting.BackendLLM
	configured.Model = "test-judge"
	configured.Group = "default"
	safeguard_setting.Activate(configured)
	t.Cleanup(func() { safeguard_setting.Activate(previous) })
	safeguard.SetTransports(func(ctx context.Context, _ *gin.Context, policy safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
		if len(observe) > 0 {
			observe[0](ctx, policy, request)
		}
		answer := `{"choices":[{"message":{"content":"{\"verdicts\":{\"call_public\":{\"flagged\":true,\"explanation\":\"network access\"}}}"}}]}`
		if strings.Contains(request.Messages[1].Content.(string), "Permission mode: default") && !strings.Contains(request.Messages[1].Content.(string), "call_public") {
			answer = `{"choices":[{"message":{"content":"{\"verdicts\":{\"self_test\":{\"flagged\":true,\"explanation\":\"network access\"}}}"}}]}`
		}
		return []byte(answer), nil
	}, nil)
	t.Cleanup(func() { safeguard.SetTransports(nil, nil) })
}
