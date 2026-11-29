package geminichat_test

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConvertRequestAcceptsNullGeminiTools drives the whole Gemini-to-OpenAI
// route, including the tool extraction that runs before the converter. A
// client that marshals an absent tools member writes "tools": null, which
// master accepted and the tool list reader had started rejecting.
func TestConvertRequestAcceptsNullGeminiTools(t *testing.T) {
	request := &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "weather?"}}}},
		Tools:    json.RawMessage("null"),
	}

	result, err := relayconvert.ConvertRequest(nil, nil, types.RelayFormatOpenAI, request)
	require.NoError(t, err)

	converted, ok := result.Value.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Len(t, converted.Messages, 1)
	assert.Equal(t, "weather?", converted.Messages[0].StringContent())
	assert.Empty(t, converted.Tools, "null tools carry no definitions")
}
