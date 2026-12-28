package relayconvert

import (
	"encoding/json"
	"strconv"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/internal/carry"
	sharedgemini "github.com/186526/new-api/relaykit/relayconvert/internal/shared/gemini"
)

// PreserveReasoning is a host boundary, called once after all conversion hops.
// A native answer retains its own state. A converted answer receives only
// provider-specific opaque items, never the entire transcript.
func PreserveReasoning(secret []byte, history, source, answer any) bool {
	from, state := opaqueReasoning(source)
	if len(state) == 0 || len(state) > carry.MaxCarrierBytes {
		return false
	}
	target, turn := answerTurn(answer)
	if target == "" || from == target {
		return false
	}
	ring, err := carry.NewKeyring("relay", secret)
	if err != nil {
		return false
	}
	envelope := carry.Envelope{Source: from, Target: target, Turn: turn.digest()}
	if previous, ok := readLatestEnvelope(ring, history, from, target); ok {
		envelope.Reasoning = previous.Reasoning
	}
	envelope.Reasoning = append(envelope.Reasoning, state)
	envelope = ring.TrimReasoning(envelope, carry.DefaultReasoningRounds)
	token, err := ring.Seal(envelope)
	if err == carry.ErrTooLarge && len(envelope.Reasoning) > 1 {
		token, err = ring.Seal(ring.TrimReasoning(envelope, 1))
	}
	return err == nil && attachReasoning(answer, token)
}

func opaqueReasoning(source any) (string, json.RawMessage) {
	switch value := source.(type) {
	case *dto.ClaudeResponse:
		if value != nil {
			return "claude", claudeReasoning(value.Content)
		}
	case *dto.OpenAITextResponse:
		if value != nil && len(value.Choices) == 1 {
			return "chat", chatReasoning(value.Choices[0].ReasoningDetails)
		}
	case *dto.OpenAIResponsesResponse:
		if value != nil {
			return "responses", responseReasoning(value.Output)
		}
	case *dto.GeminiChatResponse:
		if value != nil && len(value.Candidates) == 1 {
			return "gemini", geminiReasoning(value.Candidates[0].Content.Parts)
		}
	}
	return "", nil
}

func claudeReasoning(blocks []dto.ClaudeMediaMessage) json.RawMessage {
	var signed []dto.ClaudeMediaMessage
	for _, block := range blocks {
		switch block.Type {
		case "thinking":
			if block.Signature != "" && block.Thinking != nil {
				signed = append(signed, dto.ClaudeMediaMessage{Type: block.Type, Thinking: block.Thinking, Signature: block.Signature})
			}
		case "redacted_thinking":
			if block.Data != "" && !carry.IsCarrier(block.Data) {
				signed = append(signed, dto.ClaudeMediaMessage{Type: block.Type, Data: block.Data})
			}
		}
	}
	if len(signed) == 0 {
		return nil
	}
	raw, _ := json.Marshal(signed)
	return raw
}

func chatReasoning(details json.RawMessage) json.RawMessage {
	var entries []json.RawMessage
	if json.Unmarshal(details, &entries) != nil {
		return nil
	}
	var encrypted []json.RawMessage
	for _, raw := range entries {
		var item struct{ Type, Data string }
		if json.Unmarshal(raw, &item) == nil && item.Type == "reasoning.encrypted" && item.Data != "" && !carry.IsCarrier(item.Data) {
			encrypted = append(encrypted, raw)
		}
	}
	if len(encrypted) == 0 {
		return nil
	}
	raw, _ := json.Marshal(encrypted)
	return raw
}

func responseReasoning(output []dto.ResponsesOutput) json.RawMessage {
	var items []dto.ResponsesOutput
	for _, item := range output {
		if item.Type == "reasoning" && item.EncryptedContent != nil && *item.EncryptedContent != "" && !carry.IsCarrier(*item.EncryptedContent) {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return nil
	}
	raw, _ := json.Marshal(items)
	return raw
}

func geminiReasoning(parts []dto.GeminiPart) json.RawMessage {
	signatures := map[int]json.RawMessage{}
	for index, part := range parts {
		var value string
		if json.Unmarshal(part.ThoughtSignature, &value) == nil && value != "" && !carry.IsCarrier(value) && value != sharedgemini.ThoughtSignatureBypassValue {
			signatures[index] = part.ThoughtSignature
		}
	}
	if len(signatures) == 0 {
		return nil
	}
	raw, _ := json.Marshal(signatures)
	return raw
}

func answerTurn(answer any) (string, reasoningTurn) {
	switch value := answer.(type) {
	case *dto.OpenAITextResponse:
		if value != nil && len(value.Choices) == 1 {
			return "chat", chatTurn(value.Choices[0].Message)
		}
	case *dto.ClaudeResponse:
		if value != nil {
			return "claude", claudeTurn(value.Content)
		}
	case *dto.GeminiChatResponse:
		if value != nil && len(value.Candidates) == 1 {
			return "gemini", geminiTurn(value.Candidates[0].Content)
		}
	case *dto.OpenAIResponsesResponse:
		if value != nil {
			return "responses", responsesTurn(value.Output)
		}
	}
	return "", reasoningTurn{}
}

func attachReasoning(answer any, token string) bool {
	switch value := answer.(type) {
	case *dto.OpenAITextResponse:
		message := &value.Choices[0].Message
		details := message.ReasoningDetails
		if len(details) == 0 {
			details = json.RawMessage("[]")
		}
		if updated, ok := WriteChatCarrier(details, token); ok {
			message.ReasoningDetails = updated
			return true
		}
	case *dto.ClaudeResponse:
		if len(claudeReasoning(value.Content)) == 0 {
			block := dto.ClaudeMediaMessage{Type: "redacted_thinking", Data: token}
			value.Content = append([]dto.ClaudeMediaMessage{block}, value.Content...)
			return true
		}
	case *dto.GeminiChatResponse:
		parts := value.Candidates[0].Content.Parts
		if len(parts) > 0 && len(geminiReasoning(parts)) == 0 {
			parts[0].ThoughtSignature = json.RawMessage(strconv.Quote(token))
			return true
		}
	case *dto.OpenAIResponsesResponse:
		if len(responseReasoning(value.Output)) == 0 {
			item := dto.ResponsesOutput{Type: "reasoning", EncryptedContent: &token}
			value.Output = append([]dto.ResponsesOutput{item}, value.Output...)
			return true
		}
	}
	return false
}
