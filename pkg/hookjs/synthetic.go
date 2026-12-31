package hookjs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/186526/new-api/common"
	"github.com/gin-gonic/gin"
)

// SyntheticProtocol names the response family a synthetic answer is written in.
// The middleware learns it from the route the request arrived on, so a script
// never has to guess the client's format.
type SyntheticProtocol string

const (
	SyntheticOpenAIChat      SyntheticProtocol = "openai_chat"
	SyntheticOpenAIResponses SyntheticProtocol = "openai_responses"
	SyntheticClaude          SyntheticProtocol = "claude_messages"
	SyntheticGemini          SyntheticProtocol = "gemini"
	SyntheticOpenAIDecisions SyntheticProtocol = "openai_decisions"
	SyntheticGeminiDecisions SyntheticProtocol = "gemini_decisions"
	SyntheticSystemOne       SyntheticProtocol = "systemone"
	SyntheticBodyLimit                         = 1 << 20
	syntheticFallbackMessage                   = "the gateway's request hook refused this request"
)

// ErrSyntheticBody reports a body that does not belong to the protocol it is
// answered in. The middleware treats it as a pass so a malformed script result
// never reaches a client in the wrong shape.
var ErrSyntheticBody = errors.New("hookjs synthetic body does not match the protocol")

// WriteSyntheticResponse answers the client with a complete protocol body
// instead of relaying the request. It writes a non-streaming body as one JSON
// document and wraps the same body in the protocol's frames when the client
// asked for a stream.
func WriteSyntheticResponse(c *gin.Context, protocol SyntheticProtocol, body []byte, stream bool) error {
	if len(body) == 0 || len(body) > SyntheticBodyLimit {
		return ErrSyntheticBody
	}
	document, err := syntheticDocument(protocol, body)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return ErrSyntheticBody
	}
	if stream {
		writeSyntheticStream(c, protocol, syntheticStream(protocol, document))
		return nil
	}
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(encoded)
	return nil
}

// SyntheticErrorBody answers the body a rejected request carries in the
// protocol the client used, so a non-2xx answer keeps the client's shape.
func SyntheticErrorBody(protocol SyntheticProtocol, status int, message string) []byte {
	if message == "" {
		message = syntheticFallbackMessage
	}
	var document map[string]any
	switch protocol {
	case SyntheticClaude:
		document = map[string]any{
			"type":  "error",
			"error": map[string]any{"type": claudeErrorType(status), "message": message},
		}
	case SyntheticSystemOne:
		document = map[string]any{"detail": map[string]any{"error_type": "hook_rejection", "message": message}}
	case SyntheticGeminiDecisions:
		document = map[string]any{
			"error": map[string]any{"code": status, "message": message, "status": common.GeminiStatus(status)},
		}
	case SyntheticGemini:
		document = map[string]any{
			"error": map[string]any{"code": status, "message": message, "status": http.StatusText(status)},
		}
	default:
		document = map[string]any{
			"error": map[string]any{
				"message": message,
				"type":    openAIErrorType(status),
				"code":    status,
			},
		}
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return []byte(`{"error":{"message":"request refused"}}`)
	}
	return encoded
}

func claudeErrorType(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	default:
		return "api_error"
	}
}

func openAIErrorType(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusTooManyRequests:
		return "rate_limit_exceeded"
	default:
		return "gateway_error"
	}
}

// syntheticDocument decodes a script body and checks that it is an answer of
// the protocol the route speaks. A body of another protocol is refused, so a
// script cannot hand a client a document its protocol does not define.
func syntheticDocument(protocol SyntheticProtocol, body []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: body is not a JSON object", ErrSyntheticBody)
	}
	var document map[string]any
	if err := json.Unmarshal(trimmed, &document); err != nil || document == nil {
		return nil, fmt.Errorf("%w: body is not a JSON object", ErrSyntheticBody)
	}
	if !matchesProtocol(protocol, document) {
		return nil, fmt.Errorf("%w: body is not a %s answer", ErrSyntheticBody, protocol)
	}
	return document, nil
}

func matchesProtocol(protocol SyntheticProtocol, document map[string]any) bool {
	switch protocol {
	case SyntheticOpenAIChat:
		text, _ := document["object"].(string)
		return text == "chat.completion" && hasMember(document, "choices")
	case SyntheticOpenAIResponses:
		text, _ := document["object"].(string)
		return text == "response" && (hasMember(document, "output") || hasMember(document, "incomplete_details"))
	case SyntheticClaude:
		text, _ := document["type"].(string)
		return text == "message" && hasMember(document, "content") && hasMember(document, "role")
	case SyntheticGemini:
		_, ok := document["candidates"].([]any)
		return ok
	case SyntheticOpenAIDecisions:
		answers, ok := document["answers"].([]any)
		return ok && len(answers) > 0
	case SyntheticSystemOne, SyntheticGeminiDecisions:
		answers, ok := document["answers"].(map[string]any)
		return ok && len(answers) > 0
	default:
		return false
	}
}

func hasMember(document map[string]any, key string) bool {
	value, ok := document[key]
	return ok && value != nil
}

// syntheticStream answers the frames a streaming client reads, ending in the
// terminal event of its protocol.
func syntheticStream(protocol SyntheticProtocol, document map[string]any) [][]byte {
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil
	}
	switch protocol {
	case SyntheticOpenAIChat:
		return [][]byte{[]byte("data: " + string(encoded) + "\n\n"), []byte("data: [DONE]\n\n")}
	case SyntheticOpenAIResponses:
		return [][]byte{[]byte("event: response.completed\ndata: " + string(encoded) + "\n\n")}
	case SyntheticClaude:
		return claudeStream(document)
	case SyntheticGemini:
		return [][]byte{[]byte("data: " + string(encoded) + "\n\n")}
	default:
		return [][]byte{[]byte("data: " + string(encoded) + "\n\n")}
	}
}

// claudeStream wraps a Claude message in the event sequence the SDKs read. The
// message body already carries the final content, so the deltas repeat its text
// and the stop event closes the message.
func claudeStream(document map[string]any) [][]byte {
	messageID, _ := document["id"].(string)
	model, _ := document["model"].(string)
	stopReason := document["stop_reason"]
	events := [][]byte{
		claudeSSE("message_start", mustJSON(map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id": messageID, "type": "message", "role": "assistant", "model": model,
				"content": []any{}, "stop_reason": nil,
				"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
			},
		})),
	}
	for index, block := range claudeTextBlocks(document) {
		events = append(events,
			claudeSSE("content_block_start", mustJSON(map[string]any{
				"type": "content_block_start", "index": index,
				"content_block": map[string]any{"type": "text", "text": ""},
			})),
		)
		if text, ok := block["text"].(string); ok && text != "" {
			events = append(events, claudeSSE("content_block_delta", mustJSON(map[string]any{
				"type": "content_block_delta", "index": index,
				"delta": map[string]any{"type": "text_delta", "text": text},
			})))
		}
		events = append(events, claudeSSE("content_block_stop", mustJSON(map[string]any{"type": "content_block_stop", "index": index})))
	}
	events = append(events,
		claudeSSE("message_delta", mustJSON(map[string]any{
			"type": "message_delta", "delta": map[string]any{"stop_reason": stopReason},
			"usage": map[string]any{"output_tokens": 0},
		})),
		claudeSSE("message_stop", mustJSON(map[string]any{"type": "message_stop"})),
	)
	return events
}

func claudeTextBlocks(document map[string]any) []map[string]any {
	content, _ := document["content"].([]any)
	blocks := make([]map[string]any, 0, len(content))
	for _, block := range content {
		if part, ok := block.(map[string]any); ok {
			blocks = append(blocks, part)
		}
	}
	return blocks
}

func mustJSON(value any) []byte {
	encoded, _ := json.Marshal(value)
	return encoded
}

func claudeSSE(event string, payload []byte) []byte {
	return []byte("event: " + event + "\ndata: " + string(payload) + "\n\n")
}

func writeSyntheticStream(c *gin.Context, protocol SyntheticProtocol, frames [][]byte) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	for _, frame := range frames {
		_, _ = c.Writer.Write(frame)
	}
	c.Writer.Flush()
}
