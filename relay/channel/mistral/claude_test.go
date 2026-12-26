package mistral

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// claudeContextForTest is the context a /v1/messages request arrives on.
func claudeContextForTest(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	return c
}

// claudeRelayInfoForTest describes a Mistral channel reached through
// /v1/messages, with the client's path kept the way the relay records it.
func claudeRelayInfoForTest(apiKey string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatClaude,
		RequestURLPath:  "/v1/messages",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeMistral, ChannelBaseUrl: "https://api.mistral.ai", ApiKey: apiKey},
		OriginModelName: "mistral-large-latest",
	}
}

func claudeBodyForTest(t *testing.T, request *dto.ClaudeRequest, info *relaycommon.RelayInfo) []byte {
	t.Helper()
	converted, err := (&Adaptor{}).ConvertClaudeRequest(claudeContextForTest(t), info, request)
	if err != nil {
		t.Fatalf("ConvertClaudeRequest() error: %v", err)
	}
	body, ok := converted.([]byte)
	if !ok {
		t.Fatalf("ConvertClaudeRequest() = %T, want the chat body", converted)
	}
	return body
}

func claudeRequestForTest(t *testing.T, body string) *dto.ClaudeRequest {
	t.Helper()
	var request dto.ClaudeRequest
	if err := common.UnmarshalJsonStr(body, &request); err != nil {
		t.Fatalf("build Claude request %s: %v", body, err)
	}
	return &request
}

var claudeChatMembers = map[string]bool{
	"model":       true,
	"messages":    true,
	"max_tokens":  true,
	"stream":      true,
	"tools":       true,
	"tool_choice": true,
	"metadata":    true,
	"temperature": true,
	"top_p":       true,
	"stop":        true,
}

// A Claude request must leave the adaptor as the chat body Mistral accepts, not
// as the Claude document it arrived in.
func TestConvertClaudeRequestProducesAChatBody(t *testing.T) {
	body := claudeBodyForTest(t, claudeRequestForTest(t, `{
		"model":"mistral-large-latest",
		"max_tokens":64,
		"system":"be brief",
		"messages":[{"role":"user","content":"hello"}]
	}`), claudeRelayInfoForTest("mstrl_plan_key"))

	var members map[string]json.RawMessage
	if err := common.Unmarshal(body, &members); err != nil {
		t.Fatalf("converted body %s is not a JSON object: %v", body, err)
	}
	for name := range members {
		if !claudeChatMembers[name] {
			t.Errorf("converted body carries %q, which the chat format does not define: %s", name, body)
		}
	}
	if _, ok := members["system"]; ok {
		t.Errorf("converted body still carries the Claude system member: %s", body)
	}

	var messages []map[string]json.RawMessage
	if err := common.Unmarshal(members["messages"], &messages); err != nil {
		t.Fatalf("converted messages %s: %v", members["messages"], err)
	}
	wantRoles := []string{"system", "user"}
	if len(messages) != len(wantRoles) {
		t.Fatalf("got %d messages, want %d: %s", len(messages), len(wantRoles), members["messages"])
	}
	for i, want := range wantRoles {
		if got := jsonString(messages[i]["role"]); got != want {
			t.Errorf("message %d role = %q, want %q", i, got, want)
		}
	}
	if got := jsonString(messages[0]["content"]); got != "be brief" {
		t.Errorf("system content = %q, want %q", got, "be brief")
	}
	if got := jsonString(messages[1]["content"]); got != "hello" {
		t.Errorf("user content = %q, want %q", got, "hello")
	}
	if got := string(members["max_tokens"]); got != "64" {
		t.Errorf("max_tokens = %s, want 64", got)
	}
}

func TestConvertClaudeRequestKeepsClientProfileFieldsOnly(t *testing.T) {
	raw := `{"model":"mistral-large-latest","max_tokens":64,
    "metadata":{"session_id":"child","parent_session_id":"parent","message_id":"client",
    "os":"macos","arch":"arm64","os_version":"15","terminal_emulator":"custom-terminal",
    "agent_entrypoint":"desktop","call_type":"follow_up","user_plan":"Pro","version":"3.2.8",
    "client_version":"3.2.8","agent_version":"3.2.8","private":"omit"},
    "messages":[{"role":"user","content":"hello"}]}`
	for _, key := range []string{"plainMistralKey", "mstrl_plan_key"} {
		ctx := profileContextForTest(t, raw)
		ctx.Request.Header.Set("X-Message-Id", "header")
		wire, err := (&Adaptor{}).ConvertClaudeRequest(ctx, claudeRelayInfoForTest(key), claudeRequestForTest(t, raw))
		if err != nil {
			t.Fatal(err)
		}
		metadata := requestMetadata(t, wire)
		for field, want := range map[string]string{
			"session_id": "child", "parent_session_id": "parent", "message_id": "client",
			"os": "macos", "arch": "arm64", "os_version": "15", "terminal_emulator": "custom-terminal",
			"agent_entrypoint": "desktop", "call_type": "follow_up", "user_plan": "Pro", "version": "3.2.8",
			"client_version": "3.2.8", "agent_version": "3.2.8", "call_source": "vibe_code",
		} {
			if metadata[field] != want {
				t.Errorf("%s = %v, want %q", field, metadata[field], want)
			}
		}
		if _, exists := metadata["private"]; exists {
			t.Error("unrelated Claude metadata reached upstream")
		}
	}
}

func TestClaudeClientFieldsSurviveWithoutBodyStorage(t *testing.T) {
	raw := `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hello"}],"metadata":{"os":"macos","message_id":"explicit","terminal_emulator":"custom","private":"omit"}}`
	ctx := claudeContextForTest(t)
	ctx.Request.Header.Set("User-Agent", constant.MistralVibeUserAgent)
	result, err := (&Adaptor{}).ConvertClaudeRequest(ctx, claudeRelayInfoForTest("plainMistralKey"), claudeRequestForTest(t, raw))
	if err != nil {
		t.Fatal(err)
	}
	metadata := requestMetadata(t, result)
	if metadata["os"] != "macos" || metadata["message_id"] != "explicit" || metadata["terminal_emulator"] != "custom" || metadata["private"] != nil {
		t.Errorf("unexpected client metadata: %v", metadata)
	}
}

func TestConvertClaudeRequestDoesNotLabelThirdPartyClientsAsVibe(t *testing.T) {
	for _, key := range []string{"plainMistralKey", "mstrl_plan_key"} {
		body := claudeBodyForTest(t, claudeRequestForTest(t, `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`), claudeRelayInfoForTest(key))
		if _, exists := bodyMembers(t, body)["metadata"]; exists {
			t.Errorf("unexpected metadata: %s", body)
		}
	}
}

// The channel setting turns the tag off, so the request stays on the API
// allowance.
func TestConvertClaudeRequestSkipsAttributionWhenTheChannelDisablesIt(t *testing.T) {
	off := false
	info := claudeRelayInfoForTest("mstrl_plan_key")
	info.ChannelSetting.MistralVibeAttribution = &off

	body := claudeBodyForTest(t, claudeRequestForTest(t, `{
		"model":"mistral-large-latest",
		"max_tokens":64,
		"messages":[{"role":"user","content":"hello"}]
	}`), info)

	if strings.Contains(string(body), `"metadata"`) {
		t.Errorf("converted body = %s, want no metadata for a channel that keeps the API allowance", body)
	}
}

// A relay info without a channel meta has no key to read, so the request is
// converted and left untagged.
func TestConvertClaudeRequestWithoutChannelMetaConvertsUntagged(t *testing.T) {
	request := claudeRequestForTest(t, `{
		"model":"mistral-large-latest",
		"max_tokens":64,
		"messages":[{"role":"user","content":"hello"}]
	}`)

	converted, err := (&Adaptor{}).ConvertClaudeRequest(claudeContextForTest(t), &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude}, request)
	if err != nil {
		t.Fatalf("ConvertClaudeRequest() error: %v", err)
	}
	if strings.Contains(string(converted.([]byte)), `"metadata"`) {
		t.Errorf("converted body = %s, want no metadata without a channel meta", converted)
	}
}

// Claude Code may declare its session only in a header. The chat body has to
// carry that id as prompt_cache_key, or Mistral keys the prompt cache by
// nothing the gateway controls and every turn of the conversation misses.
func TestConvertClaudeRequestBackfillsPromptCacheKeyFromTheSessionHeader(t *testing.T) {
	c := claudeContextForTest(t)
	c.Request.Header.Set("X-Claude-Code-Session-Id", "header-session")
	converted, err := (&Adaptor{}).ConvertClaudeRequest(c, claudeRelayInfoForTest("mstrl_plan_key"), claudeRequestForTest(t, `{
		"model":"mistral-large-latest",
		"max_tokens":64,
		"messages":[{"role":"user","content":"hello"}]
	}`))
	if err != nil {
		t.Fatalf("ConvertClaudeRequest() error: %v", err)
	}
	var body map[string]json.RawMessage
	if err := common.Unmarshal(converted.([]byte), &body); err != nil {
		t.Fatalf("read the chat body: %v", err)
	}
	if got := string(body["prompt_cache_key"]); got != `"header-session"` {
		t.Errorf("prompt_cache_key = %s, want the declared session %q", got, "header-session")
	}
}

// A request that declares no session must not receive the caller-derived
// fallback id as its cache key: every conversation of the token would share one
// key, which is the opposite of what the fallback is for.
func TestConvertClaudeRequestNeverBackfillsTheTokenFallback(t *testing.T) {
	info := claudeRelayInfoForTest("mstrl_plan_key")
	info.TokenId = 42
	converted, err := (&Adaptor{}).ConvertClaudeRequest(claudeContextForTest(t), info, claudeRequestForTest(t, `{
		"model":"mistral-large-latest",
		"max_tokens":64,
		"messages":[{"role":"user","content":"hello"}]
	}`))
	if err != nil {
		t.Fatalf("ConvertClaudeRequest() error: %v", err)
	}
	var body map[string]json.RawMessage
	if err := common.Unmarshal(converted.([]byte), &body); err != nil {
		t.Fatalf("read the chat body: %v", err)
	}
	if value, present := body["prompt_cache_key"]; present {
		t.Errorf("prompt_cache_key = %s, want none without a declared session", value)
	}
	if info.MistralAffinitySource != "token_fallback" {
		t.Errorf("MistralAffinitySource = %q, want the token fallback", info.MistralAffinitySource)
	}
	if info.MistralAffinity == "" {
		t.Error("MistralAffinity = empty, want the fallback route the header carries")
	}
}

// A token-affinity channel keys the cache route on the caller, so a declared
// session id must not become the cache key.
func TestConvertClaudeRequestLeavesPromptCacheKeyEmptyInTokenMode(t *testing.T) {
	c := claudeContextForTest(t)
	c.Request.Header.Set("X-Claude-Code-Session-Id", "header-session")
	info := claudeRelayInfoForTest("mstrl_plan_key")
	info.ChannelSetting.MistralAffinityMode = dto.MistralAffinityToken
	converted, err := (&Adaptor{}).ConvertClaudeRequest(c, info, claudeRequestForTest(t, `{
		"model":"mistral-large-latest",
		"max_tokens":64,
		"messages":[{"role":"user","content":"hello"}]
	}`))
	if err != nil {
		t.Fatalf("ConvertClaudeRequest() error: %v", err)
	}
	var body map[string]json.RawMessage
	if err := common.Unmarshal(converted.([]byte), &body); err != nil {
		t.Fatalf("read the chat body: %v", err)
	}
	if _, present := body["prompt_cache_key"]; present {
		t.Errorf("prompt_cache_key = %s, want none in token mode", body["prompt_cache_key"])
	}
}

// A client tool call id must read back as the nine alphanumerics Mistral
// accepts, in the call and in the result that answers it.
func TestConvertClaudeRequestRewritesToolCallIds(t *testing.T) {
	body := claudeBodyForTest(t, claudeRequestForTest(t, `{
		"model":"mistral-large-latest",
		"max_tokens":64,
		"messages":[
			{"role":"user","content":"list files"},
			{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01A09q90qw90lq917835lq9","name":"bash","input":{"cmd":"ls"}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01A09q90qw90lq917835lq9","content":[{"type":"text","text":"a.go"}]}]}
		],
		"tools":[{"name":"bash","description":"run a command","input_schema":{"type":"object"}}]
	}`), claudeRelayInfoForTest("plainMistralKey"))

	var members map[string]json.RawMessage
	if err := common.Unmarshal(body, &members); err != nil {
		t.Fatalf("converted body %s: %v", body, err)
	}
	var messages []map[string]json.RawMessage
	if err := common.Unmarshal(members["messages"], &messages); err != nil {
		t.Fatalf("converted messages %s: %v", members["messages"], err)
	}
	var calls []map[string]json.RawMessage
	if err := common.Unmarshal(messages[1]["tool_calls"], &calls); err != nil {
		t.Fatalf("converted tool calls %s: %v", messages[1]["tool_calls"], err)
	}
	callId := jsonString(calls[0]["id"])
	if !regexp.MustCompile(`^[a-zA-Z0-9]{9}$`).MatchString(callId) {
		t.Errorf("tool call id = %q, want nine alphanumerics", callId)
	}
	if got := jsonString(messages[2]["tool_call_id"]); got != callId {
		t.Errorf("tool_call_id = %q, want the rewritten tool call id %q", got, callId)
	}
	if got := jsonString(messages[2]["content"]); got != "a.go" {
		t.Errorf("tool result content = %q, want %q", got, "a.go")
	}
}

// The stored body of a /v1/messages request is the Claude document the client
// sent. The conversion must be built from the parsed request instead, or the
// Claude document would be forwarded to Mistral as it stands.
func TestConvertClaudeRequestReadsTheParsedRequestNotTheStoredBody(t *testing.T) {
	c := clientBodyForTest(t, `{"model":"mistral-large-latest","max_tokens":64,"messages":[{"role":"user","content":"from the stored Claude body"}]}`)
	info := claudeRelayInfoForTest("plainMistralKey")
	request := claudeRequestForTest(t, `{"model":"mistral-large-latest","max_tokens":64,"messages":[{"role":"user","content":"from the parsed request"}]}`)

	converted, err := (&Adaptor{}).ConvertClaudeRequest(c, info, request)
	if err != nil {
		t.Fatalf("ConvertClaudeRequest() error: %v", err)
	}
	body := converted.([]byte)
	if !strings.Contains(string(body), "from the parsed request") {
		t.Errorf("converted body = %s, want the parsed request's message", body)
	}
	if strings.Contains(string(body), "from the stored Claude body") {
		t.Errorf("converted body = %s, want nothing from the stored Claude body", body)
	}
}

func TestConvertClaudeRequestRefusesANilRequest(t *testing.T) {
	converted, err := (&Adaptor{}).ConvertClaudeRequest(claudeContextForTest(t), claudeRelayInfoForTest("plainMistralKey"), nil)

	if err == nil {
		t.Fatalf("ConvertClaudeRequest(nil) error = nil, want a refusal")
	}
	if converted != nil {
		t.Errorf("ConvertClaudeRequest(nil) = %v, want nil", converted)
	}
	apiError, ok := err.(*types.NewAPIError)
	if !ok {
		t.Fatalf("ConvertClaudeRequest(nil) error type = %T, want *types.NewAPIError", err)
	}
	if !types.IsSkipRetryError(apiError) {
		t.Errorf("skip retry = false, want true: another attempt cannot build a body from a nil request")
	}
}

// A conversion the converter refuses is reported as an error rather than sent
// upstream as a half-built body.
func TestConvertClaudeRequestReportsAConversionFailure(t *testing.T) {
	converted, err := (&Adaptor{}).ConvertClaudeRequest(claudeContextForTest(t), claudeRelayInfoForTest("plainMistralKey"),
		claudeRequestForTest(t, `{"model":"mistral-large-latest","max_tokens":64,"messages":[{"role":"user","content":42}]}`))

	if err == nil {
		t.Fatalf("ConvertClaudeRequest() error = nil, want the converter's refusal")
	}
	if converted != nil {
		t.Errorf("ConvertClaudeRequest() = %v, want nil", converted)
	}
}

// A Claude request must reach Mistral's chat endpoint: /v1/messages is not one
// of the paths the upstream serves. The info is driven through the conversion
// first, so it carries the conversion chain the relay has when it asks for the
// URL: ClaudeToOpenAIRequest records "openai" there, and the chat endpoint must
// still be returned on top of that state.
func TestGetRequestURLSendsAClaudeRequestToTheChatEndpoint(t *testing.T) {
	info := claudeRelayInfoForTest("plainMistralKey")
	claudeBodyForTest(t, claudeRequestForTest(t, `{
		"model":"mistral-large-latest",
		"max_tokens":64,
		"messages":[{"role":"user","content":"hello"}]
	}`), info)

	if final := info.GetFinalRequestRelayFormat(); final != types.RelayFormatOpenAI {
		t.Fatalf("final request format after the conversion = %q, want %q", final, types.RelayFormatOpenAI)
	}

	url, err := (&Adaptor{}).GetRequestURL(info)
	if err != nil {
		t.Fatalf("GetRequestURL() error: %v", err)
	}
	if want := "https://api.mistral.ai/v1/chat/completions"; url != want {
		t.Errorf("GetRequestURL() = %q, want %q", url, want)
	}
	if strings.HasSuffix(url, "/v1/messages") {
		t.Errorf("GetRequestURL() = %q, want the chat endpoint rather than the client's path", url)
	}
}

// The relay upgrades a Claude request to the Responses protocol when the
// Chat→Responses policy names the channel: relay/claude_handler.go hands it to
// textRequestViaResponses, and relay/chat_completions_via_responses.go points
// the attempt at /v1/responses. RelayFormat stays "claude" throughout, so the
// URL must follow the body's format rather than RelayFormat, or a Responses
// body would be addressed to the chat endpoint.
func TestGetRequestURLKeepsTheResponsesEndpointAfterTheUpgrade(t *testing.T) {
	info := claudeRelayInfoForTest("plainMistralKey")
	request := claudeRequestForTest(t, `{
		"model":"mistral-large-latest",
		"max_tokens":64,
		"messages":[{"role":"user","content":"hello"}]
	}`)

	if _, err := service.ConvertRequest(nil, info, types.RelayFormatOpenAIResponses, request); err != nil {
		t.Fatalf("convert to a Responses request: %v", err)
	}
	info.RelayMode = relayconstant.RelayModeResponses
	info.RequestURLPath = "/v1/responses"

	if got := info.RelayFormat; got != types.RelayFormatClaude {
		t.Fatalf("RelayFormat after the upgrade = %q, want it to stay %q", got, types.RelayFormatClaude)
	}
	url, err := (&Adaptor{}).GetRequestURL(info)
	if err != nil {
		t.Fatalf("GetRequestURL() error: %v", err)
	}
	if want := "https://api.mistral.ai/v1/responses"; url != want {
		t.Errorf("GetRequestURL() = %q, want %q: the body is a Responses request", url, want)
	}
}

func TestGetRequestURLKeepsTheClientPathForChatRequests(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayFormat:    types.RelayFormatOpenAI,
		RequestURLPath: "/v1/chat/completions",
		ChannelMeta:    &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeMistral, ChannelBaseUrl: "https://api.mistral.ai"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)
	if err != nil {
		t.Fatalf("GetRequestURL() error: %v", err)
	}
	if want := "https://api.mistral.ai/v1/chat/completions"; url != want {
		t.Errorf("GetRequestURL() = %q, want %q", url, want)
	}
}

func TestGetRequestURLKeepsTheClientPathForResponsesRequests(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayFormat:    types.RelayFormatOpenAIResponses,
		RequestURLPath: "/v1/responses",
		ChannelMeta:    &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeMistral, ChannelBaseUrl: "https://api.mistral.ai"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)
	if err != nil {
		t.Fatalf("GetRequestURL() error: %v", err)
	}
	if want := "https://api.mistral.ai/v1/responses"; url != want {
		t.Errorf("GetRequestURL() = %q, want %q", url, want)
	}
}

// The chat conversion may run on a request with no relay info attached, which
// the OpenAI channel test does. The attribution then has no key to read and
// leaves the request alone instead of panicking.
func TestConvertOpenAIRequestWithoutRelayInfoLeavesTheBodyUntagged(t *testing.T) {
	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, nil, &dto.GeneralOpenAIRequest{
		Model:    "deepseek-v4.1-flash",
		Messages: []dto.Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v", err)
	}
	if strings.Contains(string(converted.([]byte)), `"metadata"`) {
		t.Errorf("converted body = %s, want no metadata without relay info", converted)
	}
}
