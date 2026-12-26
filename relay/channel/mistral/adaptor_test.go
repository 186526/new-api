package mistral

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// A pass-through Responses request never reaches ConvertOpenAIResponsesRequest:
// PrepareResponsesRequest returns the stored body first, and the relay has
// already addressed it to /v1/responses. DoResponse must read that answer with
// the Responses readers, or a stream is consumed and written nowhere and a
// non-stream answer is billed with no completion tokens.
func TestDoResponseForwardsAPassThroughResponsesStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 5
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	upstreamEvents := "" +
		"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"model\":\"mistral-large-latest\",\"status\":\"in_progress\"}}\n\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"model\":\"mistral-large-latest\",\"status\":\"completed\",\"usage\":{\"input_tokens\":7,\"output_tokens\":5,\"total_tokens\":12}}}\n\n"

	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses,
		IsStream:    true,
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "mistral-large-latest"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(upstreamEvents)),
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
	}

	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
	if apiErr != nil {
		t.Fatalf("DoResponse() error: %v", apiErr)
	}
	if !strings.Contains(recorder.Body.String(), "response.output_text.delta") {
		t.Errorf("client body = %q, want the upstream events written through", recorder.Body.String())
	}
	collected, ok := usage.(*dto.Usage)
	if !ok {
		t.Fatalf("usage has type %T, want *dto.Usage", usage)
	}
	if collected.PromptTokens != 7 || collected.CompletionTokens != 5 || collected.TotalTokens != 12 {
		t.Errorf("usage = %+v, want the upstream usage 7/5/12", collected)
	}
	if info.StreamStatus == nil || info.StreamStatus.HasErrors() {
		t.Errorf("stream status = %v, want a stream the Responses reader consumed without an error", info.StreamStatus)
	}
}

func TestDoResponseForwardsAPassThroughResponsesAnswer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	upstream := `{"id":"resp_1","object":"response","status":"completed","model":"mistral-large-latest","output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":7,"output_tokens":5,"total_tokens":12}}`
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "mistral-large-latest"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(upstream)),
		Header:     http.Header{"Content-Type": {"application/json"}},
	}

	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
	if apiErr != nil {
		t.Fatalf("DoResponse() error: %v", apiErr)
	}
	if body := recorder.Body.String(); body != upstream {
		t.Errorf("client body = %s, want the upstream response forwarded", body)
	}
	collected, ok := usage.(*dto.Usage)
	if !ok {
		t.Fatalf("usage has type %T, want *dto.Usage", usage)
	}
	if collected.CompletionTokens != 5 {
		t.Errorf("CompletionTokens = %d, want the upstream 5 rather than the chat reader's 0", collected.CompletionTokens)
	}
	if collected.PromptTokens != 7 || collected.TotalTokens != 12 {
		t.Errorf("usage = %+v, want the upstream usage 7/5/12", collected)
	}
}

// Mistral channels serve chat completions only: the Responses protocol is
// refused before any body is built, so a client asking for it gets a 400 it
// should not retry on another Mistral channel.
func TestConvertOpenAIResponsesRequestRefusesTheProtocol(t *testing.T) {
	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeMistral},
	}, dto.OpenAIResponsesRequest{
		Model: "mistral-large-latest",
		Input: json.RawMessage(`[{"role":"user","content":[{"type":"input_text","text":"hello"}]}]`),
	})

	if converted != nil {
		t.Errorf("converted request = %v, want nil for a refused protocol", converted)
	}
	var apiErr *types.NewAPIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v (%T), want *types.NewAPIError", err, err)
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, http.StatusBadRequest)
	}
	if code := apiErr.GetErrorCode(); code != types.ErrorCodeInvalidRequest {
		t.Errorf("ErrorCode = %q, want %q", code, types.ErrorCodeInvalidRequest)
	}
	if !types.IsSkipRetryError(apiErr) {
		t.Error("SkipRetry = false, want true: no Mistral channel serves the Responses protocol")
	}
}

// The chat body this channel sends must carry no web_search_options: Mistral
// does not declare the member and answers 422 to the whole request. A bridged
// Responses request reaches the encoder with the chat target set, so that is
// the case the channel answers first; every other target keeps the default.
func TestInitOmitsHostedWebSearchOnTheChatBody(t *testing.T) {
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeMistral},
	}
	(&Adaptor{}).Init(info)
	encoder := info.ConvOptions().WebSearch
	if encoder == nil {
		t.Fatal("Init registered no web-search encoder, so web_search_options reaches Mistral")
	}

	chat := &dto.GeneralOpenAIRequest{Model: "mistral-large-latest"}
	encoding, err := encoder(convmeta.WebSearchCall{Chat: chat, Target: types.RelayFormatOpenAI})
	if err != nil {
		t.Fatalf("encoder error = %v, want the omission to be an ordinary answer", err)
	}
	if encoding == nil || !encoding.Omitted {
		t.Fatalf("encoding = %+v, want Omitted so no web_search_options is written", encoding)
	}

	// A target that is not the chat body keeps relaykit's own encoding.
	other, err := encoder(convmeta.WebSearchCall{Responses: &dto.OpenAIResponsesRequest{}, Target: types.RelayFormatOpenAIResponses})
	if err != nil || other != nil {
		t.Errorf("encoding for a Responses target = %+v, %v; want nil, nil", other, err)
	}
}

func TestSetupRequestHeaderPreservesTheDeclaredClient(t *testing.T) {
	for _, ua := range []string{"", "third-party/1.0", constant.MistralVibeUserAgent, "mistral-client-python/Mistral-Vibe/3.2.8"} {
		header := setupHeaderWithRequest(t, "mstrl_test_key_123", nil, map[string]string{"User-Agent": ua})
		if got := header.Get("User-Agent"); got != ua {
			t.Errorf("User-Agent = %q, want %q", got, ua)
		}
	}
	header := setupHeaderForAPIKey(t, "mstrl_test_key_123")
	if got, want := constant.MistralVibeVersion, "3.2.9"; got != want {
		t.Errorf("MistralVibeVersion = %q, want %q: the supported release", got, want)
	}
	if got := header.Get("Authorization"); got != "Bearer mstrl_test_key_123" {
		t.Errorf("Authorization = %q, want the bearer key", got)
	}
}

// The model list drives the /v1/models answer and the model selector of the
// channel form, so it is checked through the adaptor rather than the variable.
func TestGetModelListMatchesTheMistralCatalogue(t *testing.T) {
	listed := (&Adaptor{}).GetModelList()

	required := []string{"mistral-small-latest", "mistral-medium-latest", "mistral-large-latest", "mistral-large-4-0", "mistral-embed"}
	for _, name := range required {
		if !slices.Contains(listed, name) {
			t.Errorf("GetModelList() = %v, missing %q", listed, name)
		}
	}
	for _, retired := range []string{"open-mistral-7b", "open-mixtral-8x7b"} {
		if slices.Contains(listed, retired) {
			t.Errorf("GetModelList() = %v, still lists %q, retired on 2025-03-30", listed, retired)
		}
	}
	if len(listed) != len(required) {
		t.Errorf("GetModelList() = %v, want exactly the five catalogue entries %v", listed, required)
	}
}

// Vibe 3.2.9 starts on mistral-large-4-0, so a channel that copies the Vibe
// request picture must be able to name that model.
func TestModelListCarriesTheVibeDefaultModel(t *testing.T) {
	if !slices.Contains((&Adaptor{}).GetModelList(), "mistral-large-4-0") {
		t.Error("GetModelList() lacks mistral-large-4-0, the model Vibe 3.2.9 starts on")
	}
}

func TestSetupRequestHeaderForwardsClientAffinity(t *testing.T) {
	header := setupHeaderWithRequest(t, "mstrl_test_key_123", nil, map[string]string{"x-affinity": "root-session"})
	if got := header.Get("x-affinity"); got != "root-session" {
		t.Errorf("x-affinity = %q, want the client's root id", got)
	}
}

func TestSetupRequestHeaderDerivesAffinityFromCodexSession(t *testing.T) {
	header := setupHeaderWithRequest(t, "mstrl_test_key_123", nil, map[string]string{"Session_id": "codex-session"})
	if got := header.Get("x-affinity"); got != "codex-session" {
		t.Errorf("x-affinity = %q, want the Codex session id", got)
	}
}

func TestSetupRequestHeaderKeepsAffinityStableForOneCaller(t *testing.T) {
	info := &relaycommon.RelayInfo{TokenId: 42, ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "mstrl_test_key_123"}}
	first := setupHeaderWithRequest(t, "mstrl_test_key_123", info, nil).Get("x-affinity")
	second := setupHeaderWithRequest(t, "mstrl_test_key_123", info, nil).Get("x-affinity")

	if !uuidShape.MatchString(first) {
		t.Errorf("x-affinity = %q, want a UUID-shaped id", first)
	}
	if first != second {
		t.Errorf("x-affinity changed between calls: %q vs %q", first, second)
	}
}

func setupHeaderWithRequest(t *testing.T, apiKey string, info *relaycommon.RelayInfo, headers map[string]string) http.Header {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	for name, value := range headers {
		c.Request.Header.Set(name, value)
	}
	if info == nil {
		info = &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: apiKey}}
	}
	header := http.Header{}
	if err := (&Adaptor{}).SetupRequestHeader(c, &header, info); err != nil {
		t.Fatalf("SetupRequestHeader() error: %v", err)
	}
	return header
}

func TestSetupRequestHeaderKeepsDefaultUserAgentForAPIKeys(t *testing.T) {
	header := setupHeaderForAPIKey(t, "regularMistralKey")
	if got := header.Get("User-Agent"); got != "" {
		t.Errorf("User-Agent = %q, want it unset for a non-plan key", got)
	}
}

func setupHeaderForAPIKey(t *testing.T, apiKey string) http.Header {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	header := http.Header{}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: apiKey}}
	if err := (&Adaptor{}).SetupRequestHeader(c, &header, info); err != nil {
		t.Fatalf("SetupRequestHeader() error: %v", err)
	}
	return header
}

// The channel test in controller/channel-test.go converts the request it built
// in memory over a context whose request carries no body. An empty stored body
// must not turn into "unexpected end of JSON input" here.
func TestConvertOpenAIRequestReadsTheParsedRequestWhenTheStoredBodyIsEmpty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "mstrl_test_key_123"}}
	request := &dto.GeneralOpenAIRequest{
		Model:    "deepseek-v4-1-flash-1017",
		Messages: []dto.Message{{Role: "user", Content: "hi"}},
	}

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(c, info, request)
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error = %v, want the converted parsed request", err)
	}

	body, ok := converted.([]byte)
	if !ok {
		t.Fatalf("ConvertOpenAIRequest() = %T, want []byte", converted)
	}
	var decoded map[string]json.RawMessage
	if err := common.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("unmarshal converted body %s: %v", body, err)
	}
	var model string
	if err := common.Unmarshal(decoded["model"], &model); err != nil {
		t.Fatalf("unmarshal converted model %s: %v", decoded["model"], err)
	}
	if model != "deepseek-v4-1-flash-1017" {
		t.Errorf("model = %q, want %q", model, "deepseek-v4-1-flash-1017")
	}
	if !strings.Contains(string(body), `"content":"hi"`) {
		t.Errorf("converted body = %s, want the parsed request's message", body)
	}
}

// A bridged request reaches this converter with the chat object the bridge
// converted, while the stored body still holds the client's Responses or Gemini
// document. Reading the stored body there leaves no messages array, which is the
// 400 convert_request_failed a /v1/responses request on a Mistral channel used
// to answer.
func TestConvertOpenAIRequestReadsTheConvertedRequestOnABridgedAttempt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	request := &dto.GeneralOpenAIRequest{
		Model:    "mistral-large-latest",
		Messages: []dto.Message{{Role: "user", Content: "ping"}},
	}
	for name, stored := range map[string]string{
		"responses document": `{"model":"mistral-large-latest","input":[{"role":"user","content":[{"type":"input_text","text":"ping"}]}]}`,
		"gemini document":    `{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			c := clientBodyForTest(t, stored)
			info := &relaycommon.RelayInfo{
				ChannelMeta:           &relaycommon.ChannelMeta{ApiKey: "mstrl_test_key_123"},
				ProtocolBridgeApplied: types.RelayFormatOpenAIResponses,
			}

			converted, err := (&Adaptor{}).ConvertOpenAIRequest(c, info, request)
			if err != nil {
				t.Fatalf("ConvertOpenAIRequest() error = %v, want the converted request object", err)
			}

			body, ok := converted.([]byte)
			if !ok {
				t.Fatalf("ConvertOpenAIRequest() = %T, want []byte", converted)
			}
			var decoded map[string]json.RawMessage
			if err := common.Unmarshal(body, &decoded); err != nil {
				t.Fatalf("unmarshal converted body %s: %v", body, err)
			}
			var messages []dto.Message
			if err := common.Unmarshal(decoded["messages"], &messages); err != nil {
				t.Fatalf("unmarshal messages %s: %v", decoded["messages"], err)
			}
			if len(messages) != 1 || messages[0].Role != "user" {
				t.Errorf("messages = %+v, want the converted request's single user turn", messages)
			}
			if _, ok := decoded["input"]; ok {
				t.Errorf("converted body = %s, want the stored %s dropped", body, name)
			}
			if _, ok := decoded["contents"]; ok {
				t.Errorf("converted body = %s, want the stored %s dropped", body, name)
			}
		})
	}
}

// A chat request that did not go through the bridge keeps the stored body byte
// for byte. The upstream prompt cache is keyed on the request body, so the
// converted body must be the client's own bytes with only the members Mistral
// rejects rewritten; the expected body here is built by the pre-existing
// requestOpenAI2Mistral path the unbridged branch has to keep using.
func TestConvertOpenAIRequestKeepsTheStoredBodyOnAnUnbridgedChatRequest(t *testing.T) {
	stored := `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"temperature":0.25,"prompt_cache_key":"a1b2c3"}`
	request := &dto.GeneralOpenAIRequest{
		Model:    "deepseek-v4-1-flash-1017",
		Messages: []dto.Message{{Role: "user", Content: "rebuilt"}},
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ApiKey:         "mstrl_test_key_123",
		ChannelSetting: dto.ChannelSettings{MistralBillingLedger: "api"},
	}}

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(clientBodyForTest(t, stored), info, request)
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error = %v", err)
	}
	body, ok := converted.([]byte)
	if !ok {
		t.Fatalf("ConvertOpenAIRequest() = %T, want []byte", converted)
	}

	want, err := requestOpenAI2Mistral(clientBodyForTest(t, stored), attributedRequestForTest(t, request), requestBodyLedger(info))
	if err != nil {
		t.Fatalf("build the expected unbridged body: %v", err)
	}
	if !bytes.Equal(body, want) {
		t.Errorf("converted body = %s, want the unbridged conversion %s", body, want)
	}
	for _, member := range []string{`"prompt_cache_key":"a1b2c3"`, `"temperature":0.25`, `"content":"hi"`} {
		if !strings.Contains(string(body), member) {
			t.Errorf("converted body = %s, want the client's %s kept", body, member)
		}
	}
}

// attributedRequestForTest runs the attribution the adaptor runs before the
// body is built, so the expected body matches what ConvertOpenAIRequest builds.
func attributedRequestForTest(t *testing.T, request *dto.GeneralOpenAIRequest) *dto.GeneralOpenAIRequest {
	t.Helper()
	attributed, err := attributedRequest(nil, request, nil, bodyLedgerAPI)
	if err != nil {
		t.Fatalf("attribute the request: %v", err)
	}
	return attributed
}
