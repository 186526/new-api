package ir

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

type Lifecycle string

const (
	Started   Lifecycle = "started"
	Delta     Lifecycle = "delta"
	Completed Lifecycle = "completed"
	Failed    Lifecycle = "failed"
)

type Failure struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// Outcome follows a logical response, including chunks that emit no output.
type Outcome struct {
	Usage       *dto.Usage
	Diagnostics []types.ConversionDiagnostic
	Error       *Failure
}

type Response struct {
	Route
	Outcome
	ID    string
	Model string
	Raw   json.RawMessage
	Body  ResponseBody
}

// Event is a single upstream event. End of transport still belongs to the
// stream finalizer, even after a protocol has emitted its last content delta.
type Event struct {
	Response
	Phase Lifecycle
	Type  string
	Index int
	Text  string
}

type ResponseBody interface{ responseBody() }
type ConversationResponse struct {
	Messages []Message
	Hosted   HostedResponseSet
}
type ImageResponse struct{ Images []MediaRef }
type AudioResponse struct {
	Text  string
	Audio *MediaRef
}
type EmbeddingResponse struct{ Vectors json.RawMessage }
type RerankResponse struct{ Results json.RawMessage }
type ModerationResponse struct{ Results json.RawMessage }
type RealtimeResponse struct{ SessionID string }
type TaskResponse struct {
	Status    string
	Artifacts json.RawMessage
}
type DecisionResponse struct{ Answers json.RawMessage }
type ToolResponse struct{ Result json.RawMessage }

func (*ConversationResponse) responseBody() {}
func (*ImageResponse) responseBody()        {}
func (*AudioResponse) responseBody()        {}
func (*EmbeddingResponse) responseBody()    {}
func (*RerankResponse) responseBody()       {}
func (*ModerationResponse) responseBody()   {}
func (*RealtimeResponse) responseBody()     {}
func (*TaskResponse) responseBody()         {}
func (*DecisionResponse) responseBody()     {}
func (*ToolResponse) responseBody()         {}

// DecodeResponse borrows raw. A media-only response never enters a JSON
// decoder, and fields that may contain large arrays point into raw.
func DecodeResponse(route Route, raw []byte) (*Response, error) {
	result := &Response{Route: route, Raw: raw}
	if route.Family == Audio && route.Operation == "speech" {
		result.Body = &AudioResponse{Audio: &MediaRef{Kind: "audio"}}
		return result, nil
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid %s response", route.Protocol)
	}
	root := gjson.ParseBytes(raw)
	result.ID = root.Get("id").String()
	result.Model = root.Get("model").String()
	failure := root.Get("error")
	if route.Protocol == types.RelayFormatOpenAIResponses && !failure.Exists() {
		failure = root.Get("response.error")
	}
	if failure.IsObject() {
		result.Error = &Failure{Code: failure.Get("code").String(), Message: failure.Get("message").String()}
	} else if failure.Type == gjson.String && strings.TrimSpace(failure.Str) != "" {
		result.Error = &Failure{Message: failure.Str}
	}
	usage, err := decodeUsage(route, root)
	if err != nil {
		return nil, err
	}
	result.Usage = usage
	result.Body = decodeOutput(route, root, raw)
	if result.Body == nil {
		return nil, fmt.Errorf("unknown response family %q", route.Family)
	}
	return result, nil
}

func decodeUsage(route Route, root gjson.Result) (*dto.Usage, error) {
	usage := root.Get("usage")
	switch route.Protocol {
	case types.RelayFormatOpenAIResponses:
		if !usage.Exists() {
			usage = root.Get("response.usage")
		}
	case types.RelayFormatClaude:
		if !usage.Exists() {
			usage = root.Get("message.usage")
		}
	case types.RelayFormatGemini:
		usage = root.Get("usageMetadata")
	}
	if !usage.Exists() || usage.Type == gjson.Null {
		return nil, nil
	}
	var snapshot *dto.BillingUsage
	switch route.Protocol {
	case types.RelayFormatClaude:
		var native dto.ClaudeUsage
		if err := json.Unmarshal([]byte(usage.Raw), &native); err != nil {
			return nil, err
		}
		snapshot = dto.NewClaudeMessagesBillingUsage(&native)
	case types.RelayFormatGemini:
		var metadata dto.GeminiUsageMetadata
		if err := json.Unmarshal([]byte(usage.Raw), &metadata); err != nil {
			return nil, err
		}
		snapshot = dto.NewGeminiChatBillingUsage(&metadata)
	default:
		var native dto.Usage
		if err := json.Unmarshal([]byte(usage.Raw), &native); err != nil {
			return nil, err
		}
		if route.Protocol != types.RelayFormatOpenAIResponses {
			return &native, nil
		}
		snapshot = dto.NewOpenAIResponsesBillingUsage(&native)
	}
	result, _ := snapshot.CanonicalUsage()
	return result, nil
}

func decodeImages(data gjson.Result) *ImageResponse {
	images := &ImageResponse{}
	keep := func(path string, item gjson.Result) {
		for _, field := range []string{"url", "b64_json"} {
			payload := item.Get(field)
			if payload.Type == gjson.String && payload.Str != "" {
				images.Images = append(images.Images, MediaRef{Kind: "image", Path: path})
				return
			}
		}
	}
	if data.IsObject() {
		keep("data", data)
	} else if data.IsArray() {
		data.ForEach(func(index, item gjson.Result) bool {
			keep("data."+index.String(), item)
			return true
		})
	}
	return images
}

func decodeOutput(route Route, root gjson.Result, raw []byte) ResponseBody {
	member := func(keys ...string) json.RawMessage {
		for _, key := range keys {
			value := root.Get(key)
			if value.Exists() {
				offset := value.Index
				return raw[offset : offset+len(value.Raw)]
			}
		}
		return nil
	}
	switch route.Family {
	case Conversation:
		return decodeAnswer(route, root)
	case Audio:
		return &AudioResponse{Text: root.Get("text").String()}
	case Image:
		return decodeImages(root.Get("data"))
	case Embedding:
		return &EmbeddingResponse{Vectors: member("data", "embeddings", "embedding")}
	case Rerank:
		return &RerankResponse{Results: member("results")}
	case Moderation:
		return &ModerationResponse{Results: member("results")}
	case Realtime:
		return &RealtimeResponse{SessionID: root.Get("session.id").String()}
	case Task:
		return &TaskResponse{Status: root.Get("status").String(), Artifacts: member("artifacts")}
	case Decision:
		return &DecisionResponse{Answers: member("answers")}
	case Tool:
		result := member("result", "search_results")
		if len(result) == 0 {
			result = raw
		}
		return &ToolResponse{Result: result}
	}
	return nil
}

func decodeAnswer(route Route, root gjson.Result) *ConversationResponse {
	answer := &ConversationResponse{}
	var content ConversationRequest
	appendMessage := func(path string, part gjson.Result) {
		message := Message{Role: "assistant", Content: content.hookContent(path, part)}
		answer.Messages = append(answer.Messages, message)
	}
	switch route.Protocol {
	case types.RelayFormatClaude:
		appendMessage("content", root.Get("content"))
	case types.RelayFormatGemini:
		for index, item := range root.Get("candidates").Array() {
			appendMessage(fmt.Sprintf("candidates.%d.content.parts", index), item.Get("content.parts"))
		}
	case types.RelayFormatOpenAIResponses:
		for index, item := range root.Get("output").Array() {
			if item.Get("type").String() == "message" {
				appendMessage(fmt.Sprintf("output.%d.content", index), item.Get("content"))
			}
		}
	case string(types.RelayFormatOpenAI):
		for index, item := range root.Get("choices").Array() {
			appendMessage(fmt.Sprintf("choices.%d.message.content", index), item.Get("message.content"))
			answer.Messages[index].ToolCalls = json.RawMessage(item.Get("message.tool_calls").Raw)
		}
	}
	return answer
}

func DecodeEvent(route Route, raw []byte) (*Event, error) {
	result, err := DecodeResponse(route, raw)
	if err != nil {
		return nil, err
	}
	root := gjson.ParseBytes(raw)
	event := &Event{Response: *result, Phase: Delta, Type: root.Get("type").String(), Index: int(root.Get("index").Int())}
	switch event.Type {
	case "response.created", "message_start", "session.created":
		event.Phase = Started
	case "message_stop", "response.completed", "response.done", "response.incomplete":
		event.Phase = Completed
	case "error", "response.failed", "response.error", "response.cancelled", "response.canceled":
		event.Phase = Failed
	}
	switch route.Protocol {
	case string(types.RelayFormatOpenAI):
		event.Index = int(root.Get("choices.0.index").Int())
		event.Text = root.Get("choices.0.delta.content").String()
		if root.Get("choices.0.finish_reason").String() != "" {
			event.Phase = Completed
		}
	case types.RelayFormatOpenAIResponses:
		event.Index = int(root.Get("output_index").Int())
		event.Text = root.Get("delta").String()
	case types.RelayFormatClaude:
		event.Text = root.Get("delta.text").String()
	case types.RelayFormatGemini:
		event.Index = int(root.Get("candidates.0.index").Int())
		event.Text = root.Get("candidates.0.content.parts.0.text").String()
		if reason := root.Get("candidates.0.finishReason").String(); reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
			event.Phase = Completed
		}
	}
	if event.Error != nil {
		event.Phase = Failed
	}
	return event, nil
}
