package relayconvert

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/texttools"
)

// RecoverChatToolCalls turns the tool calls a model wrote into its answer text
// into native ones. It answers false when the answer already carries a native
// call, because a model that used the native format must not also have prose
// read as one.
func RecoverChatToolCalls(response *dto.OpenAITextResponse) bool {
	if response == nil {
		return false
	}
	changed := false
	for index := range response.Choices {
		choice := &response.Choices[index]
		if len(choice.Message.ToolCalls) > 0 {
			continue
		}
		body := choice.Message.StringContent()
		calls, cleaned, found := texttools.Parse(body)
		if !found {
			continue
		}
		choice.Message.SetToolCalls(textToolCalls(calls))
		choice.Message.SetStringContent(cleaned)
		if choice.FinishReason == "stop" || choice.FinishReason == "" {
			choice.FinishReason = "tool_calls"
		}
		changed = true
	}
	return changed
}

func textToolCalls(calls []texttools.Call) []dto.ToolCallResponse {
	converted := make([]dto.ToolCallResponse, 0, len(calls))
	for _, call := range calls {
		converted = append(converted, dto.ToolCallResponse{
			ID:   "call_" + randomToolCallID(),
			Type: "function",
			Function: dto.FunctionResponse{
				Name:      call.Name,
				Arguments: string(call.Arguments),
			},
		})
	}
	return converted
}

// randomToolCallID is the identifier a recovered call gets. It only has to be
// unique within the answer, because the client sends it back with the result.
func randomToolCallID() string {
	buffer := make([]byte, 12)
	if _, err := rand.Read(buffer); err != nil {
		return "recovered"
	}
	return hex.EncodeToString(buffer)
}
