package relayconvert

import (
	"bytes"
	"encoding/json"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/internal/carry"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type reasoningTurn struct {
	token string
	tools []dto.ClaudeMediaMessage
}

func (turn reasoningTurn) digest() string { return carry.TurnDigest(turn.tools) }

func (turn *reasoningTurn) addTool(id, name, args string) {
	var input any
	decoder := json.NewDecoder(bytes.NewBufferString(args))
	decoder.UseNumber()
	if decoder.Decode(&input) != nil {
		input = args
	}
	turn.tools = append(turn.tools, dto.ClaudeMediaMessage{Id: id, Name: name, Input: input})
}

func chatTurn(message dto.Message) reasoningTurn {
	var turn reasoningTurn
	turn.token, _ = ChatCarrier(message.ReasoningDetails)
	for _, call := range message.ParseToolCalls() {
		turn.addTool(call.ID, call.Function.Name, call.Function.Arguments)
	}
	return turn
}

func claudeTurn(blocks []dto.ClaudeMediaMessage) reasoningTurn {
	var turn reasoningTurn
	for _, block := range blocks {
		switch block.Type {
		case "tool_use":
			turn.tools = append(turn.tools, block)
		case "redacted_thinking":
			if carry.IsCarrier(block.Data) {
				turn.token = block.Data
			}
		}
	}
	return turn
}

func geminiTurn(content dto.GeminiChatContent) reasoningTurn {
	var turn reasoningTurn
	for _, part := range content.Parts {
		var signature string
		if json.Unmarshal(part.ThoughtSignature, &signature) == nil && carry.IsCarrier(signature) {
			turn.token = signature
		}
		if call := part.FunctionCall; call != nil {
			turn.tools = append(turn.tools, dto.ClaudeMediaMessage{Id: call.ID, Name: call.FunctionName, Input: call.Arguments})
		}
	}
	return turn
}

func responsesTurn(items []dto.ResponsesOutput) reasoningTurn {
	var turn reasoningTurn
	for _, item := range items {
		switch item.Type {
		case "reasoning":
			if item.EncryptedContent != nil && carry.IsCarrier(*item.EncryptedContent) {
				turn.token = *item.EncryptedContent
			}
		case "function_call":
			turn.addTool(item.CallId, item.Name, item.ArgumentsString())
		}
	}
	return turn
}

func newestTurn(history any) (string, reasoningTurn) {
	switch request := history.(type) {
	case *dto.GeneralOpenAIRequest:
		for index := len(request.Messages) - 1; index >= 0; index-- {
			message := request.Messages[index]
			if message.Role == "assistant" {
				return "chat", chatTurn(message)
			}
		}
	case *dto.ClaudeRequest:
		for index := len(request.Messages) - 1; index >= 0; index-- {
			message := request.Messages[index]
			if message.Role == "assistant" {
				blocks, _ := message.ParseContent()
				return "claude", claudeTurn(blocks)
			}
		}
	case *dto.GeminiChatRequest:
		for index := len(request.Contents) - 1; index >= 0; index-- {
			content := request.Contents[index]
			if content.Role == "model" {
				return "gemini", geminiTurn(content)
			}
		}
	case *dto.OpenAIResponsesRequest:
		if bytes.Contains(request.Input, []byte("encrypted_content")) {
			var raw []json.RawMessage
			if json.Unmarshal(request.Input, &raw) == nil {
				items := responseHistory(raw)
				start, end := lastResponseTurn(items)
				return "responses", responsesTurn(items[start:end])
			}
		}
	}
	return "", reasoningTurn{}
}

func responseHistory(items []json.RawMessage) []dto.ResponsesOutput {
	entries := make([]dto.ResponsesOutput, len(items))
	for index, raw := range items {
		var header struct {
			Type             string          `json:"type"`
			Role             string          `json:"role"`
			EncryptedContent *string         `json:"encrypted_content"`
			CallID           string          `json:"call_id"`
			Name             string          `json:"name"`
			Arguments        json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(raw, &header) == nil {
			entries[index] = dto.ResponsesOutput{Type: header.Type, Role: header.Role, EncryptedContent: header.EncryptedContent, CallId: header.CallID, Name: header.Name, Arguments: header.Arguments}
		}
	}
	return entries
}

// An assistant response can include a reasoning item, a message and multiple
// tool calls. A user message or tool output separates two such responses.
func lastResponseTurn(items []dto.ResponsesOutput) (int, int) {
	end := len(items)
	for end > 0 && !assistantItem(items[end-1]) {
		end--
	}
	start := end
	for start > 0 && assistantItem(items[start-1]) {
		start--
	}
	return start, end
}

func assistantItem(item dto.ResponsesOutput) bool {
	return item.Role == "assistant" || item.Type == "reasoning" || item.Type == "function_call" || item.Type == "custom_tool_call"
}

func readLatestEnvelope(ring *carry.Keyring, history any, source, target string) (carry.Envelope, bool) {
	format, turn := newestTurn(history)
	if target != format || turn.token == "" {
		return carry.Envelope{}, false
	}
	envelope, ok := ring.Open(turn.token)
	if !ok || envelope.Source != source || envelope.Target != target || envelope.Turn != turn.digest() {
		return carry.Envelope{}, false
	}
	return envelope, true
}

// StripNativeReasoningCarriers removes gateway-only fields from a per-attempt
// copy. The original history stays available to subsequent retries.
func StripNativeReasoningCarriers(request any) {
	switch value := request.(type) {
	case *dto.GeneralOpenAIRequest:
		for index := range value.Messages {
			message := &value.Messages[index]
			if len(message.ReasoningDetails) > 0 {
				message.ReasoningDetails = StripChatCarrier(message.ReasoningDetails)
			}
		}
	case *dto.ClaudeRequest:
		StripGatewayCarriers(value)
	case *dto.GeminiChatRequest:
		for _, content := range value.Contents {
			for index := range content.Parts {
				part := &content.Parts[index]
				var signature string
				if json.Unmarshal(part.ThoughtSignature, &signature) == nil && carry.IsCarrier(signature) {
					part.ThoughtSignature = nil
				}
			}
		}
	case *dto.OpenAIResponsesRequest:
		stripResponsesCarriers(value)
	}
}

func stripResponsesCarriers(request *dto.OpenAIResponsesRequest) {
	if !bytes.Contains(request.Input, []byte("encrypted_content")) {
		return
	}
	var items []json.RawMessage
	if json.Unmarshal(request.Input, &items) != nil {
		return
	}
	changed := false
	kept := items[:0]
	for _, item := range items {
		if gjson.GetBytes(item, "type").Str == "reasoning" && carry.IsCarrier(gjson.GetBytes(item, "encrypted_content").Str) {
			changed = true
			if !gjson.GetBytes(item, "summary.0").Exists() && !gjson.GetBytes(item, "content.0").Exists() {
				continue
			}
			trimmed, err := sjson.DeleteBytes(item, "encrypted_content")
			if err != nil {
				continue
			}
			item = trimmed
		}
		kept = append(kept, item)
	}
	if changed {
		request.Input, _ = json.Marshal(kept)
	}
}
