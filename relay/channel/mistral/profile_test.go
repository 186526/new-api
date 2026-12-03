package mistral

import (
	"encoding/json"
	"regexp"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func profileContextForTest(t *testing.T, body string) *gin.Context {
	t.Helper()
	return clientBodyForTest(t, body)
}

func profileInfoForTest(tokenID int) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		TokenId:     tokenID,
		UserId:      77,
		ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "mstrl_profile_key"},
	}
}

func TestResolveVibeRequestIdentityKeepsRootAffinityAndChildSession(t *testing.T) {
	c := profileContextForTest(t, `{"model":"m","messages":[{"role":"user","content":"hello"}],"metadata":{"session_id":"child-session"}}`)
	c.Request.Header.Set("x-affinity", "root-session")

	identity := resolveVibeRequestIdentity(c, nil, profileInfoForTest(11))

	if identity.Affinity != "root-session" {
		t.Errorf("Affinity = %q, want the client's root id", identity.Affinity)
	}
	if identity.SessionID != "child-session" {
		t.Errorf("SessionID = %q, want the client's child id", identity.SessionID)
	}
}

func TestResolveVibeRequestIdentitySourcePriority(t *testing.T) {
	for _, test := range []struct {
		name   string
		header string
		body   string
		want   string
	}{
		{
			name: "metadata session id",
			body: `{"metadata":{"session_id":"meta-session"},"messages":[]}`,
			want: "meta-session",
		},
		{
			name:   "codex session header",
			header: "Session_id",
			body:   `{"messages":[]}`,
			want:   "codex-session",
		},
		{
			name: "codex client metadata",
			body: `{"client_metadata":{"thread_id":"codex-thread"},"input":[]}`,
			want: "codex-thread",
		},
		{
			name: "prompt cache key",
			body: `{"prompt_cache_key":"cache-key","messages":[]}`,
			want: "cache-key",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := profileContextForTest(t, test.body)
			switch test.header {
			case "Session_id":
				c.Request.Header.Set("Session_id", "codex-session")
			}
			identity := resolveVibeRequestIdentity(c, nil, profileInfoForTest(11))
			if test.header == "Session_id" && identity.Affinity != test.want {
				t.Errorf("Affinity = %q, want %q", identity.Affinity, test.want)
			}
			if test.header != "Session_id" && identity.SessionID != test.want {
				t.Errorf("SessionID = %q, want %q", identity.SessionID, test.want)
			}
		})
	}
}

func TestResolveVibeRequestIdentityReadsLegacySessionHeader(t *testing.T) {
	c := profileContextForTest(t, `{"messages":[]}`)
	c.Request.Header.Set("X-Session-Id", "legacy-session")

	identity := resolveVibeRequestIdentity(c, nil, profileInfoForTest(11))

	if identity.SessionID != "legacy-session" {
		t.Errorf("SessionID = %q, want the legacy header", identity.SessionID)
	}
}

func TestResolveVibeRequestIdentityFallsBackToCallerIdentity(t *testing.T) {
	first := resolveVibeRequestIdentity(profileContextForTest(t, `{"messages":[{"role":"user","content":"one"}]}`), nil, profileInfoForTest(42))
	second := resolveVibeRequestIdentity(profileContextForTest(t, `{"messages":[{"role":"user","content":"one"},{"role":"assistant","content":"two"},{"role":"user","content":"three"}]}`), nil, profileInfoForTest(42))

	if !uuidShape.MatchString(first.Affinity) {
		t.Errorf("Affinity = %q, want a UUID-shaped id", first.Affinity)
	}
	if first.Affinity != second.Affinity {
		t.Errorf("Affinity changed between turns: %q vs %q", first.Affinity, second.Affinity)
	}
	if first.SessionID != second.SessionID {
		t.Errorf("SessionID changed within one conversation: %q vs %q", first.SessionID, second.SessionID)
	}
	if first.MessageID == second.MessageID {
		t.Error("MessageID did not change with a new user message")
	}
}

func TestResolveVibeRequestIdentityLeavesUnknownSessionsEmpty(t *testing.T) {
	c := profileContextForTest(t, `{"messages":[{"role":"user","content":"hello"}]}`)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "mstrl_profile_key"}}

	identity := resolveVibeRequestIdentity(c, nil, info)

	if identity.Affinity != "" || identity.SessionID != "" {
		t.Errorf("identity = %+v, want no session id without a stable source", identity)
	}
}

func TestResolveVibeRequestIdentityIgnoresChannelTests(t *testing.T) {
	c := profileContextForTest(t, `{"messages":[]}`)
	c.Request.Header.Set("x-affinity", "root-session")
	info := profileInfoForTest(11)
	info.IsChannelTest = true

	if identity := resolveVibeRequestIdentity(c, nil, info); identity != (vibeRequestIdentity{}) {
		t.Errorf("identity = %+v, want the zero identity for a channel test", identity)
	}
}

func TestResolveVibeRequestIdentityInfersCallType(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{
			name: "chat user turn",
			body: `{"messages":[{"role":"user","content":"hello"}]}`,
			want: mistralVibeCallTypeMain,
		},
		{
			name: "chat tool result",
			body: `{"messages":[{"role":"user","content":"run it"},{"role":"assistant","tool_calls":[]},{"role":"tool","content":"done"}]}`,
			want: mistralVibeCallTypeSub,
		},
		{
			name: "responses tool output",
			body: `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"run it"}]},{"type":"function_call_output","call_id":"c1","output":"done"}]}`,
			want: mistralVibeCallTypeSub,
		},
		{
			name: "claude tool result",
			body: `{"messages":[{"role":"user","content":[{"type":"text","text":"run it"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"done"}]}]}`,
			want: mistralVibeCallTypeSub,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity := resolveVibeRequestIdentity(profileContextForTest(t, test.body), nil, profileInfoForTest(11))
			if identity.CallType != test.want {
				t.Errorf("CallType = %q, want %q", identity.CallType, test.want)
			}
		})
	}
}

func TestBuildVibeRequestMetadataFillsTheRequestPicture(t *testing.T) {
	c := profileContextForTest(t, `{"messages":[{"role":"user","content":"hello"}]}`)
	info := profileInfoForTest(11)

	metadata := buildVibeRequestMetadata(c, nil, info)

	for key, want := range map[string]string{
		"call_source":       "vibe_code",
		"call_type":         "main_call",
		"host_kind":         "local",
		"version":           "3.2.0",
		"agent_entrypoint":  "cli",
		"agent_version":     "3.2.0",
		"client_name":       "vibe_client",
		"client_version":    "3.2.0",
		"terminal_emulator": "unknown",
	} {
		if got := metadata[key]; got != want {
			t.Errorf("metadata[%q] = %q, want %q", key, got, want)
		}
	}
	if !uuidShape.MatchString(metadata["session_id"]) {
		t.Errorf("session_id = %q, want a UUID-shaped id", metadata["session_id"])
	}
	if !uuidShape.MatchString(metadata["message_id"]) {
		t.Errorf("message_id = %q, want a UUID-shaped id", metadata["message_id"])
	}
	if metadata["os"] == "" || metadata["arch"] == "" {
		t.Errorf("metadata = %v, want the launch environment filled", metadata)
	}
}

func TestBuildVibeRequestMetadataLeavesClientValuesAlone(t *testing.T) {
	c := profileContextForTest(t, `{"messages":[{"role":"user","content":"hello"}],"metadata":{"session_id":"client-session","call_type":"secondary_call","client_name":"real-vibe"}}`)

	metadata := buildVibeRequestMetadata(c, nil, profileInfoForTest(11))
	clientMetadata := json.RawMessage(`{"session_id":"client-session","call_type":"secondary_call","client_name":"real-vibe"}`)
	merged, err := mergeMistralMetadata(clientMetadata, metadata)

	if err != nil {
		t.Fatalf("mergeMistralMetadata() error: %v", err)
	}
	var decoded map[string]string
	if err := json.Unmarshal(merged, &decoded); err != nil {
		t.Fatalf("decode merged metadata: %v", err)
	}
	if got := decoded["session_id"]; got != "client-session" {
		t.Errorf("session_id = %q, want the client's value", got)
	}
	if got := decoded["call_type"]; got != "secondary_call" {
		t.Errorf("call_type = %q, want the client's value", got)
	}
	if got := decoded["client_name"]; got != "real-vibe" {
		t.Errorf("client_name = %q, want the client's value", got)
	}
}

func TestDeterministicUUIDIsStableAndShaped(t *testing.T) {
	first := deterministicUUID("namespace", "session", "text")
	second := deterministicUUID("namespace", "session", "text")
	other := deterministicUUID("namespace", "session", "other")

	if first != second {
		t.Errorf("deterministicUUID changed: %q vs %q", first, second)
	}
	if first == other {
		t.Error("different text produced the same id")
	}
	if !uuidShape.MatchString(first) {
		t.Errorf("id = %q, want a UUID shape", first)
	}
}
