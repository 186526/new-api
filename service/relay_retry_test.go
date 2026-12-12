package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withRelayHeaderTimeouts(t *testing.T, first, retry int) {
	t.Helper()
	previousFirst, previousRetry := common.RelayResponseHeaderTimeout, common.RelayResponseHeaderTimeoutRetry
	common.RelayResponseHeaderTimeout, common.RelayResponseHeaderTimeoutRetry = first, retry
	t.Cleanup(func() {
		common.RelayResponseHeaderTimeout, common.RelayResponseHeaderTimeoutRetry = previousFirst, previousRetry
	})
}

func transportHeaderTimeout(t *testing.T, client *http.Client) time.Duration {
	t.Helper()
	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok, "the direct client of a policy is an http.Transport")
	return transport.ResponseHeaderTimeout
}

// The header wait of an attempt resolves channel value, then the global
// RELAY_RESPONSE_HEADER_TIMEOUT and RELAY_RESPONSE_HEADER_TIMEOUT_RETRY, and
// falls back to the first attempt only when no retry budget is set anywhere.
func TestHeaderAttemptTimeoutResolvesChannelThenGlobalThenFirst(t *testing.T) {
	for _, tc := range []struct {
		name      string
		settings  dto.ChannelSettings
		global    [2]int
		wantFirst time.Duration
		wantRetry time.Duration
	}{
		{
			name:      "channel first and retry values win",
			settings:  dto.ChannelSettings{ResponseHeaderTimeoutSeconds: 45, ResponseHeaderTimeoutRetrySeconds: 30},
			global:    [2]int{1800, 20},
			wantFirst: 45 * time.Second,
			wantRetry: 30 * time.Second,
		},
		{
			name:      "channel retry of zero takes the global retry",
			settings:  dto.ChannelSettings{ResponseHeaderTimeoutSeconds: 45},
			global:    [2]int{1800, 20},
			wantFirst: 45 * time.Second,
			wantRetry: 20 * time.Second,
		},
		{
			name:      "channel without values takes both globals",
			settings:  dto.ChannelSettings{},
			global:    [2]int{42, 7},
			wantFirst: 42 * time.Second,
			wantRetry: 7 * time.Second,
		},
		{
			name:      "global retry unset keeps the channel first budget",
			settings:  dto.ChannelSettings{ResponseHeaderTimeoutSeconds: 45},
			global:    [2]int{1800, 0},
			wantFirst: 45 * time.Second,
			wantRetry: 45 * time.Second,
		},
		{
			name:      "nothing set keeps the global first budget",
			settings:  dto.ChannelSettings{},
			global:    [2]int{1800, 0},
			wantFirst: 1800 * time.Second,
			wantRetry: 1800 * time.Second,
		},
		{
			name:      "first attempt is never narrowed",
			settings:  dto.ChannelSettings{},
			global:    [2]int{1800, 20},
			wantFirst: 1800 * time.Second,
			wantRetry: 20 * time.Second,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withRelayHeaderTimeouts(t, tc.global[0], tc.global[1])
			policy := NormalizeHTTPTransportPolicy(tc.settings)

			first := newHTTPClientWithPolicyAndTLS(policy.WithHeaderAttempt(0), nil)
			assert.Equal(t, tc.wantFirst, transportHeaderTimeout(t, first))
			for _, attempt := range []int{1, 2} {
				retry := newHTTPClientWithPolicyAndTLS(policy.WithHeaderAttempt(attempt), nil)
				assert.Equal(t, tc.wantRetry, transportHeaderTimeout(t, retry), "attempt %d", attempt)
			}
			assert.Equal(t, tc.settings.ResponseHeaderTimeoutSeconds, policy.ResponseHeaderTimeoutSeconds, "resolving an attempt does not mutate the policy")
			assert.Equal(t, tc.settings.ResponseHeaderTimeoutRetrySeconds, policy.ResponseHeaderTimeoutRetrySeconds)
		})
	}
}

func TestHeaderAttemptClampsAnOutOfRangeGlobalRetry(t *testing.T) {
	withRelayHeaderTimeouts(t, 0, dto.MaxResponseHeaderTimeoutSeconds+60)
	policy := NormalizeHTTPTransportPolicy(dto.ChannelSettings{})

	assert.Equal(t, dto.MaxResponseHeaderTimeoutSeconds, policy.WithHeaderAttempt(1).ResponseHeaderTimeoutSeconds)
}

// The effective header wait is part of the cache key, so the first and the
// later attempts of a channel whose retry budget narrows the wait must not
// share one client. A channel without a retry budget keeps one client.
func TestHTTPClientCacheSeparatesTheRetryHeaderBudget(t *testing.T) {
	initDefaultHTTPClientFixture(t)
	withRelayHeaderTimeouts(t, 1800, 20)

	narrowed := dto.ChannelSettings{ResponseHeaderTimeoutSeconds: 45}
	first, err := GetHttpClientWithProxySettingsAttempt("", narrowed, 0)
	require.NoError(t, err)
	retry, err := GetHttpClientWithProxySettingsAttempt("", narrowed, 1)
	require.NoError(t, err)
	assert.NotSame(t, first, retry, "the retry attempt waits a shorter time and gets its own client")

	again, err := GetHttpClientWithProxySettingsAttempt("", narrowed, 0)
	require.NoError(t, err)
	assert.Same(t, first, again, "the same attempt reuses its client")

	withRelayHeaderTimeouts(t, 1800, 0)
	stable := dto.ChannelSettings{ResponseHeaderTimeoutSeconds: 45}
	stableFirst, err := GetHttpClientWithProxySettingsAttempt("", stable, 0)
	require.NoError(t, err)
	stableRetry, err := GetHttpClientWithProxySettingsAttempt("", stable, 1)
	require.NoError(t, err)
	assert.Same(t, stableFirst, stableRetry, "a retry that keeps the first wait shares the first attempt client")
}

func TestHTTPTransportPolicyCacheKeyIncludesTheResolvedHeaderWait(t *testing.T) {
	withRelayHeaderTimeouts(t, 1800, 20)
	policy := NormalizeHTTPTransportPolicy(dto.ChannelSettings{ResponseHeaderTimeoutSeconds: 45})

	assert.NotEqual(t, policy.WithHeaderAttempt(0).cacheKeyPart(), policy.WithHeaderAttempt(1).cacheKeyPart())
	assert.Equal(t, policy.WithHeaderAttempt(1).cacheKeyPart(), policy.WithHeaderAttempt(2).cacheKeyPart())
}

// A client that disconnected cannot receive a second answer, so the failure of
// the attempt it abandoned is final whatever kind of error it is: a channel
// error, a status the retry rules would match, and a zero wait do not matter.
func TestDecideRelayRetryStopsAfterTheClientCanceled(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     *types.NewAPIError
		retries int
	}{
		{name: "retryable status", err: types.NewOpenAIError(errors.New("overloaded"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests), retries: 2},
		{name: "channel error without budget", err: types.NewError(errors.New("no key"), types.ErrorCodeChannelNoAvailableKey), retries: 0},
		{name: "transport failure", err: types.NewError(context.Canceled, types.ErrorCodeDoRequestFailed), retries: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request, cancel := context.WithCancel(context.Background())
			cancel()
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(request)

			decision := DecideRelayRetry(ctx, tc.err, tc.retries)
			assert.Equal(t, PolicyDecision{Action: "stop", Reason: "client_canceled", Source: "system"}, decision)
			assert.False(t, ShouldRetryRelayError(ctx, tc.err, tc.retries))
		})
	}
}

func TestDecideRelayRetryKeepsRetryingWhileTheClientIsConnected(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	channelErr := types.NewError(errors.New("no key"), types.ErrorCodeChannelNoAvailableKey)

	assert.Equal(t, PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}, DecideRelayRetry(ctx, channelErr, 0))
}

// Once the response reached the client, a retry would append a second answer
// into the stream it already reads, so the attempt is final: a channel error,
// a retryable status and the remaining budget cannot send it again.
func TestDecideRelayRetryStopsAfterTheResponseWasCommitted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     *types.NewAPIError
		retries int
	}{
		{name: "retryable status", err: types.NewOpenAIError(errors.New("overloaded"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests), retries: 2},
		{name: "channel error", err: types.NewError(errors.New("no key"), types.ErrorCodeChannelNoAvailableKey), retries: 2},
		{name: "stream error after the heartbeat", err: types.NewError(errors.New("upstream stream error"), types.ErrorCodeBadResponse), retries: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			MarkDownstreamCommitted(ctx)

			assert.Equal(t, PolicyDecision{Action: "stop", Reason: "response_committed", Source: "system"}, DecideRelayRetry(ctx, tc.err, tc.retries))
		})
	}
}

func TestDecideRelayRetryReadsTheCommitFlagOffTheContext(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	assert.False(t, DownstreamCommitted(ctx))

	MarkDownstreamCommitted(ctx)
	assert.True(t, DownstreamCommitted(ctx))

	other, _ := gin.CreateTestContext(httptest.NewRecorder())
	assert.False(t, DownstreamCommitted(other), "the flag belongs to one request")
}
