package relayconvert

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/internal/carry"
	"github.com/stretchr/testify/require"
)

func TestReasoningRoundTripValidatesToolAndNativeState(t *testing.T) {
	key := []byte(strings.Repeat("s", 32))
	source := &dto.ClaudeResponse{Content: []dto.ClaudeMediaMessage{{Type: "redacted_thinking", Data: "opaque"}}}
	target := &dto.OpenAITextResponse{Choices: []dto.OpenAITextResponseChoice{{Message: dto.Message{Role: "assistant", Content: "answer"}}}}
	msg := &target.Choices[0].Message
	msg.SetToolCalls([]dto.ToolCallRequest{{ID: "a", Type: "function", Function: dto.FunctionRequest{Name: "Read", Arguments: `{"id":42}`}}})
	PreserveReasoning(key, nil, source, target)
	token, ok := ChatCarrier(msg.ReasoningDetails)
	require.True(t, ok)
	require.NotContains(t, token, "opaque")
	for _, test := range []struct {
		name    string
		change  func(*dto.Message)
		secret  []byte
		restore bool
	}{
		{"original", func(*dto.Message) {}, key, true},
		{"edit visible text", func(msg *dto.Message) { msg.Content = "edited" }, key, true},
		{"changed tool", func(msg *dto.Message) { msg.ToolCalls = nil }, key, false},
		{"rotated", func(*dto.Message) {}, []byte(strings.Repeat("x", 32)), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := &dto.GeneralOpenAIRequest{Messages: []dto.Message{*msg}}
			test.change(&in.Messages[0])
			out := &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{{Role: "assistant", Content: "answer"}}}
			RestoreReasoning(test.secret, in, out)
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.Equal(t, test.restore, strings.Contains(string(raw), "opaque"))
			StripNativeReasoningCarriers(in)
			require.Nil(t, in.Messages[0].ReasoningDetails)
		})
	}
	out := &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "redacted_thinking", Data: "native"}}}}}
	RestoreReasoning(key, &dto.GeneralOpenAIRequest{Messages: []dto.Message{*msg}}, out)
	blocks, err := out.Messages[0].ParseContent()
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	require.Equal(t, "native", blocks[0].Data)
}

func TestReasoningRoundTripRetainsTwoAndCapsSize(t *testing.T) {
	secret := []byte(strings.Repeat("z", 32))
	ring, err := carry.NewKeyring("relay", secret)
	require.NoError(t, err)
	history := &dto.GeneralOpenAIRequest{}
	for _, data := range []string{"one", "two", "three", strings.Repeat("x", carry.MaxCarrierBytes)} {
		target := &dto.OpenAITextResponse{Choices: []dto.OpenAITextResponseChoice{{Message: dto.Message{Role: "assistant"}}}}
		source := &dto.OpenAIResponsesResponse{Output: []dto.ResponsesOutput{{Type: "reasoning", EncryptedContent: &data}}}
		PreserveReasoning(secret, history, source, target)
		msg := target.Choices[0].Message
		token, found := ChatCarrier(msg.ReasoningDetails)
		if len(data) >= carry.MaxCarrierBytes {
			require.False(t, found)
			continue
		}
		require.True(t, found)
		envelope, ok := ring.Open(token)
		require.True(t, ok)
		if data == "three" {
			require.Len(t, envelope.Reasoning, 2)
			require.Contains(t, string(envelope.Reasoning[0]), "two")
			require.Contains(t, string(envelope.Reasoning[1]), "three")
		}
		history.Messages = append(history.Messages, msg)
	}
}

func TestReasoningRoundTripGeminiViaResponses(t *testing.T) {
	key := []byte(strings.Repeat("q", 32))
	parts := []dto.GeminiPart{{Text: "answer", ThoughtSignature: json.RawMessage(`"native-signature"`)}}
	source := &dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{Content: dto.GeminiChatContent{Role: "model", Parts: parts}}}}
	answer := &dto.OpenAIResponsesResponse{Output: []dto.ResponsesOutput{{Type: "message", Role: "assistant"}}}
	PreserveReasoning(key, nil, source, answer)
	raw, err := json.Marshal(answer.Output)
	require.NoError(t, err)
	require.Contains(t, string(raw), carry.Prefix)
	in := &dto.OpenAIResponsesRequest{Input: raw}
	out := &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{{Role: "model", Parts: []dto.GeminiPart{{Text: "answer"}}}}}
	RestoreReasoning(key, in, out)
	require.Equal(t, `"native-signature"`, string(out.Contents[0].Parts[0].ThoughtSignature))
	StripNativeReasoningCarriers(in)
	require.NotContains(t, string(in.Input), carry.Prefix)
}

func TestReasoningStripKeepsResponsesSummary(t *testing.T) {
	input := &dto.OpenAIResponsesRequest{Input: json.RawMessage(`[{"type":"reasoning","summary":[{"type":"summary_text","text":"kept"}],"encrypted_content":"newapi:v2:opaque"},{"type":"reasoning","encrypted_content":"native"}]`)}
	StripNativeReasoningCarriers(input)
	require.JSONEq(t, `[{"type":"reasoning","summary":[{"type":"summary_text","text":"kept"}]},{"type":"reasoning","encrypted_content":"native"}]`, string(input.Input))
}
