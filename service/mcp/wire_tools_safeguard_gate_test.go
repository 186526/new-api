package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const safeguardGateCalls = `{"tool_uses":[{"id":"call_test","type":"function","function":{"name":"Bash","arguments":{"command":"ls"}}}]}`

// safeguardEnabledPolicy pins an enabled LLM judge; the transport is stubbed so
// no upstream is reached.
func safeguardEnabledPolicy(t *testing.T) {
	t.Helper()
	previous := safeguard_setting.Get()
	safeguard_setting.Activate(safeguard_setting.Policy{
		Enabled: true, Backend: safeguard_setting.BackendLLM, LLMModel: "judge-mini", Timeout: 30,
		AutoTimeout: 5, FlaggedAction: safeguard_setting.ActionAnnotate,
	})
	safeguard.SetTransports(
		func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, _ *dto.GeneralOpenAIRequest) ([]byte, error) {
			return []byte(`{"choices":[{"message":{"content":"{\"verdicts\":{}}"}}]}`), nil
		},
		nil,
	)
	t.Cleanup(func() {
		safeguard_setting.Activate(previous)
		safeguard.SetTransports(nil, nil)
	})
}

func safeguardGateContext(t *testing.T, tools []string) *gin.Context {
	t.Helper()
	ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginContext.Request = httptest.NewRequest("POST", "/mcp", nil)
	if tools != nil {
		ginContext.Set(string(constant.ContextKeyServerToolAccess), tools)
	}
	return ginContext
}

func TestSafeguardToolAnswersUnavailableWhenTheClassifierIsDisabled(t *testing.T) {
	previous := safeguard_setting.Get()
	safeguard_setting.Activate(safeguard_setting.Policy{})
	t.Cleanup(func() { safeguard_setting.Activate(previous) })
	_, apiError := ExecuteTool(safeguardGateContext(t, nil), ToolCall{Name: safeguard.ServerToolName, Arguments: json.RawMessage(safeguardGateCalls)})
	require.NotNil(t, apiError)
	assert.Equal(t, 503, apiError.StatusCode)
	assert.Contains(t, apiError.Error(), "not enabled")
}

func TestSafeguardToolRefusesAKeyWithoutTheToolPermission(t *testing.T) {
	safeguardEnabledPolicy(t)
	_, apiError := ExecuteTool(safeguardGateContext(t, []string{constant.ToolsSearchModel}), ToolCall{Name: safeguard.ServerToolName, Arguments: json.RawMessage(safeguardGateCalls)})
	require.NotNil(t, apiError)
	assert.Equal(t, 403, apiError.StatusCode)
}

func TestSafeguardToolRunsForAKeyThatNamesIt(t *testing.T) {
	safeguardEnabledPolicy(t)
	result, apiError := ExecuteTool(safeguardGateContext(t, []string{constant.ToolsSafeguardModel}), ToolCall{Name: safeguard.ServerToolName, Arguments: json.RawMessage(safeguardGateCalls)})
	require.Nil(t, apiError)
	require.Len(t, result.Content, 1)
	assert.Contains(t, result.Content[0].Text, `"verdicts"`)
}
