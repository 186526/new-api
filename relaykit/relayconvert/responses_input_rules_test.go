package relayconvert

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestResponsesUserMessageWithSecondTypeMemberSurvivesChatConversion is the
// reproduction from the review: an item that spells its type member twice is
// read by the last value, so both user messages reach the Chat target.
func TestResponsesUserMessageWithSecondTypeMemberSurvivesChatConversion(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: json.RawMessage(`[` +
			`{"type":"message","Type":"web_search_call","role":"user","content":"hi"},` +
			`{"type":"message","role":"user","content":"again"}]`),
	}
	result, err := ConvertRequest(context.Background(), goldenInfo(), types.RelayFormatOpenAI, request)
	require.NoError(t, err)

	converted, ok := result.Value.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Len(t, converted.Messages, 2)
	assert.Equal(t, "hi", converted.Messages[0].StringContent())
	assert.Equal(t, "again", converted.Messages[1].StringContent())
	for _, diagnostic := range result.Diagnostics {
		assert.NotEqual(t, "hosted_tool_history_unsupported", diagnostic.Code)
	}
}

// TestResponsesCompactionWithRepeatedTypeMemberReachesChatMessages expands the
// blob a request carries even when the item spells its type member twice, so
// the private content never reaches the summary as an opaque item.
func TestResponsesCompactionWithRepeatedTypeMemberReachesChatMessages(t *testing.T) {
	summary := "目标：修复登录超时。"
	request := &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: json.RawMessage(`[{"type":"compaction","Type":"message","encrypted_content":"` +
			dto.EncodeCompactionContent(summary) + `"}]`),
	}
	result, err := ConvertRequest(context.Background(), goldenInfo(), types.RelayFormatOpenAI, request)
	require.NoError(t, err)

	converted, ok := result.Value.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Len(t, converted.Messages, 1)
	assert.Equal(t, summary, converted.Messages[0].StringContent())
}
