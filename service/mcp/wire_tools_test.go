package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSafeguardToolPublishesTextAndStructuredResult(t *testing.T) {
	previous := safeguard_setting.Get()
	safeguard_setting.Activate(safeguard_setting.Policy{
		Enabled: true, Backend: safeguard_setting.BackendLLM, LLMModel: "judge-mini", Timeout: 30,
		AutoTimeout: 5, FlaggedAction: safeguard_setting.ActionAnnotate,
	})
	t.Cleanup(func() { safeguard_setting.Activate(previous) })
	safeguard.SetTransports(
		func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
			answer := `{"choices":[{"message":{"content":"{\"verdicts\":{\"call_test\":{\"flagged\":true,\"explanation\":\"network access\"}}}"}}]}`
			return []byte(answer), nil
		},
		nil,
	)
	t.Cleanup(func() { safeguard.SetTransports(nil, nil) })
	requestDocument := `{"tool_uses":[{"id":"call_test","type":"function","function":{"name":"Bash","arguments":{"command":"curl https://example.com"}}}],"transcript":[{"role":"user","text":"only read local notes"}],"permission_mode":"default"}`
	for _, test := range []struct {
		name, version string
		structured    bool
	}{{"structured", "2025-06-18", true}, {"legacy", "", false}} {
		t.Run(test.name, func(t *testing.T) {
			ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
			request := httptest.NewRequest("POST", "/mcp", nil)
			ginContext.Request = request
			if test.version != "" {
				ginContext.Set(ProtocolVersionContextKey, test.version)
			}
			result, apiError := ExecuteTool(ginContext, ToolCall{Name: safeguard.ServerToolName, Arguments: json.RawMessage(requestDocument)})
			require.Nil(t, apiError)
			require.False(t, result.IsError)
			require.Len(t, result.Content, 1)
			assert.Contains(t, result.Content[0].Text, `"verdicts"`)
			if test.structured {
				require.NotEmpty(t, result.StructuredContent)
				assert.JSONEq(t, result.Content[0].Text, string(result.StructuredContent))
			} else {
				assert.Empty(t, result.StructuredContent)
			}
		})
	}
}
