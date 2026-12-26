package mistral

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
)

var mistralToolCallIdRegexp = regexp.MustCompile("^[a-zA-Z0-9]{9}$")

// requestOpenAI2Mistral forwards the body the client sent and rewrites only the
// members Mistral rejects. The upstream prompt cache is keyed on the request
// body, so rebuilding the request with this struct's member order and defaults
// misses the cache on every call, and an uncached prompt is billed at ten times
// the input rate. It is therefore the conversion for a request the relay
// forwards as the client wrote it, which is the plain chat entry only.
//
// The rewritten members are: a tool_calls[].id or tool_call_id that is not nine
// alphanumerics, a role of "developer", which becomes "system", the content of a
// tool message, which becomes the string of its text parts, the empty content of
// an assistant message that carries tool calls, which becomes null, and the
// top-level "group", "store" and "user" members together with the message-level
// "name" member, which are dropped. Every other member keeps its value.
func requestOpenAI2Mistral(c *gin.Context, request *dto.GeneralOpenAIRequest, ledger bodyLedger) ([]byte, error) {
	raw, err := clientRequestBody(c, request)
	if err != nil {
		return nil, err
	}
	body, err := mistralRequestBody(raw, request, ledger)
	if err != nil {
		return nil, err
	}
	return common.Marshal(body)
}

// requestTypedOpenAI2Mistral rewrites a request the adaptor built itself, which
// is what a Claude-format request and a bridged Responses or Gemini request
// become before they reach Mistral. The stored body cannot be reused there: on
// /v1/messages it holds the Claude document the client sent and on a bridged
// attempt the Responses or Gemini one, so reading it as a chat request would
// ignore the conversion.
func requestTypedOpenAI2Mistral(request *dto.GeneralOpenAIRequest, ledger bodyLedger) ([]byte, error) {
	raw, err := common.Marshal(request)
	if err != nil {
		return nil, err
	}
	return mistralRequestBody(raw, request, ledger)
}

// bodyLedger is the ledger the forwarded body is written for. The body may carry
// the client's own metadata, so the member is enforced here rather than only on
// the parsed request: a client that sends the Vibe tags with every call would
// otherwise keep a request on the API ledger from ever reaching it.
type bodyLedger int

const (
	// bodyLedgerUnchanged keeps the client's tags, which is the shape of a
	// request the relay does not forward itself.
	bodyLedgerUnchanged bodyLedger = iota
	// bodyLedgerVibe adds the tags so the upstream bills the Vibe allowance.
	bodyLedgerVibe
	// bodyLedgerAPI removes the tags so the upstream bills the API allowance.
	bodyLedgerAPI
)

// clientRequestBody is the body the client sent. A channel tried without a
// stored body falls back to the body the caller parsed. A storage that holds
// nothing counts as no storage: the channel test in controller/channel-test.go
// builds a request with no body, so the relay records a storage of zero bytes
// for it, and parsing those bytes fails with "unexpected end of JSON input"
// before the parsed request is ever read.
func clientRequestBody(c *gin.Context, request *dto.GeneralOpenAIRequest) ([]byte, error) {
	if c != nil && c.Request != nil {
		storage, err := common.GetBodyStorage(c)
		if err == nil {
			body, err := storage.Bytes()
			if err != nil {
				return nil, err
			}
			if len(body) > 0 {
				return body, nil
			}
		}
	}
	if request == nil {
		return nil, errors.New("the request body is neither stored nor parsed")
	}
	return common.Marshal(request)
}

// mistralRequestBody parses the client body and rewrites the members Mistral
// rejects. Each member stays a json.RawMessage, which keeps its value. The map
// is marshalled again at the end, so the top-level keys come out sorted.
func mistralRequestBody(raw []byte, request *dto.GeneralOpenAIRequest, ledger bodyLedger) (json.RawMessage, error) {
	var body map[string]json.RawMessage
	if err := common.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	var messages []json.RawMessage
	if err := common.Unmarshal(body["messages"], &messages); err != nil {
		return nil, err
	}
	for i := range messages {
		rewritten, err := rewriteMistralMessage(messages[i])
		if err != nil {
			return nil, err
		}
		messages[i] = rewritten
	}
	encoded, err := common.Marshal(messages)
	if err != nil {
		return nil, err
	}
	body["messages"] = encoded
	// The model the client asked for is not the model the channel maps it to.
	// The relay layer resolves the mapping before the adaptor runs, so the
	// mapped name is the one the upstream accepts.
	if request != nil && request.Model != "" {
		model, err := common.Marshal(request.Model)
		if err != nil {
			return nil, err
		}
		body["model"] = model
	}
	// Neither of the first two members is declared by Mistral, which rejects the
	// whole request with 422 "Extra inputs are not permitted" on any member it
	// does not know. The "group" member is the Playground's choice of a relay
	// group, read and consumed by the distributor before the adaptor runs;
	// "store" has no Mistral meaning at all, and a channel that does not set
	// disable_store would otherwise forward it. The top-level "user" member is
	// the third of them: it is the OpenAI end-user identifier, Mistral has its
	// own name for it, and a request carrying it is answered with 422 on
	// "user" alone. Only the top level is dropped; the "name" member inside a
	// message is a different member and is dropped in rewriteMistralMessage.
	delete(body, "group")
	delete(body, "store")
	delete(body, "user")
	// This client-side container can include private fields. The profile has
	// already extracted its session and message IDs.
	delete(body, "client_metadata")
	rewriteOpenAIMembersMistralDoesNotDeclare(body)
	// A session the adaptor resolved from a request header is written here as
	// well, because the plain chat entry forwards the client's own bytes and
	// the struct member never reaches that path. An explicit client value wins.
	if request != nil && request.PromptCacheKey != "" {
		if _, exists := body["prompt_cache_key"]; !exists {
			encoded, err := common.Marshal(request.PromptCacheKey)
			if err != nil {
				return nil, err
			}
			body["prompt_cache_key"] = encoded
		}
	}
	// The metadata is taken over rather than forwarded: Mistral answers 422 to
	// the whole request as soon as one metadata value is not a non-empty string,
	// and the allowance tag is read from the same member. The body may carry the
	// client's metadata, a stale copy, or none at all, so it is parsed and
	// rewritten here whatever shape it has. The caller cleans request.Metadata
	// and adds the tag before the conversion; both are re-derived from the two
	// inputs below, so a body read without them still reaches the upstream in the
	// form Mistral accepts.
	metadata, err := mistralBodyMetadata(body["metadata"], request, ledger)
	if err != nil {
		return nil, err
	}
	if metadata == nil {
		delete(body, "metadata")
	} else {
		encoded, err := common.Marshal(metadata)
		if err != nil {
			return nil, err
		}
		body["metadata"] = encoded
	}
	return common.Marshal(body)
}

// openAIMembersMistralDoesNotDeclare are the top-level Chat members Mistral
// answers with 422 "Extra inputs are not permitted". The two that have a
// Mistral spelling are renamed by rewriteOpenAIMembersMistralDoesNotDeclare;
// the rest carry no meaning the upstream can read and are dropped.
var openAIMembersMistralDoesNotDeclare = []string{
	"stream_options", "reasoning", "reasoning_effort", "verbosity", "logit_bias",
	"modalities", "audio", "web_search_options", "functions", "function_call",
}

// rewriteOpenAIMembersMistralDoesNotDeclare keeps an OpenAI Chat body inside the
// members Mistral declares (mistralai/client-python ChatCompletionRequest):
// max_completion_tokens becomes max_tokens and seed becomes random_seed when the
// Mistral spelling is absent, and the members without one are dropped. Dropping
// them is what keeps a client that always sends stream_options from failing the
// whole request.
func rewriteOpenAIMembersMistralDoesNotDeclare(body map[string]json.RawMessage) {
	if value, ok := body["max_completion_tokens"]; ok {
		delete(body, "max_completion_tokens")
		if _, exists := body["max_tokens"]; !exists {
			body["max_tokens"] = value
		}
	}
	if value, ok := body["seed"]; ok {
		delete(body, "seed")
		if _, exists := body["random_seed"]; !exists {
			body["random_seed"] = value
		}
	}
	for _, member := range openAIMembersMistralDoesNotDeclare {
		delete(body, member)
	}
}

// mistralBodyMetadata is the metadata the forwarded body carries: the client's
// own member cleaned of every value Mistral rejects, plus the members the
// conversion was handed on the parsed request. Mistral reads the allowance tag
// from the presence of a key rather than from its value, so a member the
// conversion added is written over the body's copy of it. The ledger then decides
// the two tag members for the whole table, so a body that carried the Vibe tags
// cannot keep a request on the API ledger from reaching it.
func mistralBodyMetadata(raw json.RawMessage, request *dto.GeneralOpenAIRequest, ledger bodyLedger) (map[string]string, error) {
	metadata, err := sanitizeMistralMetadata(raw)
	if err != nil {
		return nil, err
	}
	if request != nil {
		fromRequest, err := sanitizeMistralMetadata(request.Metadata)
		if err != nil {
			return nil, err
		}
		if len(fromRequest) > 0 {
			if metadata == nil {
				metadata = make(map[string]string, len(fromRequest))
			}
			for key, value := range fromRequest {
				metadata[key] = value
			}
		}
	}
	// The original Chat body can restore a value absent from the typed request.
	if ledger != bodyLedgerUnchanged && validEntrypoint(metadata["agent_entrypoint"]) == "" {
		delete(metadata, "agent_entrypoint")
	}
	switch ledger {
	case bodyLedgerVibe:
		return withVibeTags(metadata), nil
	case bodyLedgerAPI:
		return withoutVibeTags(metadata), nil
	default:
		return metadata, nil
	}
}

// rewriteMistralMessage rewrites one message member of the messages array and
// leaves the other members where they are.
func rewriteMistralMessage(message json.RawMessage) (json.RawMessage, error) {
	var members map[string]json.RawMessage
	if err := common.Unmarshal(message, &members); err != nil {
		return nil, err
	}
	role := jsonString(members["role"])
	// Mistral rejects every member of a message it does not declare, so the
	// reasoning text the client stores on an assistant turn is dropped here:
	// the earlier rebuild of the request happened to drop it too.
	delete(members, "reasoning_content")
	// The message-level "name" member is dropped for the same reason, and this
	// one is not optional: Mistral's documentation lists "name" on the system,
	// user and assistant messages, but its gateway validator does not declare
	// it, so a request carrying it is answered with 422 "Extra inputs are not
	// permitted" at messages.N.name and the whole call fails. The member is the
	// client's own — nothing in this repository sets it. The tool_calls[].name
	// and tools[].name members are different members and keep their value.
	delete(members, "name")
	if role == "developer" {
		members["role"] = json.RawMessage(`"system"`)
		role = "system"
	}
	switch role {
	case "tool":
		content, err := toolResultText(members["content"])
		if err != nil {
			return nil, err
		}
		members["content"] = content
	case "assistant":
		if hasToolCalls(members["tool_calls"]) && strings.TrimSpace(jsonString(members["content"])) == "" {
			members["content"] = json.RawMessage(`null`)
		}
	}
	if toolCallId, ok := members["tool_call_id"]; ok {
		newId, err := mistralToolCallId(jsonString(toolCallId))
		if err != nil {
			return nil, err
		}
		members["tool_call_id"] = jsonStringValue(newId)
	}
	if toolCalls, ok := members["tool_calls"]; ok {
		rewritten, err := rewriteToolCallIds(toolCalls)
		if err != nil {
			return nil, err
		}
		members["tool_calls"] = rewritten
	}
	return common.Marshal(members)
}

// rewriteToolCallIds rewrites the id of every tool call in place.
func rewriteToolCallIds(toolCalls json.RawMessage) (json.RawMessage, error) {
	var calls []json.RawMessage
	if err := common.Unmarshal(toolCalls, &calls); err != nil {
		return nil, err
	}
	for i := range calls {
		var call map[string]json.RawMessage
		if err := common.Unmarshal(calls[i], &call); err != nil {
			return nil, err
		}
		id, ok := call["id"]
		if !ok {
			continue
		}
		newId, err := mistralToolCallId(jsonString(id))
		if err != nil {
			return nil, err
		}
		call["id"] = jsonStringValue(newId)
		rewritten, err := common.Marshal(call)
		if err != nil {
			return nil, err
		}
		calls[i] = rewritten
	}
	return common.Marshal(calls)
}

// toolResultText is a tool message content Mistral accepts: a string. Mistral
// rejects anything else with 422 "Input should be a valid string", and the empty
// result of a tool call arrives as an empty array or as content parts.
func toolResultText(content json.RawMessage) (json.RawMessage, error) {
	var text string
	if err := common.Unmarshal(content, &text); err == nil {
		return content, nil
	}
	var parts []json.RawMessage
	if err := common.Unmarshal(content, &parts); err != nil {
		return nil, err
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		var member map[string]json.RawMessage
		if err := common.Unmarshal(part, &member); err != nil {
			continue
		}
		if jsonString(member["type"]) == "text" {
			texts = append(texts, jsonString(member["text"]))
		}
	}
	return jsonStringValue(strings.Join(texts, "")), nil
}

func hasToolCalls(toolCalls json.RawMessage) bool {
	var calls []json.RawMessage
	return common.Unmarshal(toolCalls, &calls) == nil && len(calls) > 0
}

// mistralToolCallId is the tool call id Mistral accepts: an id that is already
// nine alphanumerics is kept, and any other id is replaced by nine characters
// derived from it. Deriving the replacement keeps the request body identical
// across calls, so the upstream prompt cache still matches the conversation.
func mistralToolCallId(id string) (string, error) {
	if mistralToolCallIdRegexp.MatchString(id) {
		return id, nil
	}
	digest := sha256.Sum256([]byte(id))
	return hex.EncodeToString(digest[:])[:9], nil
}

func jsonStringValue(value string) json.RawMessage {
	encoded, err := common.Marshal(value)
	if err != nil {
		return json.RawMessage(`""`)
	}
	return encoded
}

// jsonString reads a JSON member as the text it holds. A member of another type
// reads as the empty string.
func jsonString(member json.RawMessage) string {
	var text string
	if err := common.Unmarshal(member, &text); err != nil {
		return ""
	}
	return text
}

// jsonUint reads a JSON member as a non-negative integer. A member of another
// type, a fractional number and a negative value read as zero.
func jsonUint(member json.RawMessage) uint {
	var value uint
	if err := common.Unmarshal(member, &value); err != nil {
		return 0
	}
	return value
}
