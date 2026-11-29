package cloudflare

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
)

// newCompletionsRelayInfo builds the relay state of one legacy completions
// request as the relay loop hands it to the adaptor.
func newCompletionsRelayInfo(isStream bool) *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeCompletions,
		IsStream:    isStream,
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl:    "https://api.cloudflare.com",
			ApiVersion:        "account-id",
			UpstreamModelName: "@cf/meta/llama-3.1-8b-instruct",
		},
	}
	info.SetEstimatePromptTokens(7)
	return info
}

func newCompletionsTestContext(t *testing.T) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
	return recorder, c
}

// TestCompletionsRequestGoesToTheRunEndpoint pins the upstream the legacy
// completions protocol has to reach: Workers AI exposes no OpenAI-compatible
// completions path, so the prompt is sent to /ai/run/<model>.
func TestCompletionsRequestGoesToTheRunEndpoint(t *testing.T) {
	requestURL, err := (&Adaptor{}).GetRequestURL(newCompletionsRelayInfo(false))
	if err != nil {
		t.Fatalf("GetRequestURL() error: %v", err)
	}
	want := "https://api.cloudflare.com/client/v4/accounts/account-id/ai/run/@cf/meta/llama-3.1-8b-instruct"
	if requestURL != want {
		t.Fatalf("GetRequestURL() = %q, want %q", requestURL, want)
	}
}

// TestCompletionsAnswersTheTextFromTheRunEnvelope covers the non-streaming
// answer. Before the completions branch existed DoResponse matched no case and
// returned without reading the body, so the client received an empty 200.
func TestCompletionsAnswersTheTextFromTheRunEnvelope(t *testing.T) {
	recorder, c := newCompletionsTestContext(t)
	info := newCompletionsRelayInfo(false)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"result":{"response":"A wooden spoon is carved from a block."},"success":true,"errors":[]}`)),
	}

	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
	if apiErr != nil {
		t.Fatalf("DoResponse() error: %v", apiErr)
	}
	parsed, ok := usage.(*dto.Usage)
	if !ok || parsed == nil {
		t.Fatalf("usage = %#v, want *dto.Usage", usage)
	}
	if parsed.PromptTokens != 7 {
		t.Errorf("prompt tokens = %d, want the 7 the relay estimated", parsed.PromptTokens)
	}

	var body CfTextCompletionResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body %q is not a completions object: %v", recorder.Body.String(), err)
	}
	if len(body.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(body.Choices))
	}
	if got := body.Choices[0].Text; got != "A wooden spoon is carved from a block." {
		t.Errorf("choice text = %q, want the upstream result.response", got)
	}
	if body.Choices[0].FinishReason == nil || *body.Choices[0].FinishReason != constant.FinishReasonStop {
		t.Errorf("finish_reason = %v, want %q", body.Choices[0].FinishReason, constant.FinishReasonStop)
	}
	if body.Object != "text_completion" {
		t.Errorf("object = %q, want text_completion", body.Object)
	}
	if body.Model != info.UpstreamModelName {
		t.Errorf("model = %q, want %q", body.Model, info.UpstreamModelName)
	}
	if body.Usage == nil || body.Usage.TotalTokens != parsed.TotalTokens {
		t.Errorf("usage = %v, want the usage the handler returned (%d tokens)", body.Usage, parsed.TotalTokens)
	}
	if parsed.CompletionTokens == 0 {
		t.Error("completion tokens = 0, want the answer counted")
	}
}

// TestCompletionsStreamForwardsEveryFrame covers the streaming answer, whose
// upstream frames carry only the new text of each frame.
func TestCompletionsStreamForwardsEveryFrame(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder, c := newCompletionsTestContext(t)
	info := newCompletionsRelayInfo(true)
	stream := "data: {\"response\":\"A wooden \"}\n\n" +
		"data: {\"response\":\"spoon.\"}\n\n" +
		"data: [DONE]\n\n"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}

	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
	if apiErr != nil {
		t.Fatalf("DoResponse() error: %v", apiErr)
	}
	parsed, ok := usage.(*dto.Usage)
	if !ok || parsed == nil {
		t.Fatalf("usage = %#v, want *dto.Usage", usage)
	}

	body := recorder.Body.String()
	var texts []string
	for _, line := range strings.Split(body, "\n") {
		payload, found := strings.CutPrefix(line, "data: ")
		if !found || payload == "[DONE]" {
			continue
		}
		var frame CfTextCompletionResponse
		if err := json.Unmarshal([]byte(payload), &frame); err != nil {
			t.Fatalf("frame %q is not a completions object: %v", payload, err)
		}
		if len(frame.Choices) != 1 {
			t.Fatalf("frame choices = %d, want 1", len(frame.Choices))
		}
		texts = append(texts, frame.Choices[0].Text)
	}
	if len(texts) < 2 {
		t.Fatalf("frames = %v, want one frame per upstream chunk plus the terminal frame", texts)
	}
	if got := strings.Join(texts[:2], ""); got != "A wooden spoon." {
		t.Errorf("streamed text = %q, want %q", got, "A wooden spoon.")
	}
	if !strings.Contains(body, "data: [DONE]") {
		t.Error("stream has no data: [DONE]")
	}
	if parsed.CompletionTokens == 0 {
		t.Error("completion tokens = 0, want the streamed answer counted")
	}
}
