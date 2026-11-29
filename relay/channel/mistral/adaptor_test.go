package mistral

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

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

func TestSetupRequestHeaderUsesVibeUserAgentForPlanKeys(t *testing.T) {
	header := setupHeaderForAPIKey(t, "mstrl_test_key_123")
	if got := header.Get("User-Agent"); got != mistralVibeUserAgent {
		t.Errorf("User-Agent = %q, want %q", got, mistralVibeUserAgent)
	}
	if got := header.Get("Authorization"); got != "Bearer mstrl_test_key_123" {
		t.Errorf("Authorization = %q, want the bearer key", got)
	}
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
