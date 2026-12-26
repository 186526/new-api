package cachebreakdiff

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSessionHeaderPrecedence(t *testing.T) {
	headers := http.Header{}
	headers.Set("x-affinity", " root ")
	expected := Identity(headers, []byte(`{"metadata":{"session_id":"first"}}`))
	require.NotEmpty(t, expected)
	for _, name := range []string{"mcp-session-id", "x-session-id", "thread-id", "thread_id", "session-id", "session_id", "x-claude-code-session-id"} {
		headers.Set(name, " first ")
		headers.Add(name, "second")
		require.Equal(t, expected, Identity(headers, []byte(`{"client_metadata":{"session_id":"fallback"}}`)), name)
		headers.Set(name, "lower-priority")
	}
	require.Equal(t, expected, Identity(headers, []byte(`{"metadata":{"session_id":"first"}}`)))
	headers.Set("x-claude-code-session-id", "   ")
	headers.Set("session_id", "first")
	require.Equal(t, expected, Identity(headers, nil))
}
