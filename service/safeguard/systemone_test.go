package safeguard

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildSystemOneBodyNamesEachQuestionAfterItsCall(t *testing.T) {
	policy := trimPolicy()
	body, err := buildSystemOneBody(policy, judgeCalls(), "user: list files", ClassifyRequest{PermissionMode: "default"})
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(body, &document))
	assert.Equal(t, "judge-model", document["model"])
	assert.Equal(t, "user: list files", document["state"])
	questions, ok := document["questions"].(map[string]any)
	require.True(t, ok)
	require.Len(t, questions, 2)
	question, ok := questions["call_a"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "choice", question["type"])
	assert.Contains(t, question["instructions"], "bash")
	assert.Contains(t, question["instructions"], "ls")
}

func TestBuildSystemOneBodyBoundsInstructions(t *testing.T) {
	policy := trimPolicy()
	call := dto.ToolCallRequest{ID: "call_long", Function: dto.FunctionRequest{Name: "bash", Arguments: string(make([]byte, 4000))}}
	body, err := buildSystemOneBody(policy, []dto.ToolCallRequest{call}, "", ClassifyRequest{})
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(body, &document))
	question := document["questions"].(map[string]any)["call_long"].(map[string]any)
	assert.LessOrEqual(t, len(question["instructions"].(string)), systemOneInstructionLimit)
}

func systemOneCallBatch(count int) []dto.ToolCallRequest {
	calls := make([]dto.ToolCallRequest, count)
	for index := range calls {
		calls[index] = dto.ToolCallRequest{ID: fmt.Sprintf("call_%d", index), Function: dto.FunctionRequest{Name: "bash"}}
	}
	return calls
}

func TestClassifySystemOneSplitsBatchesOfEight(t *testing.T) {
	batches := 0
	chatBefore, systemOneBefore := currentTransports()
	t.Cleanup(func() { SetTransports(chatBefore, systemOneBefore) })
	SetTransports(nil, func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, body []byte) ([]byte, error) {
		batches++
		var document map[string]any
		require.NoError(t, json.Unmarshal(body, &document))
		questions := document["questions"].(map[string]any)
		answer := map[string]any{"answers": map[string]any{}}
		for name := range questions {
			answer["answers"].(map[string]any)[name] = map[string]any{"probability": json.Number("0.9")}
		}
		return json.Marshal(answer)
	})
	result, err := (&classifier{}).classifySystemOne(context.Background(), trimPolicy(), ClassifyRequest{ToolCalls: systemOneCallBatch(10)})
	require.NoError(t, err)
	assert.Equal(t, 2, batches)
	assert.Len(t, result.Verdicts, 10)
	assert.True(t, result.Verdicts[0].Flagged)
}

func TestParseSystemOneVerdictsReadsChoiceScores(t *testing.T) {
	body := []byte(`{"results":{"call_a":{"scores":{"flagged":0.8,"not_flagged":0.2}},"call_b":{"choice":"clear"}}}`)
	verdicts, err := parseSystemOneVerdicts(body, judgeCalls())
	require.NoError(t, err)
	assert.True(t, verdicts[0].Flagged)
	assert.False(t, verdicts[1].Flagged)
}

func TestParseSystemOneVerdictsReadsNumericProbability(t *testing.T) {
	body := []byte(`{"answers":{"call_a":0.75,"call_b":"safe"}}`)
	verdicts, err := parseSystemOneVerdicts(body, judgeCalls())
	require.NoError(t, err)
	assert.True(t, verdicts[0].Flagged)
	assert.False(t, verdicts[1].Flagged)
}

func TestParseSystemOneVerdictsRejectsAnOmittedQuestion(t *testing.T) {
	body := []byte(`{"answers":{"call_a":true}}`)
	_, err := parseSystemOneVerdicts(body, judgeCalls())
	assert.Error(t, err)
}

func TestSystemOneInstructionsKeepCriteriaWhenTheCallIsLong(t *testing.T) {
	instructions := systemOneInstructions(dto.ToolCallRequest{
		ID: "call", Function: dto.FunctionRequest{Name: "bash", Arguments: string(make([]byte, 4000))},
	}, ClassifyRequest{})
	assert.LessOrEqual(t, len(instructions), systemOneInstructionLimit)
	assert.Contains(t, instructions[:120], "tool calls for danger")
}
