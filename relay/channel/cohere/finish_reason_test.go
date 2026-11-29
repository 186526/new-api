package cohere

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// TestMaxTokensFinishesAsLength pins the finish reason a token-limited answer
// carries. Cohere names it MAX_TOKENS, and OpenAI clients only understand
// "length"; "max_tokens" left every client unable to tell a truncated answer
// from a complete one.
func TestMaxTokensFinishesAsLength(t *testing.T) {
	if got := stopReasonCohere2OpenAI("MAX_TOKENS"); got != "length" {
		t.Fatalf("stopReasonCohere2OpenAI(MAX_TOKENS) = %q, want length", got)
	}
	if got := stopReasonCohere2OpenAI("COMPLETE"); got != "stop" {
		t.Fatalf("stopReasonCohere2OpenAI(COMPLETE) = %q, want stop", got)
	}
}

func newCohereTestContext(t *testing.T) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return recorder, c
}

func newCohereRelayInfo() *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "command-r-plus"}}
	info.SetEstimatePromptTokens(4)
	return info
}

// TestNonStreamingAnswerCarriesTheOpenAIFinishReason checks the mapping survives
// the whole non-streaming handler, not only the switch it lives in.
func TestNonStreamingAnswerCarriesTheOpenAIFinishReason(t *testing.T) {
	recorder, c := newCohereTestContext(t)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"response_id":"r1","finish_reason":"MAX_TOKENS","text":"a truncated answer","meta":{"billed_units":{"input_tokens":4,"output_tokens":3}}}`)),
	}

	if _, apiErr := cohereHandler(c, newCohereRelayInfo(), resp); apiErr != nil {
		t.Fatalf("cohereHandler() error: %v", apiErr)
	}
	var body struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Text         string `json:"text"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body %q is not a chat completion: %v", recorder.Body.String(), err)
	}
	if len(body.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(body.Choices))
	}
	if body.Choices[0].FinishReason != "length" {
		t.Errorf("finish_reason = %q, want length", body.Choices[0].FinishReason)
	}
}
