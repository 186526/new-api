package oairesponses

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A body these helpers cannot decode is the client's own invalid request. The
// marker is what makes the host answer 400 instead of 500, so each rejection is
// checked for it together with the text the client reads.
func TestResponsesInputItemsMarksClientInputErrors(t *testing.T) {
	tests := []struct {
		name  string
		input json.RawMessage
		want  string
	}{
		{
			name:  "truncated input string",
			input: json.RawMessage(`"abc`),
			want:  "invalid input string",
		},
		{
			name:  "input array of scalars",
			input: json.RawMessage(`[1]`),
			want:  "invalid responses input array",
		},
		{
			name:  "unsupported input type",
			input: json.RawMessage(`123`),
			want:  `unsupported responses input type "number"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := responsesInputItems(tt.input)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.True(t, reasoning.IsClientError(err))
		})
	}
}

func TestResponsesRequestFunctionDeclarationsMarksClientInputErrors(t *testing.T) {
	tests := []struct {
		name  string
		tools json.RawMessage
	}{
		{
			name:  "tools is an object",
			tools: json.RawMessage(`{"a":1}`),
		},
		{
			name:  "tool entry is a scalar",
			tools: json.RawMessage(`[123]`),
		},
		{
			name:  "truncated tools array",
			tools: json.RawMessage(`[`),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := responsesRequestFunctionDeclarations(tt.tools)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid tools")
			assert.True(t, reasoning.IsClientError(err))
		})
	}
}

// A body the helpers can decode keeps its plain error type: the exported
// wrappers must not add the marker to a request that never failed.
func TestResponseHelpersLeaveReadableInputUnmarked(t *testing.T) {
	items, err := responsesInputItems(json.RawMessage(`[{"role":"user","content":"hi"}]`))
	require.NoError(t, err)
	require.Len(t, items, 1)

	functions, err := responsesRequestFunctionDeclarations(json.RawMessage(`[{"type":"function","name":"lookup"}]`))
	require.NoError(t, err)
	require.Len(t, functions, 1)
	assert.Equal(t, "lookup", functions[0].Name)

	// A tool entry the converter skips is not an error at all, so nothing is
	// marked for it.
	functions, err = responsesRequestFunctionDeclarations(json.RawMessage(`[{"type":"web_search"},{"type":"function","name":"lookup"}]`))
	require.NoError(t, err)
	require.Len(t, functions, 1)
}

// responsesMediaReadError decides by where the bytes came from, not only by the
// error type a resolver happens to return. An inline source is body bytes, so
// its read failure is the client's; a URL source is an outside resource whose
// fetch can recover on a later attempt. The base64 decode failure is checked as
// well, so a resolver that reports a malformed inline body under another error
// type is still classified by the inline rule.
func TestResponsesMediaReadErrorSplitsBySourceOrigin(t *testing.T) {
	fetchFailure := errors.New("dial tcp 10.0.0.1:443: connect: connection refused")
	inline := types.NewBase64FileSource("data:image/png;base64,!!!", "image/png")
	external := types.NewURLFileSource("https://example.com/a.png")

	t.Run("inline source with an unrelated error type is the client's", func(t *testing.T) {
		err := responsesMediaReadError(inline, fmt.Errorf("get file data failed: %w", fetchFailure))
		assert.True(t, reasoning.IsClientError(err), "an inline body cannot be fixed by retrying it")
		assert.Contains(t, err.Error(), "connection refused")
	})

	t.Run("url source with the same error stays retryable", func(t *testing.T) {
		err := responsesMediaReadError(external, fmt.Errorf("get file data failed: %w", fetchFailure))
		assert.False(t, reasoning.IsClientError(err), "a fetch failure may succeed on another attempt")
		assert.Contains(t, err.Error(), "connection refused")
	})

	t.Run("base64 decode failure marked even without a source", func(t *testing.T) {
		_, decodeErr := base64.StdEncoding.DecodeString("!!!")
		require.Error(t, decodeErr)
		err := responsesMediaReadError(nil, fmt.Errorf("failed to decode base64 data: %w", decodeErr))
		assert.True(t, reasoning.IsClientError(err), "an undecodable payload is never made readable by a retry")
	})
}
