package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResetStatusCode(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		statusCode       int
		statusCodeConfig string
		expectedCode     int
	}{
		{
			name:             "map string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"503"}`,
			expectedCode:     503,
		},
		{
			name:             "map int value",
			statusCode:       429,
			statusCodeConfig: `{"429":503}`,
			expectedCode:     503,
		},
		{
			name:             "skip invalid string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"bad-code"}`,
			expectedCode:     429,
		},
		{
			name:             "skip status code 200",
			statusCode:       200,
			statusCodeConfig: `{"200":503}`,
			expectedCode:     200,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			newAPIError := &types.NewAPIError{
				StatusCode: tc.statusCode,
			}
			ResetStatusCode(newAPIError, tc.statusCodeConfig)
			require.Equal(t, tc.expectedCode, newAPIError.StatusCode)
		})
	}
}

func TestRelayErrorHandlerTruncatesInvalidJSONBodyInLog(t *testing.T) {
	withDebugEnabled(t, false)

	body := strings.Repeat("b", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, "bad response status code 500", newAPIError.Error())
	require.Contains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), fmt.Sprintf("original_length=%d", len(body)))
	require.NotContains(t, logBuffer.String(), strings.Repeat("b", common.LocalLogContentLimit+1))
}

func TestRelayErrorHandlerKeepsStructuredErrorMessage(t *testing.T) {
	message := strings.Repeat("c", common.LocalLogContentLimit+256)
	body := `{"message":"` + message + `"}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestRelayErrorHandlerKeepsOpenAIErrorMessage(t *testing.T) {
	message := strings.Repeat("d", common.LocalLogContentLimit+256)
	body := `{"error":{"message":"` + message + `","type":"server_error","code":"server_error"}}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestRelayErrorHandlerKeepsInvalidJSONBodyInDebugLog(t *testing.T) {
	withDebugEnabled(t, true)

	body := strings.Repeat("e", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.NotContains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), body)
}

func withDebugEnabled(t *testing.T, enabled bool) {
	t.Helper()

	oldDebug := common.DebugEnabled
	common.DebugEnabled = enabled
	t.Cleanup(func() {
		common.DebugEnabled = oldDebug
	})
}

// TestClaudeErrorWrapperClassifiesItsType covers the wrapper the relay builds a
// Claude refusal with: the type is one of the five Anthropic defines, decided by
// the status and code it is given, and the message-rewriting guard for a failed
// image download is untouched.
func TestClaudeErrorWrapperClassifiesItsType(t *testing.T) {
	for _, tc := range []struct {
		name       string
		message    string
		code       string
		statusCode int
		wantType   string
		wantText   string
	}{
		{
			name:       "an unknown model",
			message:    "model not found",
			code:       "model_not_found",
			statusCode: http.StatusNotFound,
			wantType:   types.ClaudeErrorTypeNotFound,
			wantText:   "model not found",
		},
		{
			name:       "a rejected request",
			message:    "the body could not be parsed",
			code:       "invalid_request",
			statusCode: http.StatusBadRequest,
			wantType:   types.ClaudeErrorTypeInvalidRequest,
			wantText:   "the body could not be parsed",
		},
		{
			name:       "a failed upstream",
			message:    "the upstream failed",
			code:       "bad_response",
			statusCode: http.StatusInternalServerError,
			wantType:   types.ClaudeErrorTypeAPI,
			wantText:   "the upstream failed",
		},
		{
			name:       "a failed image download keeps its address",
			message:    "get file base64 from url failed: dial tcp 10.0.0.1:443: connect: connection refused",
			code:       "count_token_failed",
			statusCode: http.StatusInternalServerError,
			wantType:   types.ClaudeErrorTypeAPI,
			wantText:   "get file base64 from url failed: dial tcp 10.0.0.1:443: connect: connection refused",
		},
		{
			name:       "another network failure hides the address",
			message:    "post https://example.com/v1: dial tcp 10.0.0.1:443: connect: connection refused",
			code:       "do_request_failed",
			statusCode: http.StatusBadGateway,
			wantType:   types.ClaudeErrorTypeAPI,
			wantText:   "request to the upstream address failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := ClaudeErrorWrapper(errors.New(tc.message), tc.code, tc.statusCode)
			require.NotNil(t, wrapped)
			assert.Equal(t, tc.statusCode, wrapped.StatusCode)
			assert.Equal(t, tc.wantType, wrapped.Error.Type)
			assert.Equal(t, tc.wantText, wrapped.Error.Message)
			assert.NotEqual(t, string(types.ErrorTypeNewAPIError), wrapped.Error.Type)
		})
	}
}

// TestClaudeErrorWrapperLocalKeepsTheClassifiedType covers the local variant,
// which shares the wrapper and only marks the error as raised here.
func TestClaudeErrorWrapperLocalKeepsTheClassifiedType(t *testing.T) {
	wrapped := ClaudeErrorWrapperLocal(errors.New("the model is not served"), "model_not_found", http.StatusNotFound)
	require.NotNil(t, wrapped)
	assert.True(t, wrapped.LocalError)
	assert.Equal(t, types.ClaudeErrorTypeNotFound, wrapped.Error.Type)
}
