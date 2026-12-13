package channel_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// streamChatPayload is a chat request the OpenAI adaptor sends unchanged.
func streamChatPayload() []byte {
	return []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
}

// rejectedStreamServer answers every attempt with a 200 event stream whose
// first frame is an upstream error carrying a code with the `channel:` prefix.
// The retry policy ranks such a code above the frame's own skip-retry option,
// so the attempt is retryable even though the relay already read the frame.
func rejectedStreamServer(t *testing.T, payload []byte, received chan<- []byte) *httptest.Server {
	t.Helper()
	var attempts atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, payload, body, "the upstream must receive the whole client payload")
		if received != nil {
			received <- body
		}
		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"temporary problem\",\"type\":\"invalid_request_error\",\"code\":\"channel:upstream\"}}\n\n")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
}

// newChatContext builds the relay context the controller hands an attempt: the
// client body is the storage every later attempt re-reads.
func newChatContext(t *testing.T, payload []byte) (*gin.Context, common.BodyStorage) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	return c, storage
}

// chatInfo is the state the retry loop sets up for an OpenAI chat stream.
func chatInfo(channelType int, baseURL string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayFormat:    types.RelayFormatOpenAI,
		RelayMode:      relayconstant.RelayModeChatCompletions,
		IsStream:       true,
		RequestURLPath: "/v1/chat/completions",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       channelType,
			ApiType:           appconstant.APITypeOpenAI,
			ChannelBaseUrl:    baseURL,
			ApiKey:            "test-key",
			ApiVersion:        "2024-06-01",
			ChannelCreateTime: appconstant.AzureNoRemoveDotTime,
			UpstreamModelName: "test-model",
		},
	}
}

// chatAttempt runs one attempt exactly as the controller does: it hands the
// stored body to the transport, relays the answer, and asks the retry policy.
func chatAttempt(t *testing.T, c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor) (*types.NewAPIError, service.PolicyDecision) {
	t.Helper()
	payloadStorage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	c.Request.Body = io.NopCloser(payloadStorage)
	response, sendErr := adaptor.DoRequest(c, info, common.NewReplayableBodyReader(payloadStorage))
	if sendErr != nil {
		require.Failf(t, "the transport must reach the upstream", "%v", sendErr)
	}
	resp := response.(*http.Response)
	// compatible_handler.go accepts only 200 as a stream; every other status goes
	// through the error handler first.
	if resp.StatusCode != http.StatusOK {
		apiErr := service.RelayErrorHandler(c.Request.Context(), resp, false)
		return apiErr, service.DecideRelayRetry(c, apiErr, 3)
	}
	_, apiErr := adaptor.DoResponse(c, resp, info)
	return apiErr, service.DecideRelayRetry(c, apiErr, 3)
}

// TestChatStreamFirstFrameChannelErrorKeepsTheBodyForItsRetry covers a 200
// event stream the upstream refuses on its first frame with a channel error.
// The policy retries that error, so the body must still be readable: releasing
// it on the accepted status alone turns the retry into a 400 the client cannot
// act on.
func TestChatStreamFirstFrameChannelErrorKeepsTheBodyForItsRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	previousTimeout := appconstant.StreamingTimeout
	appconstant.StreamingTimeout = 30
	t.Cleanup(func() { appconstant.StreamingTimeout = previousTimeout })

	payload := streamChatPayload()
	for _, channelType := range []int{appconstant.ChannelTypeOpenAI, appconstant.ChannelTypeAzure, appconstant.ChannelTypeCustom} {
		t.Run(channelTypeName(channelType), func(t *testing.T) {
			upstream := rejectedStreamServer(t, payload, nil)
			defer upstream.Close()

			c, _ := newChatContext(t, payload)
			info := chatInfo(channelType, upstream.URL)
			adaptor := &openai.Adaptor{ChannelType: channelType}

			apiErr, decision := chatAttempt(t, c, info, adaptor)
			require.NotNil(t, apiErr)
			require.True(t, types.IsChannelError(apiErr), "the first frame carries a channel error: %v", apiErr)
			require.Equal(t, "retry", decision.Action, "the policy retries a channel error before the frame's skip-retry option")

			retryStorage, err := common.GetBodyStorage(c)
			require.NoError(t, err, "the retried attempt must find the client body")
			kept, err := retryStorage.Bytes()
			require.NoError(t, err)
			assert.Equal(t, payload, kept)

			response, sendErr := adaptor.DoRequest(c, info, common.NewReplayableBodyReader(retryStorage))
			require.NoError(t, sendErr)
			retryResp := response.(*http.Response)
			defer retryResp.Body.Close()
			require.Equal(t, http.StatusOK, retryResp.StatusCode)
			body, err := io.ReadAll(retryResp.Body)
			require.NoError(t, err)
			assert.Contains(t, string(body), "[DONE]", "the retry reaches the upstream and reads its answer")
		})
	}
}

func channelTypeName(channelType int) string {
	switch channelType {
	case appconstant.ChannelTypeOpenAI:
		return "openai"
	case appconstant.ChannelTypeAzure:
		return "azure"
	case appconstant.ChannelTypeCustom:
		return "custom"
	}
	return "unknown"
}

// committedChannelErrorServer answers the first attempt with a 200 event stream
// whose first frame is a `channel:` error, after the heartbeat has already
// written its comment line. The client reads that error inside the answer it
// already receives, so the attempt must stop rather than retry into a body that
// the release point has closed.
func committedChannelErrorServer(t *testing.T, payload []byte, attempts *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, payload, body, "the upstream must receive the whole client payload")
		attempts.Add(1)
		// The body-written signal fires in the transport's write goroutine right
		// after the last chunk is written. The pause lets that callback land
		// before the response reaches doRequest, so the release condition is
		// decided the same way on a loaded runner as on an idle one.
		time.Sleep(5 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// The heartbeat that doRequest started has already committed and
		// flushed the response by the time this frame is relayed.
		_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"temporary problem\",\"type\":\"invalid_request_error\",\"code\":\"channel:upstream\"}}\n\n")
	}))
}

// TestCommittedChannelErrorStopsInsteadOfRetrying covers the release point and
// the retry policy together. With the heartbeat on, doRequest releases the
// client body the moment the heartbeat commits the response; a `channel:`
// error in the first frame then arrives on a committed stream. The retry policy
// must stop on the committed response (M18's DownstreamCommitted), because a
// retry would read the body the release just closed. Remove that stop and the
// same attempt decides "retry" while the body is gone, which is the 400 this
// test guards against.
func TestCommittedChannelErrorStopsInsteadOfRetrying(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	previousTimeout := appconstant.StreamingTimeout
	appconstant.StreamingTimeout = 30
	t.Cleanup(func() { appconstant.StreamingTimeout = previousTimeout })

	settings := operation_setting.GetGeneralSetting()
	previousPing := settings.PingIntervalEnabled
	settings.PingIntervalEnabled = true
	t.Cleanup(func() { settings.PingIntervalEnabled = previousPing })

	payload := streamChatPayload()
	var attempts atomic.Int32
	upstream := committedChannelErrorServer(t, payload, &attempts)
	defer upstream.Close()

	c, _ := newChatContext(t, payload)
	info := chatInfo(appconstant.ChannelTypeOpenAI, upstream.URL)
	adaptor := &openai.Adaptor{ChannelType: appconstant.ChannelTypeOpenAI}

	apiErr, decision := chatAttempt(t, c, info, adaptor)
	require.NotNil(t, apiErr)
	require.True(t, types.IsChannelError(apiErr), "the first frame carries a channel error: %v", apiErr)
	require.Equal(t, int32(1), attempts.Load(), "a committed stream gets no second attempt")

	// The heartbeat committed the response, so the release point ran and closed
	// the client body. The stop decision is only safe because it is taken on
	// that same committed state; a "retry" here would find the body gone.
	_, bodyErr := common.GetBodyStorage(c)
	require.ErrorIs(t, bodyErr, common.ErrStorageClosed, "the committed response released the client body")

	require.Equal(t, "stop", decision.Action, "a committed response stops the retry even for a channel error")
	require.Equal(t, "response_committed", decision.Reason,
		"the stop must come from the committed-response rule, not from the frame's skip-retry option")
}
