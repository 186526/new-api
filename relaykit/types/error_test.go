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

// TestClaudeErrorTypeOfClassifiesEachFailure covers the five types Anthropic
// defines and the two signals that pick between them. A Messages client reads
// error.type to decide whether to retry, so every failure new-api raises itself
// has to land on one of the five.
func TestClaudeErrorTypeOfClassifiesEachFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusCode int
		code       ErrorCode
		want       string
	}{
		{name: "a rejected request", statusCode: http.StatusBadRequest, want: ClaudeErrorTypeInvalidRequest},
		{name: "an unauthenticated caller", statusCode: http.StatusUnauthorized, want: ClaudeErrorTypeInvalidRequest},
		{name: "a request the gateway refuses", statusCode: http.StatusForbidden, want: ClaudeErrorTypeInvalidRequest},
		{name: "a payload over the body limit", statusCode: http.StatusRequestEntityTooLarge, want: ClaudeErrorTypeInvalidRequest},
		{name: "an unknown model", statusCode: http.StatusNotFound, want: ClaudeErrorTypeNotFound},
		{name: "an unknown model answered with another status", statusCode: http.StatusServiceUnavailable, code: ErrorCodeModelNotFound, want: ClaudeErrorTypeNotFound},
		{name: "a rate limit", statusCode: http.StatusTooManyRequests, want: ClaudeErrorTypeRateLimit},
		{name: "an exhausted balance", statusCode: http.StatusForbidden, code: ErrorCodeInsufficientUserQuota, want: ClaudeErrorTypeRateLimit},
		{name: "a token that cannot cover the charge", statusCode: http.StatusForbidden, code: ErrorCodePreConsumeTokenQuotaFailed, want: ClaudeErrorTypeRateLimit},
		{name: "an overloaded upstream", statusCode: 529, want: ClaudeErrorTypeOverloaded},
		{name: "a local overload by code", statusCode: http.StatusServiceUnavailable, code: "system_cpu_overloaded", want: ClaudeErrorTypeOverloaded},
		{name: "a gateway failure", statusCode: http.StatusInternalServerError, want: ClaudeErrorTypeAPI},
		{name: "a failed upstream", statusCode: http.StatusBadGateway, want: ClaudeErrorTypeAPI},
		{name: "an unset status", statusCode: 0, want: ClaudeErrorTypeAPI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ClaudeErrorTypeOf(tc.statusCode, tc.code))
		})
	}
}

// TestToClaudeErrorNeverWritesANewAPIErrorType pins the failure this mission
// fixes: an error new-api raises itself used to be published as the type
// new_api_error, which no Messages client reads.
func TestToClaudeErrorNeverWritesANewAPIErrorType(t *testing.T) {
	for _, apiErr := range []*NewAPIError{
		NewError(errors.New("something failed"), ErrorCodeBadResponse),
		NewErrorWithStatusCode(errors.New("no price"), ErrorCodeModelPriceError, http.StatusBadRequest),
		NewOpenAIError(errors.New("bad response status code 400"), ErrorCodeBadResponseStatusCode, http.StatusBadRequest),
		&NewAPIError{Err: errors.New("built by hand"), StatusCode: http.StatusInternalServerError},
	} {
		claudeError := apiErr.ToClaudeError()
		assert.NotEqual(t, string(ErrorTypeNewAPIError), claudeError.Type)
		assert.Contains(t, []string{
			ClaudeErrorTypeInvalidRequest, ClaudeErrorTypeNotFound, ClaudeErrorTypeRateLimit,
			ClaudeErrorTypeOverloaded, ClaudeErrorTypeAPI,
		}, claudeError.Type, "the type is one Anthropic defines")
	}
}

// TestToOpenAIErrorStillWritesTheNewAPIErrorType keeps the OpenAI envelope as
// it was: this mission changes the Claude envelope only, and a client of the
// OpenAI format reads the internal type it always read.
func TestToOpenAIErrorStillWritesTheNewAPIErrorType(t *testing.T) {
	apiErr := NewErrorWithStatusCode(errors.New("something failed"), ErrorCodeModelPriceError, http.StatusBadRequest)
	assert.Equal(t, string(ErrorTypeNewAPIError), apiErr.ToOpenAIError().Type)
	assert.Equal(t, ErrorCode("model_price_error"), apiErr.ToOpenAIError().Code)
}

// TestToClaudeErrorClassifiesAnUpstreamRefusalFromItsStatus covers the failure
// this relay writes itself when an upstream refuses a request without naming a
// code: bad_response_status_code names nothing a client can act on, so the
// status decides. A refused image URL is such a refusal.
func TestToClaudeErrorClassifiesAnUpstreamRefusalFromItsStatus(t *testing.T) {
	refused := WithOpenAIError(OpenAIError{
		Message: "failed to download file from https://example.com/a.png",
		Type:    string(ErrorCodeBadResponseStatusCode),
		Code:    string(ErrorCodeBadResponseStatusCode),
	}, http.StatusBadRequest)
	assert.Equal(t, ClaudeErrorTypeInvalidRequest, refused.ToClaudeError().Type)

	upstream := WithOpenAIError(OpenAIError{
		Message: "the upstream is unreachable",
		Type:    string(ErrorCodeBadResponseStatusCode),
		Code:    string(ErrorCodeBadResponseStatusCode),
	}, http.StatusBadGateway)
	assert.Equal(t, ClaudeErrorTypeAPI, upstream.ToClaudeError().Type)
}

// TestToClaudeErrorKeepsTheTypeAnUpstreamClaudeErrorCarries keeps the envelope
// an Anthropic upstream wrote as it was written: the type is the upstream's
// answer, and rewriting it would hide the refusal the client has to read.
func TestToClaudeErrorKeepsTheTypeAnUpstreamClaudeErrorCarries(t *testing.T) {
	apiErr := WithClaudeError(ClaudeError{Type: "image_count_exceeded", Message: "too many images"}, http.StatusBadRequest)
	assert.Equal(t, "image_count_exceeded", apiErr.ToClaudeError().Type)
}
