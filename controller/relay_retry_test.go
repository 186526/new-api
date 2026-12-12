package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const relayRetryModel = "relay-retry-policy-model"

// relayRetryUpstream counts the attempts that reached it, so a test can tell a
// retry from a second answer the relay wrote itself.
type relayRetryUpstream struct {
	server   *httptest.Server
	attempts atomic.Int32
}

func newRelayRetryUpstream(t *testing.T, answer func(attempt int32, w http.ResponseWriter, r *http.Request)) *relayRetryUpstream {
	t.Helper()
	upstream := &relayRetryUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer(upstream.attempts.Add(1), w, r)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// relayRetryAnswer is the completion a successful attempt returns.
func relayRetryAnswer(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"id":"retry-answer","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
}

// relayRetryFailure is an upstream error a retry rule matches.
func relayRetryFailure(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"error":{"message":"upstream overloaded","type":"server_error","code":"server_error"}}`)
}

// disableRelayRetryPerfMetrics turns the performance sampler off for one test.
// RecordRelayResult otherwise hands the sample to a pool goroutine that reads
// common.RedisEnabled after the fixture restored it, which the race detector
// reports as a data race on that global.
func disableRelayRetryPerfMetrics(t *testing.T) {
	t.Helper()
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		if key == "perf_metrics_setting.enabled" {
			saved[key] = value
		}
		return nil
	}))
	require.Contains(t, saved, "perf_metrics_setting.enabled")
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"perf_metrics_setting.enabled": "false"}))
}

// relayRetryFixture prepares the retry model behind a free, unlogged relay: a
// fresh database with one OpenAI channel per attempt, each pointing at the same
// test upstream. A retry skips the channels this request already tried, so the
// attempt count is bounded by the channel count.
func relayRetryFixture(t *testing.T, upstreamURL string, channels int) *model.Token {
	t.Helper()
	_, token := setupResponsesWSRequestTest(t)
	disableRelayRetryPerfMetrics(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.UserSubscription{}))

	previousRatios := ratio_setting.GetModelRatioCopy()
	previousCount := constant.CountToken
	previousLogConsume := common.LogConsumeEnabled
	previousRetries := common.RetryTimes
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	t.Cleanup(func() {
		ratios, err := json.Marshal(previousRatios)
		if err == nil {
			_ = ratio_setting.UpdateModelRatioByJSONString(string(ratios))
		}
		constant.CountToken = previousCount
		common.LogConsumeEnabled = previousLogConsume
		common.RetryTimes = previousRetries
		common.AutomaticDisableChannelEnabled = previousAutoDisable
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"`+relayRetryModel+`":0}`))
	constant.CountToken = false
	common.LogConsumeEnabled = false
	common.RetryTimes = 2
	common.AutomaticDisableChannelEnabled = true

	for index := 0; index < channels; index++ {
		baseURL := upstreamURL
		channel := &model.Channel{
			Name: fmt.Sprintf("relay-retry-%d", index), Type: constant.ChannelTypeOpenAI, Key: "relay-retry-key",
			Status: common.ChannelStatusEnabled, Models: relayRetryModel, Group: "default",
			BaseURL: &baseURL,
		}
		require.NoError(t, db.Create(channel).Error)
		require.NoError(t, db.Create(&model.Ability{ChannelId: channel.Id, Model: relayRetryModel, Group: "default", Enabled: true}).Error)
	}
	return token
}

// relayRetryGateway serves the production relay path for the retry model: the
// token is authenticated, the distributor picks a channel, and every channel
// points at the same test upstream.
func relayRetryGateway(t *testing.T, upstreamURL string, channels int, beforeRelay func(*gin.Context)) (*httptest.Server, string) {
	t.Helper()
	token := relayRetryFixture(t, upstreamURL, channels)

	engine := gin.New()
	engine.Use(middleware.BodyStorageCleanup())
	engine.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		if beforeRelay != nil {
			beforeRelay(c)
		}
		Relay(c, types.RelayFormatOpenAI)
	})
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)
	return gateway, token.Key
}

// postRelayRetry sends one chat request through the gateway with the token the
// fixture created, which is what the relay path authenticates on.
func postRelayRetry(t *testing.T, gatewayURL, tokenKey string) (int, []byte) {
	t.Helper()
	body := `{"model":"` + relayRetryModel + `","messages":[{"role":"user","content":"hi"}]}`
	request, err := http.NewRequest(http.MethodPost, gatewayURL+"/v1/chat/completions", strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer sk-"+tokenKey)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 15 * time.Second}).Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return response.StatusCode, payload
}

// An upstream failure that a retry rule matches sends the request to the next
// channel, and the answer of the attempt that succeeds reaches the client.
func TestRelayRetriesAnUpstreamFailureOnTheNextChannel(t *testing.T) {
	upstream := newRelayRetryUpstream(t, func(attempt int32, w http.ResponseWriter, r *http.Request) {
		if attempt < 3 {
			relayRetryFailure(w, http.StatusInternalServerError)
			return
		}
		relayRetryAnswer(w)
	})
	gateway, tokenKey := relayRetryGateway(t, upstream.server.URL, 3, nil)

	status, payload := postRelayRetry(t, gateway.URL, tokenKey)

	assert.Equal(t, http.StatusOK, status, "response body: %s", payload)
	assert.Contains(t, string(payload), `"retry-answer"`, "the client reads the answer of the attempt that succeeded")
	assert.Equal(t, int32(3), upstream.attempts.Load(), "two failures are retried and the third attempt answers")
}

// Without a success the retry budget bounds the attempts, and the client reads
// the failure of the last attempt instead of a second answer.
func TestRelayStopsWhenTheRetryBudgetIsExhausted(t *testing.T) {
	upstream := newRelayRetryUpstream(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		relayRetryFailure(w, http.StatusInternalServerError)
	})
	gateway, tokenKey := relayRetryGateway(t, upstream.server.URL, 4, nil)

	status, payload := postRelayRetry(t, gateway.URL, tokenKey)

	assert.Equal(t, http.StatusInternalServerError, status, "response body: %s", payload)
	assert.Contains(t, string(payload), "upstream overloaded")
	assert.Equal(t, int32(3), upstream.attempts.Load(), "the first attempt plus common.RetryTimes retries")
}

// A client that canceled the request reads nothing more, so the failure of the
// attempt it abandoned is final even though the status is one a retry matches.
func TestRelayDoesNotRetryAfterTheClientCanceled(t *testing.T) {
	requestContext, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	upstream := newRelayRetryUpstream(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		cancelRequest()
		relayRetryFailure(w, http.StatusInternalServerError)
	})
	gateway, tokenKey := relayRetryGateway(t, upstream.server.URL, 3, func(c *gin.Context) {
		c.Request = c.Request.WithContext(requestContext)
	})

	status, _ := postRelayRetry(t, gateway.URL, tokenKey)

	assert.NotEqual(t, http.StatusOK, status)
	assert.Equal(t, int32(1), upstream.attempts.Load(), "the canceled request is not attempted again")
}

// A response the attempt already committed cannot be replaced, so a failure a
// retry rule matches still ends the request: the client reads the error as one
// more frame of the response it already started. The heartbeat is written
// through the real gateway writer, which is what the decision reads.
func TestRelayDoesNotRetryAfterTheResponseWasCommitted(t *testing.T) {
	upstream := newRelayRetryUpstream(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		relayRetryFailure(w, http.StatusTooManyRequests)
	})
	gateway, tokenKey := relayRetryGateway(t, upstream.server.URL, 3, func(c *gin.Context) {
		_, err := c.Writer.Write([]byte(": ping\n\n"))
		require.NoError(t, err)
		c.Writer.Flush()
	})

	_, payload := postRelayRetry(t, gateway.URL, tokenKey)

	assert.Contains(t, string(payload), "upstream overloaded")
	assert.Equal(t, int32(1), upstream.attempts.Load(), "a committed response is never retried")
}

// An ordinary request that only carries an Upgrade header never upgraded, so
// the bytes it already wrote still commit the response. Matching the header
// would treat it as a handshake and append the retry answer below the
// heartbeat, which is what this test rules out.
func TestRelayDoesNotRetryAnUnupgradedRequestAfterItWroteBytes(t *testing.T) {
	upstream := newRelayRetryUpstream(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		relayRetryFailure(w, http.StatusTooManyRequests)
	})
	gateway, tokenKey := relayRetryGateway(t, upstream.server.URL, 3, func(c *gin.Context) {
		c.Request.Header.Set("Upgrade", "websocket")
		_, err := c.Writer.Write([]byte(": ping\n\n"))
		require.NoError(t, err)
		c.Writer.Flush()
	})

	status, payload := postRelayRetry(t, gateway.URL, tokenKey)

	assert.Equal(t, http.StatusOK, status, "the heartbeat settled the status before the failure")
	assert.True(t, strings.HasPrefix(string(payload), ": ping\n\n"), "the failure is one more frame of the stream already started: %s", payload)
	assert.Contains(t, string(payload), "upstream overloaded")
	assert.Equal(t, int32(1), upstream.attempts.Load(), "the Upgrade header does not exempt the written bytes")
}
