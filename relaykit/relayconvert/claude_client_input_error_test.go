package relayconvert

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Claude body whose member the Responses converter cannot read is the
// client's own, so the registry call the converter sits behind reports a
// reasoning.ClientError. relay/claude_client_input_test.go asserts the same rows
// as the HTTP contract; the table here names the converter's own rejection, so a
// regression that only removes the marker shows up at the level that lost it.
func TestClaudeInboundToResponsesMarksClientBodyErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request *dto.ClaudeRequest
		want    string
	}{
		{
			name: "system that is not text or a block array",
			request: &dto.ClaudeRequest{
				Model:     "claude-test",
				MaxTokens: uintPointer(16),
				System:    123,
				Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
			},
			want: "invalid Claude system content",
		},
		{
			// toolconv's Claude decoder reads this member as arbitrary JSON
			// objects, so it accepts a block whose text is not a string and
			// this typed decode is what refuses it.
			name: "message block the typed decode refuses",
			request: &dto.ClaudeRequest{
				Model:     "claude-test",
				MaxTokens: uintPointer(16),
				Messages:  []dto.ClaudeMessage{{Role: "user", Content: []any{map[string]any{"type": "text", "text": 123}}}},
			},
			want: "messages[0].content",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := claudeMessagesRequestToResponses(context.Background(), tc.request)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.True(t, reasoning.IsClientError(err),
				"the client's own Claude member was rejected, so the host answers 400 instead of blaming the channel")
		})
	}
}

// The tools and tool_choice markers in claudeToolsToResponsesTools and
// claudeToolChoiceToResponses are defensive: toolconv.ExtractRequest reads those
// two members into its own set and clears them before any format converter runs,
// so a converter ever reaching its own decode of them is a caller that bypassed
// the registry. This test fixes that reachability so a later reader does not
// mistake the markers for the place a client's malformed tool is answered.
func TestClaudeToolMembersAreResolvedBeforeTheResponsesConverter(t *testing.T) {
	t.Run("a malformed tool is rejected by the registry", func(t *testing.T) {
		_, err := claudeMessagesRequestToResponses(context.Background(), &dto.ClaudeRequest{
			Model:     "claude-test",
			MaxTokens: uintPointer(16),
			Tools:     []any{123},
			Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "tools[0]",
			"the registry names the entry, which the converter's own decode would name as a whole member")
		assert.NotContains(t, err.Error(), "invalid Claude tools")
		assert.True(t, reasoning.IsClientError(err))
	})

	t.Run("an unknown tool_choice type never reaches the converter", func(t *testing.T) {
		request := &dto.ClaudeRequest{
			Model:      "claude-test",
			MaxTokens:  uintPointer(16),
			ToolChoice: map[string]any{"type": "bogus"},
			Messages:   []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		}

		converted, err := claudeMessagesRequestToResponses(context.Background(), request)

		require.NoError(t, err,
			"the registry reads an unknown type as an opaque choice and clears the member, so the converter's own refusal of it is unreachable")
		assert.NotContains(t, string(converted.ToolChoice), "bogus")
	})
}

// A body the converter reads carries no marker: the classification above would
// otherwise be true of any conversion failure at all.
func TestReadableClaudeBodyIsNotMarkedAsClientError(t *testing.T) {
	request := &dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: uintPointer(16),
		System:    []any{map[string]any{"type": "text", "text": "be brief"}},
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: []any{
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "lookup", "input": map[string]any{"q": "x"}},
			}},
			{Role: "user", Content: []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "found"},
			}},
		},
		Tools:      json.RawMessage(`[{"name":"lookup","input_schema":{"type":"object"}}]`),
		ToolChoice: json.RawMessage(`{"type":"tool","name":"lookup"}`),
	}

	_, err := claudeMessagesRequestToResponses(context.Background(), request)

	require.NoError(t, err, "every member above is one the Responses converter carries")
	assert.False(t, reasoning.IsClientError(err))
}

// claudeMessagesRequestToResponses runs one Claude request through the registry
// entry the host calls, so the assertion reads the request converter's own
// rejection rather than a host error frame.
func claudeMessagesRequestToResponses(ctx context.Context, request *dto.ClaudeRequest) (*dto.OpenAIResponsesRequest, error) {
	result, err := ConvertRequest(ctx, conversionTestInfo("claude-test"), types.RelayFormatOpenAIResponses, request)
	if err != nil {
		return nil, err
	}
	converted, ok := result.Value.(*dto.OpenAIResponsesRequest)
	if !ok {
		return nil, nil
	}
	return converted, nil
}
