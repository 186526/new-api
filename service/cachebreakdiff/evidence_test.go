package cachebreakdiff

import (
	"github.com/stretchr/testify/require"
	"io"
	"strings"
	"testing"
)

func TestPassThroughUsagePresence(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		stream   bool
		expected int
	}{
		{`{"usage":{"prompt_tokens":12}}`, false, -1},
		{`{"usage":{"prompt_tokens_details":{"cached_tokens":0}}}`, false, 0},
		{"data: {\"message\":{\"usage\":{\"cache_read_input_tokens\":23}}}\r\n\ndata: [DONE]\n", true, 23},
	} {
		observer := new(Evidence)
		reader := observer.ObserveBody(io.NopCloser(strings.NewReader(tc.raw)), tc.stream)
		result, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.Equal(t, tc.raw, string(result))
		if tc.expected < 0 {
			require.Nil(t, observer.Tokens())
			continue
		}
		require.Equal(t, tc.expected, *observer.Tokens())
	}
}
