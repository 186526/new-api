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
	CallType  string // main_call / secondary_call
}

// vibeRequestHints is everything the client request says about its session,
// read once from the stored body and the request headers.
type vibeRequestHints struct {
	affinityHeader          string
	metadataSessionID       string
	codexSessionID          string
	clientMetadataSessionID string
	promptCacheKey          string
	legacySessionHeader     string
	userIdentity            string
	firstUserText           string
	lastUserText            string
	lastIsToolResult        bool
	messageCount            int
}

const (
	mistralVibeCallTypeMain  = "main_call"
	mistralVibeCallTypeSub   = "secondary_call"
	mistralVibeAgentEntry    = "cli"
	mistralVibeClientName    = "vibe_client"
	mistralVibeTerminal      = "unknown"
	mistralVibeHostKindLocal = "local"
)

// resolveVibeRequestIdentity reads the session identity of a request from the
// client headers and the stored body. It never invents a random value: without
// a stable source it answers the zero identity and the request carries none.
// The caller identity of the relay token or user is the last resort, so a
// client that sends only the current turn still keeps one cache route.
func resolveVibeRequestIdentity(c *gin.Context, request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) vibeRequestIdentity {
	if c == nil || info == nil || info.IsChannelTest {
		return vibeRequestIdentity{}
	}
	hints := collectVibeRequestHints(c, request)
	identity := vibeRequestIdentity{
		CallType: inferredCallType(hints.lastIsToolResult),
	}
	caller := callerIdentity(info)
	explicit, affinitySource := explicitVibeIdentity(hints)

	identity.Affinity = explicit
	if identity.Affinity == "" && caller != "" {
		if info.ChannelSetting.UsesSessionAffinity() && conversationHasHistory(hints) && hints.firstUserText != "" {
			identity.Affinity = deterministicUUID("newapi-affinity", caller, hints.firstUserText)
			affinitySource = "conversation_fallback"
		} else {
			identity.Affinity = deterministicUUID("newapi-affinity", caller, "")
			affinitySource = "token_fallback"
		}
	}
	if affinitySource != "" {
		info.MistralAffinitySource = affinitySource
	}

	switch {
	case hints.metadataSessionID != "":
		// A Vibe fork keeps the root session id in x-affinity and the child id
		// here; both values are preserved.
		identity.SessionID = hints.metadataSessionID
	case explicit != "":
		identity.SessionID = explicit
	case identity.Affinity != "":
		// A synthesized identity describes one conversation, so the metadata
		// session id and the cache route name the same value.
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
		"terminal_emulator":      mistralVibeTerminal,
	}
	if version := hostOSVersion(); version != "" {
		metadata["os_version"] = version
	}
	if identity.SessionID != "" {
		metadata["session_id"] = identity.SessionID
	}
	if identity.MessageID != "" {
		metadata["message_id"] = identity.MessageID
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

// conversationHasHistory reports whether the request carries more than the
// current turn. Only a conversation with history has a stable first user
// message to derive a session route from.
func conversationHasHistory(hints vibeRequestHints) bool {
	return hints.messageCount > 1
}

func inferredCallType(lastIsToolResult bool) string {
	if lastIsToolResult {
		return mistralVibeCallTypeSub
	}
	return mistralVibeCallTypeMain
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
		hints.legacySessionHeader = strings.TrimSpace(c.GetHeader("X-Session-Id"))
	}

	if body := storedClientBody(c); len(body) > 0 {
		var members map[string]json.RawMessage
		if err := common.Unmarshal(body, &members); err == nil {
			hints.metadataSessionID, hints.userIdentity = metadataIdentity(members["metadata"])
			hints.clientMetadataSessionID = clientMetadataIdentity(members["client_metadata"])
			hints.promptCacheKey = strings.TrimSpace(jsonString(members["prompt_cache_key"]))
			if hints.userIdentity == "" {
				hints.userIdentity = strings.TrimSpace(jsonString(members["user"]))
			}
			hints.firstUserText, hints.lastUserText, hints.lastIsToolResult, hints.messageCount = conversationHints(members)
		}
	}

	if request != nil {
		if sessionID, userID := metadataIdentity(request.Metadata); sessionID != "" || userID != "" {
			hints.metadataSessionID = firstNonEmptyString(hints.metadataSessionID, sessionID)
			hints.userIdentity = firstNonEmptyString(hints.userIdentity, userID)
		}
		hints.promptCacheKey = firstNonEmptyString(hints.promptCacheKey, strings.TrimSpace(request.PromptCacheKey))
		hints.userIdentity = firstNonEmptyString(hints.userIdentity, strings.TrimSpace(jsonString(request.User)))
		if hints.messageCount == 0 {
			hints.messageCount = len(request.Messages)
		}
		if hints.firstUserText == "" && hints.lastUserText == "" {
			hints.firstUserText, hints.lastUserText = requestUserTexts(request.Messages)
			hints.lastIsToolResult = lastRequestMessageIsToolResult(request.Messages)
		}
	}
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

func metadataIdentity(raw json.RawMessage) (sessionID, userID string) {
	var members map[string]json.RawMessage
	if len(raw) == 0 || common.Unmarshal(raw, &members) != nil {
		return "", ""
	}
	return strings.TrimSpace(jsonString(members["session_id"])), strings.TrimSpace(jsonString(members["user_id"]))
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
