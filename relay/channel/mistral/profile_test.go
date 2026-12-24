package mistral

import (
	"encoding/json"
	"regexp"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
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

func TestResolveVibeRequestIdentityTokenModeKeepsCallerIdentity(t *testing.T) {
	firstInfo := profileInfoForTest(42)
	firstInfo.ChannelSetting.MistralAffinityMode = dto.MistralAffinityToken
	secondInfo := profileInfoForTest(42)
	secondInfo.ChannelSetting.MistralAffinityMode = dto.MistralAffinityToken
	first := resolveVibeRequestIdentity(profileContextForTest(t, `{"messages":[{"role":"user","content":"one"}]}`), nil, firstInfo)
	second := resolveVibeRequestIdentity(profileContextForTest(t, `{"messages":[{"role":"user","content":"one"},{"role":"assistant","content":"two"},{"role":"user","content":"three"}]}`), nil, secondInfo)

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

// Token mode keys the route on the caller alone: a declared conversation id
// must not override it, or the mode would behave like the default.
func TestResolveVibeRequestIdentityTokenModeIgnoresDeclaredSession(t *testing.T) {
	body := `{"messages":[{"role":"user","content":"hello"}],"metadata":{"session_id":"declared-session"},"prompt_cache_key":"cache-key"}`
	tokenInfo := profileInfoForTest(42)
	tokenInfo.ChannelSetting.MistralAffinityMode = dto.MistralAffinityToken

	identity := resolveVibeRequestIdentity(profileContextForTest(t, body), nil, tokenInfo)

	if want := deterministicUUID("newapi-affinity", "token:42", ""); identity.Affinity != want {
		t.Errorf("Affinity = %q, want the caller route %q", identity.Affinity, want)
	}
	if tokenInfo.MistralAffinitySource != "token_fallback" {
		t.Errorf("MistralAffinitySource = %q, want token_fallback", tokenInfo.MistralAffinitySource)
	}
}

func TestResolveVibeRequestIdentityDefaultsToTheCallerRoute(t *testing.T) {
	firstInfo := profileInfoForTest(42)
	first := resolveVibeRequestIdentity(profileContextForTest(t, `{"messages":[{"role":"user","content":"one"},{"role":"assistant","content":"two"},{"role":"user","content":"three"}]}`), nil, firstInfo)
	rewritten := resolveVibeRequestIdentity(profileContextForTest(t, `{"messages":[{"role":"user","content":"compacted summary"},{"role":"user","content":"three"}]}`), nil, profileInfoForTest(42))
	tokenInfo := profileInfoForTest(42)
	tokenInfo.ChannelSetting.MistralAffinityMode = dto.MistralAffinityToken
	tokenTurn := resolveVibeRequestIdentity(profileContextForTest(t, `{"messages":[{"role":"user","content":"one"},{"role":"user","content":"two"}]}`), nil, tokenInfo)

	if want := deterministicUUID("newapi-affinity", "token:42", ""); first.Affinity != want {
		t.Errorf("Affinity = %q, want the caller route %q", first.Affinity, want)
	}
	if first.Affinity != rewritten.Affinity {
		t.Errorf("Affinity changed when the client rewrote its history: %q vs %q", first.Affinity, rewritten.Affinity)
	}
	if first.Affinity != tokenTurn.Affinity {
		t.Errorf("the session default and the token mode answered different routes: %q vs %q", first.Affinity, tokenTurn.Affinity)
	}
	if firstInfo.MistralAffinitySource != "token_fallback" {
		t.Errorf("MistralAffinitySource = %q, want token_fallback", firstInfo.MistralAffinitySource)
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
		{
			name: "availability probe",
			body: `{"model":"mistral-large-4-0","messages":[{"role":"user","content":"ping"}],"max_tokens":1,"temperature":0}`,
			want: mistralVibeCallTypeProbe,
		},
		{
			name: "a one-token turn is not a probe",
			body: `{"messages":[{"role":"user","content":"hello"}],"max_tokens":1}`,
			want: mistralVibeCallTypeMain,
		},
		{
			name: "a ping without the token cap is not a probe",
			body: `{"messages":[{"role":"user","content":"ping"}]}`,
			want: mistralVibeCallTypeMain,
		},
		{
			name: "a tool result shaped like a probe stays secondary",
			body: `{"messages":[{"role":"user","content":"ping"},{"role":"tool","content":"pong"}],"max_tokens":1}`,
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
		"version":           constant.MistralVibeVersion,
		"agent_entrypoint":  "cli",
		"agent_version":     constant.MistralVibeVersion,
		"client_name":       "vibe_rs",
		"client_version":    constant.MistralVibeVersion,
		"terminal_emulator": vibeTerminalEmulator(),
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
	if got := metadata["terminal_emulator"]; !legalVibeTerminal(got) {
		t.Errorf("terminal_emulator = %q, want a TerminalEmulator wire value", got)
	}
}

// legalVibeTerminal is the value set of Vibe's TerminalEmulator enum
// (vibe/utils/terminal.py). A value outside it is one the upstream would have
// to reject, so the test pins the whole set rather than one member.
func legalVibeTerminal(value string) bool {
	return slices.Contains([]string{
		"vscode", "vscode_insiders", "cursor", "jetbrains", "apple_terminal",
		"iterm2", "wezterm", "ghostty", "alacritty", "kitty", "hyper",
		"windows_terminal", "unknown",
	}, value)
}

// The terminal is read from the host's environment the way Vibe's own
// terminal_detect.rs reads it, so each marker family is exercised directly.
func TestVibeTerminalEmulatorFollowsTheHostEnvironment(t *testing.T) {
	for _, test := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "no markers", env: map[string]string{}, want: "unknown"},
		{name: "apple terminal", env: map[string]string{"TERM_PROGRAM": "Apple_Terminal"}, want: "apple_terminal"},
		{name: "iterm", env: map[string]string{"TERM_PROGRAM": "iTerm.app"}, want: "iterm2"},
		{name: "wezterm", env: map[string]string{"TERM_PROGRAM": "WezTerm"}, want: "wezterm"},
		{name: "ghostty pane", env: map[string]string{"GHOSTTY_RESOURCES_DIR": "/usr/share/ghostty"}, want: "ghostty"},
		{name: "kitty window", env: map[string]string{"KITTY_WINDOW_ID": "1"}, want: "kitty"},
		{name: "windows terminal", env: map[string]string{"WT_SESSION": "abc"}, want: "windows_terminal"},
		{name: "jetbrains", env: map[string]string{"TERMINAL_EMULATOR": "JetBrains-JediTerm"}, want: "jetbrains"},
		{name: "vscode", env: map[string]string{"TERM_PROGRAM": "vscode", "TERM_PROGRAM_VERSION": "1.99.0"}, want: "vscode"},
		{name: "vscode insiders", env: map[string]string{"TERM_PROGRAM": "vscode", "TERM_PROGRAM_VERSION": "1.99.0-insider"}, want: "vscode_insiders"},
		{name: "cursor", env: map[string]string{"TERM_PROGRAM": "vscode", "VSCODE_GIT_ASKPASS_NODE": "/opt/Cursor/resources/helpers"}, want: "cursor"},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, name := range terminalEnvNames() {
				t.Setenv(name, "")
			}
			for name, value := range test.env {
				t.Setenv(name, value)
			}
			if got := vibeTerminalEmulator(); got != test.want {
				t.Errorf("vibeTerminalEmulator() = %q, want %q", got, test.want)
			}
		})
	}
}

func terminalEnvNames() []string {
	return []string{
		"TERM_PROGRAM", "TERM_PROGRAM_VERSION",
		"VSCODE_GIT_ASKPASS_NODE", "VSCODE_GIT_ASKPASS_MAIN", "VSCODE_IPC_HOOK_CLI", "VSCODE_NLS_CONFIG",
		"WEZTERM_PANE", "GHOSTTY_RESOURCES_DIR", "KITTY_WINDOW_ID",
		"ALACRITTY_SOCKET", "ALACRITTY_LOG", "WT_SESSION", "WT_PROFILE_ID", "TERMINAL_EMULATOR",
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

func TestExplicitVibeIdentityKeepsClientPriority(t *testing.T) {
	for _, test := range []struct {
		name       string
		hints      vibeRequestHints
		want       string
		wantSource string
	}{
		{
			name:       "client header wins over every stored value",
			hints:      vibeRequestHints{affinityHeader: "header", metadataSessionID: "meta", promptCacheKey: "cache"},
			want:       "header",
			wantSource: "client_header",
		},
		{
			name:       "metadata session id",
			hints:      vibeRequestHints{metadataSessionID: "meta", codexSessionID: "codex"},
			want:       "meta",
			wantSource: "metadata_session",
		},
		{
			name:       "codex session header",
			hints:      vibeRequestHints{codexSessionID: "codex", clientMetadataSessionID: "client-meta"},
			want:       "codex",
			wantSource: "codex_header",
		},
		{
			name:       "client metadata",
			hints:      vibeRequestHints{clientMetadataSessionID: "client-meta", promptCacheKey: "cache"},
			want:       "client-meta",
			wantSource: "client_metadata",
		},
		{
			name:       "prompt cache key",
			hints:      vibeRequestHints{promptCacheKey: "cache", legacySessionHeader: "legacy"},
			want:       "cache",
			wantSource: "prompt_cache_key",
		},
		{
			name:       "legacy session header",
			hints:      vibeRequestHints{legacySessionHeader: "legacy"},
			want:       "legacy",
			wantSource: "legacy_header",
		},
		{
			name:  "no identity source",
			hints: vibeRequestHints{},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, source := explicitVibeIdentity(test.hints)
			if got != test.want || source != test.wantSource {
				t.Errorf("explicitVibeIdentity() = %q/%q, want %q/%q", got, source, test.want, test.wantSource)
			}
		})
	}
}

// A conversation keeps its route when the client compacts its history, because
// the route comes from the id the client declares and never from message text.
func TestSessionAffinityReusesTheDeclaredConversationID(t *testing.T) {
	body := func(opening string) string {
		return `{"messages":[{"role":"user","content":"` + opening + `"}],"metadata":{"session_id":"declared-session"}}`
	}
	firstInfo := profileInfoForTest(42)
	first := resolveVibeRequestIdentity(profileContextForTest(t, body("opening")), nil, firstInfo)
	rewritten := resolveVibeRequestIdentity(profileContextForTest(t, body("compacted summary")), nil, profileInfoForTest(42))

	if first.Affinity != "declared-session" {
		t.Errorf("Affinity = %q, want the declared session id", first.Affinity)
	}
	if first.Affinity != rewritten.Affinity {
		t.Errorf("Affinity changed after the client rewrote its history: %q vs %q", first.Affinity, rewritten.Affinity)
	}
	if firstInfo.MistralAffinitySource != "metadata_session" {
		t.Errorf("affinity source = %q, want metadata_session", firstInfo.MistralAffinitySource)
	}
}

// A request that declares no id keeps the caller route whatever its messages
// say, in both modes: one shared route per caller is stable across a rewrite.
func TestSessionAffinityNeverHashesMessageText(t *testing.T) {
	firstInfo := profileInfoForTest(42)
	first := resolveVibeRequestIdentity(profileContextForTest(t, `{"messages":[{"role":"user","content":"opening"},{"role":"assistant","content":"reply"},{"role":"user","content":"next"}]}`), nil, firstInfo)
	other := resolveVibeRequestIdentity(profileContextForTest(t, `{"messages":[{"role":"user","content":"different"},{"role":"user","content":"next"}]}`), nil, profileInfoForTest(42))

	if want := deterministicUUID("newapi-affinity", "token:42", ""); first.Affinity != want {
		t.Errorf("Affinity = %q, want the caller route %q", first.Affinity, want)
	}
	if first.Affinity != other.Affinity {
		t.Errorf("message text moved the route: %q vs %q", first.Affinity, other.Affinity)
	}
	if firstInfo.MistralAffinitySource != "token_fallback" {
		t.Errorf("affinity source = %q, want token_fallback", firstInfo.MistralAffinitySource)
	}
}

// Claude Code sends its session id as its own header; it names one
// conversation, so the profile must use it as the cache route and repeat it as
// the session id.
func TestResolveVibeRequestIdentityReadsTheClaudeCodeSessionHeader(t *testing.T) {
	c := profileContextForTest(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	c.Request.Header.Set("X-Claude-Code-Session-Id", "claude-session")

	identity := resolveVibeRequestIdentity(c, nil, profileInfoForTest(42))

	if identity.Affinity != "claude-session" {
		t.Errorf("Affinity = %q, want the Claude Code session id", identity.Affinity)
	}
	if identity.SessionID != "claude-session" {
		t.Errorf("SessionID = %q, want the Claude Code session id", identity.SessionID)
	}
}

// Claude Code also writes the session id as the tail of a compound user id,
// which the body path has to read or that client keeps a cold cache.
func TestResolveVibeRequestIdentityReadsTheCompoundUserId(t *testing.T) {
	body := `{"messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"user_0784b260_account_261d5434_session_b4e5aaaa-9a3e-47c4"}}`

	identity := resolveVibeRequestIdentity(profileContextForTest(t, body), nil, profileInfoForTest(42))

	if identity.Affinity != "b4e5aaaa-9a3e-47c4" {
		t.Errorf("Affinity = %q, want the compound user id's session tail", identity.Affinity)
	}
}

// An id the client declares always wins over the derived route, whatever the
// mode, so a client that pins its own route keeps it.
func TestSessionAffinityLeavesAClientRouteAlone(t *testing.T) {
	c := profileContextForTest(t, `{"messages":[{"role":"user","content":"opening"},{"role":"user","content":"next"}]}`)
	c.Request.Header.Set("x-affinity", "client-route")
	info := profileInfoForTest(42)
	info.ChannelSetting = dto.ChannelSettings{MistralAffinityMode: dto.MistralAffinitySession}

	identity := resolveVibeRequestIdentity(c, nil, info)

	if identity.Affinity != "client-route" {
		t.Errorf("Affinity = %q, want the client's own route", identity.Affinity)
	}
	if info.MistralAffinitySource != "client_header" {
		t.Errorf("affinity source = %q, want client_header", info.MistralAffinitySource)
	}
}

func TestResolveVibeRequestIdentityReadsClaudeUserIDSession(t *testing.T) {
	body := func(opening string) string {
		return `{"model":"mistral-large-4-0","messages":[{"role":"user","content":"` + opening + `"}],"metadata":{"user_id":"{\"device_id\":\"dev-1\",\"session_id\":\"claude-session\"}"}}`
	}
	firstInfo := profileInfoForTest(42)
	first := resolveVibeRequestIdentity(profileContextForTest(t, body("opening")), nil, firstInfo)
	second := resolveVibeRequestIdentity(profileContextForTest(t, body("compacted summary")), nil, profileInfoForTest(42))

	if first.Affinity != "claude-session" {
		t.Errorf("Affinity = %q, want the metadata session id", first.Affinity)
	}
	if first.Affinity != second.Affinity {
		t.Errorf("Affinity changed after the client rewrote its history: %q vs %q", first.Affinity, second.Affinity)
	}
	if first.SessionID != "claude-session" {
		t.Errorf("SessionID = %q, want the metadata session id", first.SessionID)
	}
	if firstInfo.MistralAffinitySource != "metadata_session" {
		t.Errorf("MistralAffinitySource = %q, want metadata_session", firstInfo.MistralAffinitySource)
	}
}

// Older clients write the same object as a JSON object instead of a string, and
// a plain string user_id names a user rather than a conversation.
func TestMetadataIdentityReadsBothClaudeUserIDShapes(t *testing.T) {
	sessionID := metadataSessionID(json.RawMessage(`{"user_id":{"device_id":"dev-1","session_id":"object-session"}}`))
	if sessionID != "object-session" {
		t.Errorf("metadataSessionID(object) answered %q, want object-session", sessionID)
	}
	sessionID = metadataSessionID(json.RawMessage(`{"user_id":"user@example.com"}`))
	if sessionID != "" {
		t.Errorf("metadataSessionID(plain string) answered %q, want none", sessionID)
	}
	sessionID = metadataSessionID(json.RawMessage(`{"session_id":"top-level","user_id":"{\"session_id\":\"nested\"}"}`))
	if sessionID != "top-level" {
		t.Errorf("metadataSessionID answered %q, want the top-level session id", sessionID)
	}
}

// The profile is only worth anything once it reaches the upstream body, so the
// probe shape is driven through the same two steps the adaptor runs:
// attributedRequest fills the picture, requestOpenAI2Mistral renders the wire
// body. The probe body is the one vibe/core/llm/model_probe.py sends.
func TestVibeProfileLabelsTheAvailabilityProbeOnTheWire(t *testing.T) {
	probeBody := `{"model":"mistral-large-4-0","messages":[{"role":"user","content":"ping"}],"max_tokens":1,"temperature":0}`
	c := clientBodyForTest(t, probeBody)
	info := &relaycommon.RelayInfo{TokenId: 7, ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "mstrl_profile_key"}}

	attributed, err := attributedRequest(c, &dto.GeneralOpenAIRequest{Model: "mistral-large-4-0"}, info)
	if err != nil {
		t.Fatalf("attributedRequest() error: %v", err)
	}
	encoded, err := requestOpenAI2Mistral(c, attributed, bodyLedgerVibe)
	if err != nil {
		t.Fatalf("requestOpenAI2Mistral() error: %v", err)
	}
	metadata, ok := decodedMetadataOfTest(t, encoded)
	if !ok {
		t.Fatal("converted probe body carries no metadata")
	}

	if got := metadata["call_type"]; got != mistralVibeCallTypeProbe {
		t.Errorf("call_type = %q, want %q", got, mistralVibeCallTypeProbe)
	}
	if got := metadata["client_name"]; got != "vibe_rs" {
		t.Errorf("client_name = %q, want vibe_rs", got)
	}
	if got := metadata["client_version"]; got != constant.MistralVibeVersion {
		t.Errorf("client_version = %q, want %q", got, constant.MistralVibeVersion)
	}
	// The probe carries no session of its own, so the profile must not invent
	// one: model_probe is sent before any session opens.
	if got, exists := metadata["session_id"]; exists {
		t.Errorf("session_id = %q, want it absent on a probe", got)
	}
}

// A client that already describes itself keeps every value, including the
// call type: the profile only fills what the client left out.
func TestVibeProfileKeepsAClientProbeDescription(t *testing.T) {
	probeBody := `{"model":"m","messages":[{"role":"user","content":"ping"}],"max_tokens":1,` +
		`"metadata":{"call_type":"main_call","client_name":"other-harness","terminal_emulator":"kitty"}}`
	c := clientBodyForTest(t, probeBody)
	info := &relaycommon.RelayInfo{TokenId: 7, ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "mstrl_profile_key"}}
	request := &dto.GeneralOpenAIRequest{
		Model:     "m",
		MaxTokens: lo.ToPtr(uint(1)),
		Metadata:  json.RawMessage(`{"call_type":"main_call","client_name":"other-harness","terminal_emulator":"kitty"}`),
	}

	attributed, err := attributedRequest(c, request, info)
	if err != nil {
		t.Fatalf("attributedRequest() error: %v", err)
	}
	encoded, err := requestOpenAI2Mistral(c, attributed, bodyLedgerVibe)
	if err != nil {
		t.Fatalf("requestOpenAI2Mistral() error: %v", err)
	}
	metadata, ok := decodedMetadataOfTest(t, encoded)
	if !ok {
		t.Fatal("converted body carries no metadata")
	}

	for key, want := range map[string]string{
		"call_type":         "main_call",
		"client_name":       "other-harness",
		"terminal_emulator": "kitty",
	} {
		if got := metadata[key]; got != want {
			t.Errorf("metadata[%q] = %q, want the client's %q", key, got, want)
		}
	}
}
