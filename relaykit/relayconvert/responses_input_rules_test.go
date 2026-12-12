package relayconvert

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"unicode/utf8"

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

// TestResponsesCompactionWithInvalidUTF8SummaryReachesEveryTarget pins that a
// compaction blob whose bytes are not valid UTF-8 reaches all three target
// protocols as the text the JSON form of the same message carries. The JSON
// encoding of the expanded input repairs the bytes, so a caller reading the
// converted DTO directly must see repaired text too.
func TestResponsesCompactionWithInvalidUTF8SummaryReachesEveryTarget(t *testing.T) {
	const want = "\uFFFD\uFFFDA"
	request := &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: json.RawMessage(`[{"type":"compaction","encrypted_content":"` +
			dto.CompactionContentPrefix + base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 'A'}) + `"}]`),
	}

	t.Run("chat", func(t *testing.T) {
		result, err := ConvertRequest(context.Background(), goldenInfo(), types.RelayFormatOpenAI, request)
		require.NoError(t, err)
		converted, ok := result.Value.(*dto.GeneralOpenAIRequest)
		require.True(t, ok)
		require.Len(t, converted.Messages, 1)
		text := converted.Messages[0].StringContent()
		assert.True(t, utf8.ValidString(text))
		assert.Equal(t, want, text)
	})

	t.Run("claude", func(t *testing.T) {
		result, err := ConvertRequest(context.Background(), claudeDefaultsMeta(func(string) int { return 1024 }), types.RelayFormatClaude, request)
		require.NoError(t, err)
		converted, ok := result.Value.(*dto.ClaudeRequest)
		require.True(t, ok)
		require.Len(t, converted.Messages, 1)
		parts, err := converted.Messages[0].ParseContent()
		require.NoError(t, err)
		require.NotEmpty(t, parts)
		require.NotNil(t, parts[0].Text)
		assert.True(t, utf8.ValidString(*parts[0].Text))
		assert.Equal(t, want, *parts[0].Text)
	})

	t.Run("gemini", func(t *testing.T) {
		result, err := ConvertRequest(context.Background(), goldenInfo(), types.RelayFormatGemini, request)
		require.NoError(t, err)
		converted, ok := result.Value.(*dto.GeminiChatRequest)
		require.True(t, ok)
		require.Len(t, converted.Contents, 1)
		require.NotEmpty(t, converted.Contents[0].Parts)
		text := converted.Contents[0].Parts[0].Text
		assert.True(t, utf8.ValidString(text))
		assert.Equal(t, want, text)
	})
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
