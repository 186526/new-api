package dto

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// decodeErrorField reads an upstream error object the way the relay reads one:
// through encoding/json into the any field of a response.
func decodeErrorField(t *testing.T, body string) any {
	t.Helper()
	var response struct {
		Error any `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &response))
	return response.Error
}

// TestGetOpenAIErrorIgnoresAnObjectItCannotRead covers an error object whose
// field names are none of the four GetOpenAIError reads. The object describes
// nothing, so the call reports no error rather than a zero value, and the
// `oaiError != nil && oaiError.Type != ""` guard of every caller holds.
func TestGetOpenAIErrorIgnoresAnObjectItCannotRead(t *testing.T) {
	for _, body := range []string{
		`{"error":{}}`,
		`{"error":{"detail":"the model is unavailable","status":"failed"}}`,
		`{"error":{"code":500}}`,
	} {
		t.Run(body, func(t *testing.T) {
			assert.Nil(t, GetOpenAIError(decodeErrorField(t, body)))
		})
	}
}

// TestGetOpenAIErrorKeepsAReadableObject covers the objects the relay must
// report: one with both fields, one with only a message, and one with only a
// type.
func TestGetOpenAIErrorKeepsAReadableObject(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want types.OpenAIError
	}{
		{
			name: "message and type",
			body: `{"error":{"message":"the model refused the request","type":"invalid_request_error","code":"bad_request"}}`,
			want: types.OpenAIError{Message: "the model refused the request", Type: "invalid_request_error", Code: "bad_request"},
		},
		{
			name: "only a message",
			body: `{"error":{"message":"the model refused the request"}}`,
			want: types.OpenAIError{Message: "the model refused the request"},
		},
		{
			name: "only a type",
			body: `{"error":{"type":"server_error"}}`,
			want: types.OpenAIError{Type: "server_error"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := GetOpenAIError(decodeErrorField(t, tc.body))
			require.NotNil(t, got)
			assert.Equal(t, tc.want.Message, got.Message)
			assert.Equal(t, tc.want.Type, got.Type)
			assert.Equal(t, tc.want.Code, got.Code)
		})
	}
}

// TestGetOpenAIErrorKeepsTheStructAndStringBranches pins the two branches the
// map guard does not touch.
func TestGetOpenAIErrorKeepsTheStructAndStringBranches(t *testing.T) {
	hold := types.OpenAIError{Message: "held", Type: "invalid_request_error"}
	got := GetOpenAIError(hold)
	require.NotNil(t, got)
	assert.Equal(t, hold, *got)

	got = GetOpenAIError("upstream body was not JSON")
	require.NotNil(t, got)
	assert.Equal(t, "error", got.Type)
	assert.Equal(t, "upstream body was not JSON", got.Message)
}

// TestAnUnreadableErrorObjectStillReachesTheClientReadably covers the pair the
// relay reads: the object a stream event carries and the error written for the
// client. The object names no field the relay reads, so the stream reports no
// upstream error and raises one of its own; that error describes the failure on
// the client body without the internal type names.
func TestAnUnreadableErrorObjectStillReachesTheClientReadably(t *testing.T) {
	errorField := decodeErrorField(t, `{"error":{"detail":"the model is unavailable"}}`)
	assert.Nil(t, GetOpenAIError(errorField), "the stream reports no upstream error it cannot read")

	apiErr := types.NewOpenAIError(errors.New(""), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	encoded, err := json.Marshal(struct {
		Error types.OpenAIError `json:"error"`
	}{Error: apiErr.ToOpenAIError()})
	require.NoError(t, err)
	assert.Contains(t, string(encoded), "502")
	assert.NotContains(t, string(encoded), string(types.ErrorTypeOpenAIError))
}

// TestStreamErrorFrameShapesReachTheClientReadably covers the four error
// objects a stream frame carries, each handed to the client through the pair
// the relay uses for an error frame: the object GetOpenAIError reads and the
// error WithOpenAIError builds from it when the object names nothing.
func TestStreamErrorFrameShapesReachTheClientReadably(t *testing.T) {
	internalTypes := []string{
		string(types.ErrorTypeNewAPIError),
		string(types.ErrorTypeOpenAIError),
		string(types.ErrorTypeClaudeError),
		string(types.ErrorTypeMidjourneyError),
		string(types.ErrorTypeGeminiError),
		string(types.ErrorTypeRerankError),
		string(types.ErrorTypeUpstreamError),
	}
	for _, tc := range []struct {
		name  string
		frame string
	}{
		{name: "empty object", frame: `{"error":{}}`},
		{name: "only unknown fields", frame: `{"error":{"detail":"the model is unavailable"}}`},
		{name: "only a message", frame: `{"error":{"message":"the model refused the request"}}`},
		{name: "only a code", frame: `{"error":{"code":"1002"}}`},
		// The frame a calling proxy reported as its bare error name: the object
		// it sent carried that name as both its message and its type.
		{name: "the internal name as the message", frame: `{"error":{"message":"openai_error","type":"upstream_error"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			openAIError := GetOpenAIError(decodeErrorField(t, tc.frame))
			// The object names nothing the relay reads, so it is answered by the
			// status the answer carried, the way the chat handler answers it.
			if !NamesAnUpstreamError(openAIError) {
				openAIError = nil
			}
			apiErr := types.NewOpenAIError(errors.New("the upstream refused the stream with an error object that names no message"),
				types.ErrorCodeBadResponseBody, http.StatusBadGateway)
			if openAIError != nil {
				apiErr = types.WithOpenAIError(*openAIError, http.StatusOK)
			}

			encoded, err := json.Marshal(struct {
				Error types.OpenAIError `json:"error"`
			}{Error: apiErr.ToOpenAIError()})
			require.NoError(t, err)
			var document struct {
				Error types.OpenAIError `json:"error"`
			}
			require.NoError(t, json.Unmarshal(encoded, &document))

			assert.NotEmpty(t, document.Error.Message, "the client reads a message")
			assert.NotNil(t, document.Error.Code, "the client reads a code instead of null")
			for _, name := range internalTypes {
				assert.NotContains(t, document.Error.Message, name, "the message is not the internal type %q", name)
			}
		})
	}
}

// ResponsesOutput is one struct for every item type, so the members a type does
// not have must not reach the wire. Encoding the struct directly leaked role,
// content, quality and size into a reasoning item and role, content, quality and
// size into a function_call item; each case below names the exact key set OpenAI
// defines, so any extra member fails the case.
func TestResponsesOutputCarriesOnlyItsOwnItemMembers(t *testing.T) {
	for _, tc := range []struct {
		name string
		item ResponsesOutput
		want []string
	}{
		{
			name: "reasoning omits role content quality and size",
			item: ResponsesOutput{
				Type:    "reasoning",
				ID:      "rs_1",
				Status:  "completed",
				Summary: []ResponsesReasoningSummaryPart{{Type: "summary_text", Text: "thought"}},
			},
			want: []string{"type", "id", "status", "summary"},
		},
		{
			name: "function_call omits role content quality and size",
			item: ResponsesOutput{
				Type:      "function_call",
				ID:        "fc_1",
				Status:    "completed",
				CallId:    "call_1",
				Name:      "lookup",
				Arguments: json.RawMessage(`"{\"q\":\"x\"}"`),
			},
			want: []string{"type", "id", "status", "call_id", "name", "arguments"},
		},
		{
			name: "message omits quality and size",
			item: ResponsesOutput{
				Type:    "message",
				ID:      "msg_1",
				Status:  "completed",
				Role:    "assistant",
				Content: []ResponsesOutputContent{{Type: "output_text", Text: "hi", Annotations: []any{}}},
			},
			want: []string{"type", "id", "status", "role", "content"},
		},
		{
			name: "reasoning still carries summary before any text exists",
			item: ResponsesOutput{Type: "reasoning", ID: "rs_1", Status: "in_progress"},
			want: []string{"type", "id", "status", "summary"},
		},
		{
			name: "image_generation_call has no case of its own and still carries no leaked members",
			item: ResponsesOutput{
				Type:   "image_generation_call",
				ID:     "ig_1",
				Status: "completed",
				Result: "aGVsbG8=",
			},
			want: []string{"type", "id", "status", "result"},
		},
		{
			name: "message still carries content before any text exists",
			item: ResponsesOutput{Type: "message", ID: "msg_1", Status: "in_progress", Role: "assistant"},
			want: []string{"type", "id", "status", "role", "content"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := json.Marshal(tc.item)
			require.NoError(t, err)

			var members map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(encoded, &members))

			got := make([]string, 0, len(members))
			for member := range members {
				got = append(got, member)
			}
			assert.ElementsMatch(t, tc.want, got)
		})
	}
}

// An in-progress message item is announced before its first delta, and a client
// that reads `content` would break on a missing member. The reasoning item has
// the same requirement on summary.
func TestResponsesOutputKeepsRequiredEmptyMembers(t *testing.T) {
	message, err := json.Marshal(ResponsesOutput{Type: "message", ID: "msg_1", Status: "in_progress", Role: "assistant"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"message","id":"msg_1","status":"in_progress","role":"assistant","content":[]}`, string(message))

	reasoning, err := json.Marshal(ResponsesOutput{Type: "reasoning", ID: "rs_1", Status: "in_progress"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"reasoning","id":"rs_1","status":"in_progress","summary":[]}`, string(reasoning))
}

// A Chat-to-Responses conversion has no access to the original request, so it
// cannot echo max_output_tokens, temperature, top_p, parallel_tool_calls or
// store. Emitting the zero value would claim `max_output_tokens: 0` and
// `top_p: 0`, which mean something other than "not specified"; the fields are
// omitted instead.
func TestResponsesShellOmitsRequestFieldsItCannotEcho(t *testing.T) {
	encoded, err := json.Marshal(OpenAIResponsesResponse{ID: "resp_1", Object: "response", Model: "gpt-test"})
	require.NoError(t, err)

	for _, member := range []string{"max_output_tokens", "temperature", "top_p", "parallel_tool_calls", "store"} {
		assert.NotContains(t, string(encoded), `"`+member+`"`, "%s must not be invented by the conversion", member)
	}
}

// The same shell must round-trip the fields when an upstream really does report
// them, including a reported zero that differs from "not specified".
func TestResponsesShellKeepsRequestFieldsAnUpstreamReports(t *testing.T) {
	maxOutputTokens := 1024
	temperature := 0.0
	topP := 0.5
	parallelToolCalls := false
	store := true

	encoded, err := json.Marshal(OpenAIResponsesResponse{
		ID:                "resp_1",
		MaxOutputTokens:   &maxOutputTokens,
		Temperature:       &temperature,
		TopP:              &topP,
		ParallelToolCalls: &parallelToolCalls,
		Store:             &store,
	})
	require.NoError(t, err)

	var decoded map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.JSONEq(t, `1024`, string(decoded["max_output_tokens"]))
	assert.JSONEq(t, `0`, string(decoded["temperature"]), "a reported zero is a value, not an absent field")
	assert.JSONEq(t, `0.5`, string(decoded["top_p"]))
	assert.JSONEq(t, `false`, string(decoded["parallel_tool_calls"]))
	assert.JSONEq(t, `true`, string(decoded["store"]))
}

// Claude's cache-creation split is internal to the Claude path. An OpenAI-shaped
// usage leaves both at zero, and emitting them there put two keys the protocol
// does not define on every Responses and Chat answer.
func TestUsageOmitsClaudeCacheCreationWhenZero(t *testing.T) {
	encoded, err := json.Marshal(Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15})
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "claude_cache_creation_5_m_tokens")
	assert.NotContains(t, string(encoded), "claude_cache_creation_1_h_tokens")
}

// A Claude-derived usage reports a non-zero split, and the Claude path reads
// these keys, so the counts must still reach the client.
func TestUsageKeepsClaudeCacheCreationWhenReported(t *testing.T) {
	encoded, err := json.Marshal(Usage{ClaudeCacheCreation5mTokens: 2, ClaudeCacheCreation1hTokens: 3})
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"claude_cache_creation_5_m_tokens":2`)
	assert.Contains(t, string(encoded), `"claude_cache_creation_1_h_tokens":3`)
}
