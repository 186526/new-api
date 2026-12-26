package cachebreakdiff

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestFirstDifference(t *testing.T) {
	raw := `{"tools":[{"name":"read"},{"name":"edit"}],"system":"confidential","messages":[{"role":"user","content":[{"text":"a"},{"text":"b"}]}]}`
	before := Fingerprint([]byte(raw))
	require.Len(t, before, 6)
	serialized, _ := json.Marshal(before)
	require.NotContains(t, string(serialized), "confidential")
	for _, tc := range []struct{ from, to, path, kind string }{
		{"confidential", "rotated", "system", "system_changed"},
		{`{"name":"read"},{"name":"edit"}`, `{"name":"edit"},{"name":"read"}`, "tools[0]", "tools_reordered"},
		{`"b"`, `"c"`, "messages[0].content[1]", "message_changed"},
		{`]}]}`, ` ]},{"role":"user","content":"c"}]}`, "messages[1]", "appended"},
	} {
		next := Fingerprint([]byte(strings.Replace(raw, tc.from, tc.to, 1)))
		delta := compare(before, next)
		require.Equal(t, tc.path, delta.Path)
		require.Equal(t, tc.kind, delta.Kind)
	}
}

func TestHistoryDoesNotRegress(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	for _, client := range []*redis.Client{nil, db} {
		key := common.GetUUID()
		older := Begin(ctx, client, key)
		newer := Begin(ctx, client, key)
		newer.Commit(ctx, Turn{Model: "new", Key: "key1"})
		older.Commit(ctx, Turn{Model: "old"})
		latest := Begin(ctx, client, key)
		require.Equal(t, "new", latest.previous.Model)
		result := latest.Compare(Turn{Model: "new", Key: "key2"})
		require.True(t, result.KeyChanged)
		require.False(t, result.ModelChanged)
	}
}

func TestReliableIdentity(t *testing.T) {
	headers := http.Header{}
	require.Empty(t, Identity(headers, []byte(`{"metadata":{"user_id":"user"},"messages":[{"content":"test"}]}`)))
	headers.Set("X-Affinity", "root")
	first := Identity(headers, []byte(`{"metadata":{"session_id":"child-1"}}`))
	second := Identity(headers, []byte(`{"metadata":{"session_id":"child-2"}}`))
	require.NotEmpty(t, first)
	require.NotEqual(t, first, second)
	require.NotContains(t, first, "child")
	headers.Del("X-Affinity")
	require.NotEmpty(t, Identity(headers, []byte(`{"metadata":{"user_id":"{\"session_id\":\"claude\"}"}}`)))
}

func TestStreamedIdentityMatchesMemory(t *testing.T) {
	headers := http.Header{}
	headers.Set("Mcp-Session-Id", "same")
	expected := Identity(headers, nil)
	require.NotEmpty(t, expected)
	long := strings.Repeat(`\u2764`, 18000) + strings.Repeat(`\"`, 32000)
	for _, raw := range []string{
		`{"met\u0061data":{"session_id":"same"}}`,
		`{"response":{"request":{"metadata":{"session_id":"same"}}}}`,
		`{"input":[{"image_url":"` + long + `"}],"metadata":{"session_id":"same"}}`,
		`{"client_metadata":{"session_id":"same"}}`,
		`{"metadata":{"user_id":"{\"session_id\":\"same\"}"}}`,
	} {
		require.Equal(t, expected, Identity(nil, []byte(raw)))
		require.Equal(t, expected, ReaderIdentity(nil, strings.NewReader(raw)))
	}
	require.Empty(t, ReaderIdentity(nil, strings.NewReader(`{"metadata":{"session_id":"`+long+`"}}`)))
	require.Empty(t, Identity(nil, []byte(`{"metadata":{"session_id":{}}}`)))
}

func TestFailureDoesNotExtendPrefixTTL(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer client.Close()
	first := Begin(t.Context(), client, "session")
	first.Commit(t.Context(), Turn{Channel: 1})
	server.FastForward(retention - time.Minute)
	require.Equal(t, 1, Begin(t.Context(), client, "session").previous.Channel)
	server.FastForward(2 * time.Minute)
	require.Zero(t, Begin(t.Context(), client, "session").previous.Channel)
}
