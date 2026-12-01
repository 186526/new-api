package types

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clientErrorDocument is the body a client reads for a relay failure.
type clientErrorDocument struct {
	Error OpenAIError `json:"error"`
}

// encodeClientError serializes a relay failure the way the relay writes it.
func encodeClientError(t *testing.T, apiErr *NewAPIError) (clientErrorDocument, string) {
	t.Helper()
	encoded, err := json.Marshal(clientErrorDocument{Error: apiErr.ToOpenAIError()})
	require.NoError(t, err)
	var document clientErrorDocument
	require.NoError(t, json.Unmarshal(encoded, &document))
	return document, string(encoded)
}

// internalErrorTypeNames lists the ErrorType values; they label an error inside
// new-api and are not copy for a client.
var internalErrorTypeNames = []ErrorType{
	ErrorTypeNewAPIError,
	ErrorTypeOpenAIError,
	ErrorTypeClaudeError,
	ErrorTypeMidjourneyError,
	ErrorTypeGeminiError,
	ErrorTypeRerankError,
	ErrorTypeUpstreamError,
}

func TestEmptyUpstreamErrorIsNotWrittenAsTheClientMessage(t *testing.T) {
	// The upstream answered with an error object whose fields matched nothing,
	// so the relay held no description of the failure at all.
	apiErr := WithOpenAIError(OpenAIError{}, http.StatusBadGateway)

	openAIError := apiErr.ToOpenAIError()
	assert.NotEqual(t, string(ErrorTypeOpenAIError), openAIError.Message, "the message is not the internal error type")
	assert.NotEmpty(t, openAIError.Message, "the client reads a message")
	assert.NotEqual(t, string(ErrorTypeUpstreamError), openAIError.Type, "the empty type is not replaced with a made-up upstream type")
	assert.Equal(t, ErrorCodeBadResponseStatusCode, openAIError.Code, "the frame names the failure instead of reading code null")
}

func TestEmptyUpstreamErrorSerializesToAReadableBody(t *testing.T) {
	apiErr := WithOpenAIError(OpenAIError{}, http.StatusBadGateway)

	document, body := encodeClientError(t, apiErr)
	t.Logf("client body: %s", body)

	assert.Contains(t, document.Error.Message, "502", "the message names the status the upstream answered with")
	for _, name := range internalErrorTypeNames {
		assert.NotContains(t, body, string(name), "the client body never carries the internal type %q", name)
	}
	assert.NotContains(t, body, "unknown_error", "the client body never carries the made-up code")
}

// TestUpstreamErrorReachesTheClientReadably covers the three shapes an error
// object is reduced to when its field names do not all match OpenAI's: nothing,
// a bare code, and a bare message.
func TestUpstreamErrorReachesTheClientReadably(t *testing.T) {
	for _, tc := range []struct {
		name     string
		upstream OpenAIError
	}{
		{name: "no fields at all", upstream: OpenAIError{}},
		{name: "only a code", upstream: OpenAIError{Code: "upstream_code_1"}},
		{name: "only a message", upstream: OpenAIError{Message: "the model refused the request"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := WithOpenAIError(tc.upstream, http.StatusBadGateway)

			document, body := encodeClientError(t, apiErr)
			t.Logf("client body: %s", body)

			assert.NotEmpty(t, document.Error.Message, "the client reads a message")
			for _, name := range internalErrorTypeNames {
				assert.NotEqual(t, string(name), document.Error.Message, "the message is not the internal type %q", name)
			}
			assert.NotContains(t, document.Error.Message, "unknown_error")
		})
	}
}

// TestToOpenAIErrorNeverWritesAnErrorTypeNameAsTheMessage covers the fallback
// itself: whatever type the error was built as, an error without a message is
// described by its status and code rather than by its internal type.
func TestToOpenAIErrorNeverWritesAnErrorTypeNameAsTheMessage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		apiErr *NewAPIError
	}{
		{name: "an openai error with no fields", apiErr: &NewAPIError{RelayError: OpenAIError{}, errorType: ErrorTypeOpenAIError, StatusCode: http.StatusBadGateway}},
		{name: "a new api error with no message", apiErr: NewError(errors.New(""), ErrorCodeBadResponseStatusCode)},
		{name: "a claude error with no fields", apiErr: &NewAPIError{RelayError: ClaudeError{}, errorType: ErrorTypeClaudeError, StatusCode: http.StatusBadGateway}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			document, body := encodeClientError(t, tc.apiErr)
			t.Logf("client body: %s", body)

			assert.NotEmpty(t, document.Error.Message)
			for _, name := range internalErrorTypeNames {
				assert.NotEqual(t, string(name), document.Error.Message, "the message is not the internal type %q", name)
			}
		})
	}
}

// TestToClaudeErrorNeverWritesAnErrorTypeNameAsTheMessage keeps the same
// guarantee for a client that reads the Messages API.
func TestToClaudeErrorNeverWritesAnErrorTypeNameAsTheMessage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		apiErr *NewAPIError
	}{
		{name: "an openai error with no fields", apiErr: &NewAPIError{RelayError: OpenAIError{}, errorType: ErrorTypeOpenAIError, StatusCode: http.StatusBadGateway}},
		{name: "a new api error with no message", apiErr: NewError(errors.New(""), ErrorCodeBadResponseStatusCode)},
		{name: "a claude error with no fields", apiErr: &NewAPIError{RelayError: ClaudeError{}, errorType: ErrorTypeClaudeError, StatusCode: http.StatusBadGateway}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claudeError := tc.apiErr.ToClaudeError()
			t.Logf("client error: %+v", claudeError)

			assert.NotEmpty(t, claudeError.Message)
			for _, name := range internalErrorTypeNames {
				assert.NotEqual(t, string(name), claudeError.Message, "the message is not the internal type %q", name)
			}
		})
	}
}

// TestWithOpenAIErrorKeepsARealUpstreamDescription guards the fallback from
// hiding the description the upstream did send.
func TestWithOpenAIErrorKeepsARealUpstreamDescription(t *testing.T) {
	apiErr := WithOpenAIError(OpenAIError{
		Message: "Incorrect API key provided",
		Type:    "invalid_request_error",
		Code:    "invalid_api_key",
	}, http.StatusUnauthorized)

	openAIError := apiErr.ToOpenAIError()
	assert.Equal(t, "Incorrect API key provided", openAIError.Message)
	assert.Equal(t, "invalid_request_error", openAIError.Type)
	assert.Equal(t, "invalid_api_key", openAIError.Code)
}

// TestWithOpenAIErrorKeepsTheCodeOfAnObjectWithoutAMessage covers the case where
// the only field missing is the message: the upstream named a code, so the
// description of the status code becomes the message and the code the upstream
// wrote stays, named in that description. Only an object that named no code
// carries the local one, which the empty object above covers.
func TestWithOpenAIErrorKeepsTheCodeOfAnObjectWithoutAMessage(t *testing.T) {
	apiErr := WithOpenAIError(OpenAIError{
		Type: "invalid_request_error",
		Code: "context_length_exceeded",
	}, http.StatusBadRequest)

	openAIError := apiErr.ToOpenAIError()
	assert.Equal(t, "the request failed with status 400 (Bad Request): context_length_exceeded", openAIError.Message)
	assert.Equal(t, "context_length_exceeded", openAIError.Code, "the code the upstream wrote is not replaced")
	assert.Equal(t, "invalid_request_error", openAIError.Type)
	assert.Equal(t, ErrorCode("context_length_exceeded"), apiErr.GetErrorCode(), "the bookkeeping code is the upstream one")
	assert.Equal(t, "context_length_exceeded", apiErr.ToClaudeError().Type, "the Claude envelope reads the same code as its type")
}

// TestWithOpenAIErrorKeepsAnEmptyObjectDescribable covers the OpenRouter
// metadata an upstream sends beside an error object with no message: the
// metadata is kept where the relay logs it and is not glued onto the sentence a
// client reads, and the object itself carries the description of the status.
func TestWithOpenAIErrorKeepsAnEmptyObjectDescribable(t *testing.T) {
	apiErr := WithOpenAIError(OpenAIError{Metadata: json.RawMessage(`{"provider_name":"openrouter"}`)}, http.StatusBadGateway)

	openAIError := apiErr.ToOpenAIError()
	assert.Equal(t, "the request failed with status 502 (Bad Gateway)", openAIError.Message)
	assert.Equal(t, ErrorCode("bad_response_status_code"), openAIError.Code, "the client reads the local code of the description")
	assert.Equal(t, json.RawMessage(`{"provider_name":"openrouter"}`), apiErr.Metadata)
	assert.Equal(t, "the request failed with status 502 (Bad Gateway)", apiErr.Error(), "the log text is the same description")
	assert.Equal(t, ErrorCode("bad_response_status_code"), apiErr.GetErrorCode(), "the code beside the description is the local one")
}

// TestWithOpenAIErrorKeepsMetadataOutOfTheClientSentence covers an OpenRouter
// reply that sends metadata beside an error object whose message is only the
// name of an internal error type. The metadata is kept for the caller and the
// log, and the sentence a client reads is settled before it is read: gluing the
// metadata onto the name would hide it from the check and publish it anyway.
func TestWithOpenAIErrorKeepsMetadataOutOfTheClientSentence(t *testing.T) {
	metadata := json.RawMessage(`{"provider_name":"openrouter"}`)
	apiErr := WithOpenAIError(OpenAIError{
		Message:  string(ErrorTypeOpenAIError),
		Type:     string(ErrorTypeUpstreamError),
		Metadata: metadata,
	}, http.StatusBadGateway)

	openAIError := apiErr.ToOpenAIError()
	assert.Equal(t, "the request failed with status 502 (Bad Gateway)", openAIError.Message, "the internal name is not the client sentence")
	assert.Equal(t, ErrorCode("bad_response_status_code"), openAIError.Code)
	assert.Equal(t, metadata, apiErr.Metadata, "the metadata is kept for the caller")
	assert.NotContains(t, openAIError.Message, "provider_name", "the metadata is not glued onto the client sentence")
	assert.Equal(t, "the request failed with status 502 (Bad Gateway)", apiErr.Error())
	assert.Equal(t, "the request failed with status 502 (Bad Gateway)", apiErr.ToClaudeError().Message, "the Claude envelope reads the same sentence, not the metadata")
}
