package relayconvert

import (
	"encoding/json"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/internal/carry"
	sharedgemini "github.com/186526/new-api/relaykit/relayconvert/internal/shared/gemini"
)

// RestoreReasoning replays only the newest authenticated provider state. A
// missed match leaves the converted request with its native fields alone.
func RestoreReasoning(secret []byte, history, output any) {
	StripNativeReasoningCarriers(output)
	target, turn := newestTurn(history)
	if turn.token == "" {
		return
	}
	ring, err := carry.NewKeyring("relay", secret)
	if err != nil {
		return
	}
	envelope, ok := ring.Open(turn.token)
	if !ok || envelope.Target != target || envelope.Turn != turn.digest() || len(envelope.Reasoning) == 0 {
		return
	}
	raw := envelope.Reasoning[len(envelope.Reasoning)-1]
	switch request := output.(type) {
	case *dto.GeneralOpenAIRequest:
		if envelope.Source == "chat" {
			restoreChat(request, raw)
		}
	case *dto.ClaudeRequest:
		if envelope.Source == "claude" {
			restoreClaude(request, raw)
		}
	case *dto.GeminiChatRequest:
		if envelope.Source == "gemini" {
			restoreGemini(request, raw)
		}
	case *dto.OpenAIResponsesRequest:
		if envelope.Source == "responses" {
			restoreResponses(request, raw)
		}
	}
}

func restoreChat(request *dto.GeneralOpenAIRequest, raw json.RawMessage) {
	for index := len(request.Messages) - 1; index >= 0; index-- {
		message := &request.Messages[index]
		if message.Role != "assistant" {
			continue
		}
		if len(message.ReasoningDetails) == 0 {
			message.ReasoningDetails = raw
		}
		return
	}
}

func restoreClaude(request *dto.ClaudeRequest, raw json.RawMessage) {
	var signed []dto.ClaudeMediaMessage
	if json.Unmarshal(raw, &signed) != nil || len(signed) == 0 {
		return
	}
	for index := len(request.Messages) - 1; index >= 0; index-- {
		message := &request.Messages[index]
		if message.Role != "assistant" {
			continue
		}
		if message.IsStringContent() {
			text := message.GetStringContent()
			message.Content = append(signed, dto.ClaudeMediaMessage{Type: "text", Text: &text})
			return
		}
		blocks, err := message.ParseContent()
		if err == nil && len(claudeReasoning(blocks)) == 0 {
			message.Content = append(signed, blocks...)
		}
		return
	}
}

func restoreGemini(request *dto.GeminiChatRequest, raw json.RawMessage) {
	var signatures map[int]json.RawMessage
	if json.Unmarshal(raw, &signatures) != nil {
		return
	}
	for index := len(request.Contents) - 1; index >= 0; index-- {
		content := request.Contents[index]
		if content.Role != "model" {
			continue
		}
		for offset, signature := range signatures {
			if offset < 0 || offset >= len(content.Parts) {
				continue
			}
			part := &content.Parts[offset]
			var current string
			if len(part.ThoughtSignature) == 0 || json.Unmarshal(part.ThoughtSignature, &current) == nil && current == sharedgemini.ThoughtSignatureBypassValue {
				part.ThoughtSignature = signature
			}
		}
		return
	}
}

func restoreResponses(request *dto.OpenAIResponsesRequest, raw json.RawMessage) {
	var items, restored []json.RawMessage
	if json.Unmarshal(request.Input, &items) != nil || json.Unmarshal(raw, &restored) != nil {
		return
	}
	metadata := responseHistory(items)
	start, end := lastResponseTurn(metadata)
	if start == end || len(responseReasoning(metadata[start:end])) != 0 {
		return
	}
	joined := append([]json.RawMessage{}, items[:start]...)
	joined = append(joined, restored...)
	joined = append(joined, items[start:]...)
	request.Input, _ = json.Marshal(joined)
}
