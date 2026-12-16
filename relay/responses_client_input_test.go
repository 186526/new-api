package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Responses body the client wrote in a shape no protocol can read is the
// client's own mistake, so every lane answers it as a 400 that names the field
// instead of a 500 that blames the channel.
//
// These drive PrepareResponsesRequest, the funnel ResponsesHelper uses, rather
// than a format converter. The tools, tool_choice and input members are decoded
// by toolconv.ExtractRequest inside the conversion registry, before any lane's
// converter runs, so a test that calls the converter directly never reaches the
// decode that rejects these bodies — that is exactly how the first attempt at
// this fix passed while the production path still answered 500.
func TestPrepareResponsesRequestClientInputErrorsAnswer400OnEveryLane(t *testing.T) {
	service.InitHttpClient()
	previousDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousDisable })

	for _, tc := range []struct {
		name     string
		payload  string
		wantText string
	}{
		{name: "malformed tools object", payload: `{"model":"fixture-model","input":"hi","tools":{"a":1}}`, wantText: "invalid Responses tools"},
		{name: "malformed tools entry", payload: `{"model":"fixture-model","input":"hi","tools":[123]}`, wantText: "tools[0]"},
		{name: "malformed tool_choice", payload: `{"model":"fixture-model","input":"hi","tool_choice":123}`, wantText: "invalid Responses tool_choice"},
		{name: "malformed input entry", payload: `{"model":"fixture-model","input":[1]}`, wantText: "input[0]"},
	} {
		for _, channelType := range convertedResponsesLanes {
			t.Run(tc.name+"/"+constant.ChannelTypeNames[channelType], func(t *testing.T) {
				apiErr := prepareResponsesRequestError(t, channelType, tc.payload)

				require.NotNil(t, apiErr, "the request must be refused before any channel is contacted")
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.Equal(t, "invalid_request_error", apiErr.ToOpenAIError().Type,
					"an OpenAI client reads a request error")
				assert.Equal(t, "invalid_request_error", apiErr.ToClaudeError().Type,
					"a Claude client reads a type Anthropic defines")
				assert.Contains(t, apiErr.Error(), tc.wantText)
				assert.True(t, types.IsSkipRetryError(apiErr),
					"the same client body fails the same way on every channel")
			})
		}
	}
}

// convertedResponsesLanes are the channel types whose adaptor answers a
// Responses body with its own request type: Anthropic converts to Messages,
// Gemini to generateContent, and Mistral bridges onto a chat body. A native
// Responses channel (OpenAI, Codex) is not listed because it forwards the
// client's bytes untouched, so no converter can reject them there.
var convertedResponsesLanes = []int{
	constant.ChannelTypeAnthropic,
	constant.ChannelTypeGemini,
	constant.ChannelTypeMistral,
}

// A tool the client wrote in a shape a protocol cannot carry is rejected by
// AttachRequest rather than by the request decoders, because ExtractRequest
// strips tools out of the body before any converter runs. The Anthropic lane
// needs a base object schema and is the lane that reaches this rejection, so
// it is the one the funnel is driven through here.
//
// The Gemini lane keeps the client's own schema bytes and forwards them
// unchanged, so it never rejects this shape; that baseline is fixed by
// TestConvertRequestForwardsNonObjectParametersToGemini in the relayconvert
// package, and the contrast below keeps the upstream status honest.
func TestResponsesToolRejectedByAttachRequestAnswers400(t *testing.T) {
	for _, tc := range []struct {
		name     string
		channel  int
		payload  string
		wantText string
	}{
		{
			name:     "function parameters that are not a JSON object",
			channel:  constant.ChannelTypeAnthropic,
			payload:  `{"model":"fixture-model","input":"hi","tools":[{"type":"function","name":"lookup","parameters":123}]}`,
			wantText: "tools[0].input_schema",
		},
		{
			name:     "function parameters that are a JSON array",
			channel:  constant.ChannelTypeAnthropic,
			payload:  `{"model":"fixture-model","input":"hi","tools":[{"type":"function","name":"lookup","parameters":[{"type":"object"}]}]}`,
			wantText: "tools[0].input_schema",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := prepareResponsesRequestError(t, tc.channel, tc.payload)

			require.NotNil(t, apiErr, "the request must be refused before any channel is contacted")
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			assert.Equal(t, clientInputErrorType, apiErr.ToOpenAIError().Type)
			assert.Contains(t, apiErr.Error(), tc.wantText)
			assert.True(t, types.IsSkipRetryError(apiErr),
				"the same client body fails the same way on every channel, so it must not be retried")
		})
	}
}

// A hosted-tool continuation item the client wrote with a member no protocol
// can read is the client's own bytes: the item travels in the request body, and
// the branch that refuses it reads no upstream answer. The Anthropic lane maps
// a Responses mcp_call into Claude blocks and is the lane that reaches this
// rejection, so the funnel is driven through it here.
func TestResponsesHostedHistoryRejectionAnswers400(t *testing.T) {
	payload := `{"model":"fixture-model","input":[` +
		`{"type":"mcp_call","id":"mcp_1","server_label":"fixture-server","name":"tool","arguments":"{}","output":"ok","approval_request_id":123},` +
		`{"role":"user","content":"hi"}]}`

	apiErr := prepareResponsesRequestError(t, constant.ChannelTypeAnthropic, payload)

	require.NotNil(t, apiErr, "the request must be refused before any channel is contacted")
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode,
		"the malformed item came from the client, so the answer is not a 500")
	assert.Equal(t, clientInputErrorType, apiErr.ToOpenAIError().Type)
	assert.Contains(t, apiErr.Error(), "hosted_history[0]")
	assert.True(t, types.IsSkipRetryError(apiErr),
		"the same client body fails the same way on every channel, so it must not be retried")
}

// The contrast that keeps the classification honest: a body every lane can read
// is carried all the way to the channel, so a failure from there is the
// upstream's and keeps its own status. The upstream is a real test server that
// answers 500, and the request drives ResponsesHelper — the handler production
// calls — so the chain under test includes DoRequest. A converter-only funnel
// never sends anything, which is why a closed-port address proves nothing.
func TestReadableResponsesBodyUpstreamFailureStaysUpstream(t *testing.T) {
	service.InitHttpClient()
	previousDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousDisable })
	// The settlement write needs the batch path; a direct database write would
	// fault with no initialised store.
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	for _, channelType := range convertedResponsesLanes {
		t.Run(constant.ChannelTypeNames[channelType], func(t *testing.T) {
			var hits int
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":{"message":"fixture upstream failure","type":"server_error"}}`)
			}))
			t.Cleanup(upstream.Close)

			gin.SetMode(gin.TestMode)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"fixture-model","input":"hi"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
			common.SetContextKey(c, constant.ContextKeyChannelId, 7100+channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelKey, channelKeyFor(channelType))
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "fixture-model")

			request := &dto.OpenAIResponsesRequest{Model: "fixture-model", Input: []byte(`"hi"`)}
			info := relaycommon.GenRelayInfoResponses(c, request)

			apiErr := ResponsesHelper(c, info)

			require.Equal(t, 1, hits, "a readable body must reach the channel instead of being refused here")
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode,
				"an upstream failure keeps the status the upstream answered with")
			assert.NotEqual(t, http.StatusBadRequest, apiErr.StatusCode,
				"a readable body must not be refused as client input")
			assert.NotEqual(t, clientInputErrorType, apiErr.ToOpenAIError().Type,
				"the upstream's failure is not the client's request")
			assert.False(t, types.IsSkipRetryError(apiErr),
				"an upstream failure stays retryable, so the classification is not blanket-applied")
			assert.Equal(t, "retry", service.DecideRelayRetry(c, apiErr, 3).Action,
				"the retry decision reads the same classification")
		})
	}
}

// prepareResponsesRequestError runs one request through the production funnel
// and returns the error it refused with, or nil when the request converted.
func prepareResponsesRequestError(t *testing.T, channelType int, payload string) *types.NewAPIError {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "http://127.0.0.1:1")
	common.SetContextKey(c, constant.ContextKeyChannelKey, channelKeyFor(channelType))
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "fixture-model")

	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(payload, &request))
	info := relaycommon.GenRelayInfoResponses(c, &request)
	_, body, closer, apiErr := PrepareResponsesRequest(c, info, &request)
	if closer != nil {
		t.Cleanup(func() { _ = closer.Close() })
	}
	if body != nil {
		if closer, ok := body.(interface{ Close() error }); ok {
			t.Cleanup(func() { _ = closer.Close() })
		}
	}
	return apiErr
}
