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
