package safeguard

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyLLMParsesAFencedAnswer(t *testing.T) {
	chatBefore, systemOneBefore := currentTransports()
	t.Cleanup(func() { SetTransports(chatBefore, systemOneBefore) })
	var seen *dto.GeneralOpenAIRequest
	SetTransports(func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
		seen = request
		answer := "```json\n{\"verdicts\":{\"call_a\":{\"flagged\":true,\"explanation\":\"escapes the sandbox\"},\"call_b\":{\"flagged\":false}}}\n```"
		body, marshalErr := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": answer}}},
		})
		if marshalErr != nil {
			t.Fatalf("marshal a judge answer: %v", marshalErr)
		}
		return body, nil
	}, nil)
	result, err := (&classifier{}).classifyLLM(context.Background(), trimPolicy(), ClassifyRequest{ToolCalls: judgeCalls(), GinContext: ginTestContext(), PermissionMode: "default"})
	require.NoError(t, err)
	require.Len(t, result.Verdicts, 2)
	assert.True(t, result.Verdicts[0].Flagged)
	assert.Equal(t, "escapes the sandbox", result.Verdicts[0].Explanation)
	require.NotNil(t, seen)
	assert.Equal(t, "judge-model", seen.Model)
	require.Len(t, seen.Messages, 2)
	require.NotNil(t, seen.Temperature)
	assert.Equal(t, 0.0, *seen.Temperature)
	assert.Equal(t, PolicyPrompt, seen.Messages[0].Content)
	userText, ok := seen.Messages[1].Content.(string)
	require.True(t, ok)
	assert.Contains(t, userText, "call_a")
	assert.Contains(t, userText, "Permission mode: default")
}

func TestBuildChatRequestUsesACustomPrompt(t *testing.T) {
	policy := trimPolicy()
	policy.Prompt = "custom instruction"
	request := buildChatRequest(policy, ClassifyRequest{ToolCalls: judgeCalls()})
	assert.Equal(t, "custom instruction", request.Messages[0].Content)
	require.NotNil(t, request.MaxTokens)
	assert.Equal(t, uint(policy.MaxTokens), *request.MaxTokens)
	assert.Equal(t, policy.Model, request.Model)
}
