package relay

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// compactionClientInputBody is a compact input that converts to no Chat request:
// a function_call item without a name is a history item the Chat protocol cannot
// carry, which the converter rejects as the client's own input.
const compactionClientInputBody = `[{"type":"function_call","call_id":"call_1"}]`

// assertClientInputRejection pins the frame a converter's client-input rejection
// reads as: a 400 whose type the client's protocol defines, which is neither
// retried on another channel nor counted against this one. The skip-retry flag
// is what carries both consequences, so it is asserted directly. Only the error
// object is read here: ShouldDisableChannel answers false for this frame whether
// the flag is set (the flag short-circuits it) or not (the error source is then
// local), so asserting on it would pass for a frame that is neither.
func assertClientInputRejection(t *testing.T, c *gin.Context, apiErr *types.NewAPIError, message string) {
	t.Helper()
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, clientInputErrorType, apiErr.ToOpenAIError().Type,
		"an OpenAI client reads a request error, not an internal one")
	assert.Equal(t, clientInputErrorType, apiErr.ToClaudeError().Type,
		"a Claude client must read a type Anthropic defines")
	assert.Equal(t, clientInputErrorType, string(apiErr.GetErrorCode()))
	assert.Contains(t, apiErr.Error(), message)
	assert.True(t, types.IsSkipRetryError(apiErr),
		"the same body fails the same way on every channel")
	assert.Equal(t, "stop", service.DecideRelayRetry(c, apiErr, 3).Action)
}

// TestCompactionSummarizerAnswersClientInputAsAResponseError covers the compact
// endpoint on a channel whose answers are summarized by one Chat completion. A
// body the converter cannot carry is the client's own invalid request, so it
// reads as a 400 instead of the retryable 500 the conversion error used to become.
func TestCompactionSummarizerAnswersClientInputAsAResponseError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		input   string
		message string
	}{
		{
			name:    "input is neither a message nor an array of items",
			input:   `42`,
			message: "unsupported responses input type",
		},
		{
			name:    "an input item the chat protocol cannot carry",
			input:   compactionClientInputBody,
			message: "function_call item is missing name",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bridgeTestBilling(t)
			upstream := newCompactionUpstream(t)

			request := newCompactionChatRequest(tc.input)
			c, recorder := newCompactionChatContext(t, upstream,
				`{"model":"`+compactionChatModel+`","input":`+tc.input+`}`,
				dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
			info := relaycommon.GenRelayInfoResponsesCompaction(c, request)

			apiErr := ResponsesHelper(c, info)

			assertClientInputRejection(t, c, apiErr, tc.message)
			assert.Zero(t, upstream.hits, "the rejection happens before a channel is contacted")
			assert.Zero(t, recorder.Body.Len(), "a rejected request writes no answer body")
		})
	}
}

// TestCompactionTriggerAnswersClientInputAsAResponseError is the same rejection
// through POST /v1/responses, whose trigger summarizes through the same Chat
// round: the client reads the same frame rather than a retryable 500.
func TestCompactionTriggerAnswersClientInputAsAResponseError(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)

	// The conversation the trigger summarizes is the malformed half; the trigger
	// itself is removed before the conversion runs.
	clientBody := `{"model":"` + compactionTriggerModel + `","input":[{"type":"function_call","call_id":"call_1"},{"type":"compaction_trigger"}]}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeMistral,
		dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
	request := &dto.OpenAIResponsesRequest{
		Model: compactionTriggerModel,
		Input: []byte(`[{"type":"function_call","call_id":"call_1"},{"type":"compaction_trigger"}]`),
	}
	info := relaycommon.GenRelayInfoResponses(c, request)

	apiErr := ResponsesHelper(c, info)

	assertClientInputRejection(t, c, apiErr, "function_call item is missing name")
	assert.Zero(t, upstream.hits, "the rejection happens before a channel is contacted")
	assert.Zero(t, recorder.Body.Len(), "a rejected request writes no answer body")
}

// TestCompactionSummarizerKeepsAnUpstreamFailureRetryable is the contrast that
// keeps the classification above from being blanket-applied: the same
// summarization round whose upstream fails keeps the status the upstream
// answered with and stays retryable. Both a 500 and a 502 are covered, so a
// status that were defaulted to 500 could not pass.
func TestCompactionSummarizerKeepsAnUpstreamFailureRetryable(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			bridgeTestBilling(t)
			upstream := newCompactionUpstream(t)
			upstream.status = status
			upstream.answer = `{"error":{"message":"fixture upstream failure","type":"upstream_error"}}`

			request := newCompactionChatRequest(`[{"role":"user","content":"hi"}]`)
			c, _ := newCompactionChatContext(t, upstream,
				`{"model":"`+compactionChatModel+`","input":[{"role":"user","content":"hi"}]}`,
				dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
			info := relaycommon.GenRelayInfoResponsesCompaction(c, request)

			apiErr := ResponsesHelper(c, info)

			require.NotNil(t, apiErr)
			assert.Equal(t, status, apiErr.StatusCode, "an upstream failure keeps its own status")
			assert.NotEqual(t, clientInputErrorType, apiErr.ToOpenAIError().Type)
			assert.False(t, types.IsSkipRetryError(apiErr))
			assert.Equal(t, "retry", service.DecideRelayRetry(c, apiErr, 3).Action)
			assert.Equal(t, 1, upstream.hits)
		})
	}
}
