package mistral

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"

	"github.com/gin-gonic/gin"
)

// vibeRequestIdentity is the session identity a request carries in the Vibe
// request picture. An empty field has no reliable source and is left out of the
// request.
type vibeRequestIdentity struct {
	SessionID string // metadata.session_id
	Affinity  string // x-affinity
	MessageID string // metadata.message_id
	CallType  string // main_call / secondary_call / model_probe
}

// vibeRequestHints is everything the client request says about its session,
// read once from the stored body and the request headers.
type vibeRequestHints struct {
	affinityHeader          string
	metadataSessionID       string
	codexSessionID          string
	clientMetadataSessionID string
	promptCacheKey          string
	claudeSessionHeader     string
	legacySessionHeader     string
	firstUserText           string
	lastUserText            string
	lastIsToolResult        bool
	messageCount            int
	modelProbe              bool
	maxTokens               uint
}

const (
	mistralVibeCallTypeMain  = "main_call"
	mistralVibeCallTypeSub   = "secondary_call"
	mistralVibeCallTypeProbe = "model_probe"
	mistralVibeAgentEntry    = "cli"
	// mistralVibeClientName is `ClientInfo.name` of the Rust CLI entry
	// (vibe/cli-rust/src/startup/mod.rs, CLIENT_NAME), which is what the
	// server copies into the request metadata's client_name.
	mistralVibeClientName      = "vibe_rs"
	mistralVibeHostKindLocal   = "local"
	mistralVibeUnknownTerminal = "unknown"
	// mistralVibeProbePrompt and mistralVibeProbeMaxTokens are the one-token
	// "ping" completion Vibe sends as its fast-model availability probe
	// (vibe/core/llm/model_probe.py: _PROBE_PROMPT, _PROBE_MAX_TOKENS).
	mistralVibeProbePrompt    = "ping"
	mistralVibeProbeMaxTokens = 1
)

// resolveVibeRequestIdentity reads the session identity of a request from the
// client headers and the stored body. The route comes from an id the client
// declares, never from message text: a client rewrites its opening message
// when it compacts the history, and some clients prepend changing text to it,
// so a route keyed on it moves a conversation to an uncached shard. A request
// that declares no id keeps one route per caller.
func resolveVibeRequestIdentity(c *gin.Context, request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) vibeRequestIdentity {
	if c == nil || info == nil || info.IsChannelTest {
		return vibeRequestIdentity{}
	}
	hints := collectVibeRequestHints(c, request)
	identity := vibeRequestIdentity{
		CallType: inferredCallType(hints),
	}
	caller := callerIdentity(info)
	explicit, affinitySource := explicitVibeIdentity(hints)
	if !info.ChannelSetting.UsesSessionAffinity() {
		// Token mode keys the route on the caller alone: an id a client
		// declares describes one conversation, and honoring it would make the
		// mode mean nothing.
		explicit, affinitySource = "", ""
	}

	identity.Affinity = explicit
	if identity.Affinity == "" && caller != "" {
		identity.Affinity = deterministicUUID("newapi-affinity", caller, "")
		affinitySource = "token_fallback"
	}
	// The resolved route is recorded here, where the client's own request is
	// still readable. A later caller that only has a rewritten body can reuse
	// it instead of resolving against the attribution it just wrote.
	if affinitySource != "" {
		info.MistralAffinitySource = affinitySource
	}
	info.MistralAffinity = identity.Affinity

	switch {
	case hints.metadataSessionID != "":
		// A Vibe fork keeps the root session id in x-affinity and the child id
		// here; both values are preserved.
		identity.SessionID = hints.metadataSessionID
	case explicit != "":
		identity.SessionID = explicit
	case identity.Affinity != "":
		identity.SessionID = identity.Affinity
	}

	if identity.SessionID != "" && hints.lastUserText != "" {
		identity.MessageID = deterministicUUID("newapi-message", identity.SessionID, hints.lastUserText)
	}
	return identity
}

// buildVibeRequestMetadata returns the request metadata fields a Vibe CLI
// request carries. Only fields without a reliable client value are meant to be
// filled in; the caller merges them without overwriting the client's own keys.
func buildVibeRequestMetadata(c *gin.Context, request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) map[string]string {
	if c == nil || info == nil || info.IsChannelTest {
		return nil
	}
	identity := resolveVibeRequestIdentity(c, request, info)
	metadata := map[string]string{
		mistralVibeCallSourceKey: mistralVibeCallSource,
		mistralVibeCallTypeKey:   identity.CallType,
		"host_kind":              mistralVibeHostKindLocal,
		"os":                     runtime.GOOS,
		"arch":                   vibeMachineArch(),
		"version":                mistralVibeVersion,
		"agent_entrypoint":       mistralVibeAgentEntry,
		"agent_version":          mistralVibeVersion,
		"client_name":            mistralVibeClientName,
		"client_version":         mistralVibeVersion,
		"terminal_emulator":      vibeTerminalEmulator(),
	}
	if version := hostOSVersion(); version != "" {
		metadata["os_version"] = version
	}
	// A probe is not a conversation: Vibe sends it with session_id=None, so the
	// profile writes neither a session nor a message id for one. The cache
	// route still comes from x-affinity, which the header carries separately.
	if identity.CallType != mistralVibeCallTypeProbe {
		if identity.SessionID != "" {
			metadata["session_id"] = identity.SessionID
		}
		if identity.MessageID != "" {
			metadata["message_id"] = identity.MessageID
		}
	}
	return metadata
}

// mergeMistralMetadata adds the profile fields a client left out. A client
// value that survived sanitizing wins, so a Vibe client's own description is
// never replaced.
func mergeMistralMetadata(raw json.RawMessage, profile map[string]string) (json.RawMessage, error) {
	metadata, err := sanitizeMistralMetadata(raw)
	if err != nil {
		return nil, err
	}
	if len(profile) == 0 {
		return encodeMistralMetadata(metadata)
	}
	if metadata == nil {
		metadata = make(map[string]string, len(profile))
	}
	for key, value := range profile {
		if _, exists := metadata[key]; !exists {
			metadata[key] = value
		}
	}
	return encodeMistralMetadata(metadata)
}

// explicitVibeIdentity returns the first identity the client itself supplied,
// together with the name of the field it came from. A client-provided value is
// never replaced by a derived one.
func explicitVibeIdentity(hints vibeRequestHints) (identity, source string) {
	switch {
	case hints.affinityHeader != "":
		return hints.affinityHeader, "client_header"
	case hints.metadataSessionID != "":
		return hints.metadataSessionID, "metadata_session"
	case hints.claudeSessionHeader != "":
		return hints.claudeSessionHeader, "claude_header"
	case hints.codexSessionID != "":
		return hints.codexSessionID, "codex_header"
	case hints.clientMetadataSessionID != "":
		return hints.clientMetadataSessionID, "client_metadata"
	case hints.promptCacheKey != "":
		return hints.promptCacheKey, "prompt_cache_key"
	case hints.legacySessionHeader != "":
		return hints.legacySessionHeader, "legacy_header"
	default:
		return "", ""
	}
}

// inferredCallType labels the call the request makes, in the vocabulary of
// Vibe 3.2.3's TelemetryCallType (vibe/core/telemetry/types.py). The
// availability probe is recognised by its exact shape rather than by its
// wording alone: one user message reading "ping" and a one-token cap, which is
// what vibe/core/llm/model_probe.py sends. Everything else is a tool result
// (secondary_call) or a top-level turn (main_call).
func inferredCallType(hints vibeRequestHints) string {
	switch {
	case hints.modelProbe:
		return mistralVibeCallTypeProbe
	case hints.lastIsToolResult:
		return mistralVibeCallTypeSub
	default:
		return mistralVibeCallTypeMain
	}
}

func callerIdentity(info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	switch {
	case info.TokenId > 0:
		return fmt.Sprintf("token:%d", info.TokenId)
	case info.UserId > 0:
		return fmt.Sprintf("user:%d", info.UserId)
	default:
		return ""
	}
}

// deterministicUUID formats a stable UUID-shaped id from the inputs. The same
// inputs always answer the same id, across restarts and processes.
func deterministicUUID(namespace, sessionID, text string) string {
	digest := sha256.Sum256([]byte(namespace + "\x00" + sessionID + "\x00" + text))
	var id [16]byte
	copy(id[:], digest[:16])
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[0:4], id[4:6], id[6:8], id[8:10], id[10:16])
}

var (
	hostOSVersionOnce sync.Once
	hostOSVersionText string
)

// hostOSVersion is the VERSION_ID of the host running the relay, the closest
// legal value a request can carry for the client's os_version.
func hostOSVersion() string {
	hostOSVersionOnce.Do(func() {
		content, err := os.ReadFile("/etc/os-release")
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(content), "\n") {
			key, value, found := strings.Cut(line, "=")
			if !found || strings.TrimSpace(key) != "VERSION_ID" {
				continue
			}
			hostOSVersionText = strings.Trim(strings.TrimSpace(value), `"'`)
			return
		}
	})
	return hostOSVersionText
}

func vibeMachineArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	default:
		return runtime.GOARCH
	}
}

// vibeTerminalEmulator is the host terminal in Vibe's TerminalEmulator
// vocabulary (vibe/cli-rust/src/terminal_detect.rs, detect_from). The relay
// never sees the client's terminal, so it reports the one its own process runs
// under, the same way os and os_version describe the host; a server process
// with no terminal markers answers unknown, which is also the enum's own
// default. Every value comes from an environment variable Vibe reads, so the
// answer is a legal wire value and never a free-form terminal name.
func vibeTerminalEmulator() string {
	termProgram := strings.ToLower(strings.TrimSpace(os.Getenv("TERM_PROGRAM")))
	if termProgram == "vscode" {
		if isVSCodeInsiders(os.Getenv("TERM_PROGRAM_VERSION")) {
			return "vscode_insiders"
		}
		return vscodeFamilyByPath()
	}
	if terminal, ok := terminalFromTermProgram(termProgram); ok {
		return terminal
	}
	if terminal, ok := terminalFromEnvMarkers(); ok {
		return terminal
	}
	if strings.Contains(strings.ToLower(os.Getenv("TERMINAL_EMULATOR")), "jetbrains") {
		return "jetbrains"
	}
	return mistralVibeUnknownTerminal
}

// isVSCodeInsiders reports whether the TERM_PROGRAM_VERSION names an Insiders
// build, which Vibe marks by a version ending in -insider.
func isVSCodeInsiders(version string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(version)), "-insider")
}

// vscodeFamilyByPath tells Cursor, VS Code Insiders and VS Code apart from the
// install paths their VSCODE_* variables carry.
func vscodeFamilyByPath() string {
	if vscodePathsMention("cursor") {
		return "cursor"
	}
	if vscodePathsMention("insiders") {
		return "vscode_insiders"
	}
	return "vscode"
}

func vscodePathsMention(needle string) bool {
	for _, name := range []string{
		"VSCODE_GIT_ASKPASS_NODE",
		"VSCODE_GIT_ASKPASS_MAIN",
		"VSCODE_IPC_HOOK_CLI",
		"VSCODE_NLS_CONFIG",
	} {
		if strings.Contains(strings.ToLower(os.Getenv(name)), needle) {
			return true
		}
	}
	return false
}

// terminalFromTermProgram maps the TERM_PROGRAM values other than vscode.
func terminalFromTermProgram(termProgram string) (string, bool) {
	switch termProgram {
	case "apple_terminal":
		return "apple_terminal", true
	case "iterm.app":
		return "iterm2", true
	case "wezterm":
		return "wezterm", true
	case "ghostty":
		return "ghostty", true
	case "alacritty":
		return "alacritty", true
	case "kitty":
		return "kitty", true
	case "hyper":
		return "hyper", true
	default:
		return "", false
	}
}

// terminalFromEnvMarkers maps the multiplexer and terminal variables that
// remain when TERM_PROGRAM names none of them.
func terminalFromEnvMarkers() (string, bool) {
	markers := []struct {
		name     string
		terminal string
	}{
		{"WEZTERM_PANE", "wezterm"},
		{"GHOSTTY_RESOURCES_DIR", "ghostty"},
		{"KITTY_WINDOW_ID", "kitty"},
		{"ALACRITTY_SOCKET", "alacritty"},
		{"ALACRITTY_LOG", "alacritty"},
		{"WT_SESSION", "windows_terminal"},
		{"WT_PROFILE_ID", "windows_terminal"},
	}
	for _, marker := range markers {
		if os.Getenv(marker.name) != "" {
			return marker.terminal, true
		}
	}
	return "", false
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func collectVibeRequestHints(c *gin.Context, request *dto.GeneralOpenAIRequest) vibeRequestHints {
	var hints vibeRequestHints
	if c != nil && c.Request != nil {
		hints.affinityHeader = strings.TrimSpace(c.GetHeader("x-affinity"))
		hints.codexSessionID = firstNonEmptyString(
			strings.TrimSpace(c.GetHeader("Session_id")),
			strings.TrimSpace(c.GetHeader("Session-Id")),
			strings.TrimSpace(c.GetHeader("Thread_id")),
			strings.TrimSpace(c.GetHeader("Thread-Id")),
		)
		hints.claudeSessionHeader = strings.TrimSpace(c.GetHeader("X-Claude-Code-Session-Id"))
		hints.legacySessionHeader = strings.TrimSpace(c.GetHeader("X-Session-Id"))
	}

	if body := storedClientBody(c); len(body) > 0 {
		var members map[string]json.RawMessage
		if err := common.Unmarshal(body, &members); err == nil {
			hints.metadataSessionID = metadataSessionID(members["metadata"])
			hints.clientMetadataSessionID = clientMetadataIdentity(members["client_metadata"])
			hints.promptCacheKey = strings.TrimSpace(jsonString(members["prompt_cache_key"]))
			hints.firstUserText, hints.lastUserText, hints.lastIsToolResult, hints.messageCount = conversationHints(members)
			hints.maxTokens = jsonUint(members["max_tokens"])
		}
	}

	if request != nil {
		hints.metadataSessionID = firstNonEmptyString(hints.metadataSessionID, metadataSessionID(request.Metadata))
		hints.promptCacheKey = firstNonEmptyString(hints.promptCacheKey, strings.TrimSpace(request.PromptCacheKey))
		if hints.messageCount == 0 {
			hints.messageCount = len(request.Messages)
		}
		if hints.firstUserText == "" && hints.lastUserText == "" {
			hints.firstUserText, hints.lastUserText = requestUserTexts(request.Messages)
			hints.lastIsToolResult = lastRequestMessageIsToolResult(request.Messages)
		}
		if request.MaxTokens != nil {
			hints.maxTokens = *request.MaxTokens
		}
	}
	hints.modelProbe = hints.messageCount == 1 &&
		hints.firstUserText == mistralVibeProbePrompt &&
		hints.lastUserText == mistralVibeProbePrompt &&
		hints.maxTokens == mistralVibeProbeMaxTokens
	return hints
}

func storedClientBody(c *gin.Context) []byte {
	if c == nil || c.Request == nil {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil
	}
	return body
}

// metadataSessionID reads the conversation id a request's metadata carries.
// Claude Code writes its user id as a JSON object encoded inside the string
// member, {"device_id":"...","session_id":"..."}, so the object is decoded here
// as well; a plain string user id names a user, not a conversation, and answers
// no session id.
func metadataSessionID(raw json.RawMessage) string {
	var members map[string]json.RawMessage
	if len(raw) == 0 || common.Unmarshal(raw, &members) != nil {
		return ""
	}
	sessionID := strings.TrimSpace(jsonString(members["session_id"]))
	if nested := metadataUserIDMembers(members["user_id"]); nested != nil {
		sessionID = firstNonEmptyString(sessionID, strings.TrimSpace(jsonString(nested["session_id"])))
	}
	if sessionID == "" {
		// Claude Code has also written the session id as the tail of a
		// compound user id, user_<hash>_account_<uuid>_session_<uuid>.
		sessionID = compoundSessionID(members["user_id"])
	}
	return sessionID
}

// compoundSessionID reads the session id from the compound Claude Code user id
// form. The marker is looked up from the right so a hash or account id that
// contains it cannot win.
func compoundSessionID(raw json.RawMessage) string {
	value := strings.TrimSpace(jsonString(raw))
	index := strings.LastIndex(value, "_session_")
	if index < 0 {
		return ""
	}
	sessionID := strings.TrimSpace(value[index+len("_session_"):])
	if sessionID == "" || strings.ContainsAny(sessionID, " \t\r\n") {
		return ""
	}
	return sessionID
}

// metadataUserIDMembers decodes a user_id that carries a JSON object, either
// written as an object or as a JSON string holding one. A user_id of any other
// shape answers nil.
func metadataUserIDMembers(member json.RawMessage) map[string]json.RawMessage {
	encoded := member
	if kitutil.GetJsonType(member) == "string" {
		encoded = []byte(jsonString(member))
	}
	var nested map[string]json.RawMessage
	if common.Unmarshal(encoded, &nested) != nil {
		return nil
	}
	return nested
}

func clientMetadataIdentity(raw json.RawMessage) string {
	var members map[string]json.RawMessage
	if len(raw) == 0 || common.Unmarshal(raw, &members) != nil {
		return ""
	}
	return firstNonEmptyString(
		strings.TrimSpace(jsonString(members["session_id"])),
		strings.TrimSpace(jsonString(members["thread_id"])),
	)
}

func conversationHints(members map[string]json.RawMessage) (firstUserText, lastUserText string, lastIsToolResult bool, messageCount int) {
	if messages, ok := members["messages"]; ok && kitutil.GetJsonType(messages) == "array" {
		var items []json.RawMessage
		if common.Unmarshal(messages, &items) == nil {
			first, last := userTexts(items)
			return first, last, lastItemIsToolResult(items), len(items)
		}
	}
	input, ok := members["input"]
	if !ok {
		return "", "", false, 0
	}
	if kitutil.GetJsonType(input) == "string" {
		text := jsonString(input)
		return text, text, false, 1
	}
	var items []json.RawMessage
	if kitutil.GetJsonType(input) == "array" && common.Unmarshal(input, &items) == nil {
		first, last := userTexts(items)
		return first, last, lastItemIsToolResult(items), len(items)
	}
	return "", "", false, 0
}

func userTexts(items []json.RawMessage) (firstUserText, lastUserText string) {
	for _, item := range items {
		var members map[string]json.RawMessage
		if common.Unmarshal(item, &members) != nil {
			continue
		}
		if jsonString(members["role"]) != "user" {
			continue
		}
		text := messageText(members["content"])
		if text == "" {
			continue
		}
		if firstUserText == "" {
			firstUserText = text
		}
		lastUserText = text
	}
	return firstUserText, lastUserText
}

func messageText(content json.RawMessage) string {
	switch kitutil.GetJsonType(content) {
	case "string":
		return jsonString(content)
	case "array":
		var parts []json.RawMessage
		if common.Unmarshal(content, &parts) != nil {
			return ""
		}
		var builder strings.Builder
		for _, part := range parts {
			var members map[string]json.RawMessage
			if common.Unmarshal(part, &members) != nil {
				continue
			}
			switch jsonString(members["type"]) {
			case "text", "input_text":
				builder.WriteString(jsonString(members["text"]))
			}
		}
		return builder.String()
	default:
		return ""
	}
}

func lastItemIsToolResult(items []json.RawMessage) bool {
	if len(items) == 0 {
		return false
	}
	var members map[string]json.RawMessage
	if common.Unmarshal(items[len(items)-1], &members) != nil {
		return false
	}
	if jsonString(members["role"]) == "tool" {
		return true
	}
	if strings.HasSuffix(jsonString(members["type"]), "_output") {
		return true
	}
	return contentHasToolResult(members["content"])
}

func contentHasToolResult(content json.RawMessage) bool {
	var parts []json.RawMessage
	if common.Unmarshal(content, &parts) != nil {
		return false
	}
	for _, part := range parts {
		var members map[string]json.RawMessage
		if common.Unmarshal(part, &members) != nil {
			continue
		}
		if jsonString(members["type"]) == "tool_result" {
			return true
		}
	}
	return false
}

func requestUserTexts(messages []dto.Message) (firstUserText, lastUserText string) {
	for _, message := range messages {
		if message.Role != "user" {
			continue
		}
		text := messageTextFromValue(message.Content)
		if text == "" {
			continue
		}
		if firstUserText == "" {
			firstUserText = text
		}
		lastUserText = text
	}
	return firstUserText, lastUserText
}

func messageTextFromValue(content any) string {
	if text, ok := content.(string); ok {
		return text
	}
	encoded, err := common.Marshal(content)
	if err != nil {
		return ""
	}
	return messageText(encoded)
}

func lastRequestMessageIsToolResult(messages []dto.Message) bool {
	if len(messages) == 0 {
		return false
	}
	return messages[len(messages)-1].Role == "tool"
}
