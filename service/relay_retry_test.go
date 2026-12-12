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
// a retryable status and the remaining budget cannot send it again. The bytes
// of a keepalive heartbeat are written through the real gin writer here,
// because the decision reads the writer state rather than a recorded flag.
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
			ctx := committedRelayContext(t)

			assert.True(t, ctx.Writer.Written(), "the heartbeat committed the response headers")
			assert.Equal(t, PolicyDecision{Action: "stop", Reason: "response_committed", Source: "system"}, DecideRelayRetry(ctx, tc.err, tc.retries))
			assert.False(t, ShouldRetryRelayError(ctx, tc.err, tc.retries))
		})
	}
}

// committedRelayContext returns a request context whose attempt already wrote
// and flushed the first frame of a stream.
func committedRelayContext(t *testing.T) *gin.Context {
	t.Helper()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	_, err := ctx.Writer.Write([]byte(": ping\n\n"))
	require.NoError(t, err)
	ctx.Writer.Flush()
	return ctx
}

// A WebSocket request is answered by upgrading the connection, and the upgrade
// settles the HTTP status, so the gin writer reports itself as written while
// the handshake carries no relay answer. After a real upgrade a failed dial
// must still reach the next channel. Only the handshake call site can record
// the upgrade; the header alone is not proof of one.
func TestDecideRelayRetryKeepsRetryingAfterARealUpgrade(t *testing.T) {
	ctx := committedRelayContext(t)
	MarkDownstreamUpgraded(ctx)

	assert.True(t, DownstreamUpgraded(ctx))
	assert.False(t, DownstreamCommitted(ctx), "the handshake carries no relay answer")
	err := types.NewOpenAIError(errors.New("upstream overloaded"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests)
	assert.Equal(t, PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}, DecideRelayRetry(ctx, err, 2))
	assert.True(t, ShouldRetryRelayError(ctx, err, 2))
}

// An ordinary request that merely offers an upgrade never upgraded anything. If
// it wrote bytes — a keepalive heartbeat, say — the offer does not exempt those
// bytes from committing the response: a retry would append the second answer
// below what the client already reads.
func TestDecideRelayRetryStopsAfterAnUnupgradedWebSocketOfferWroteBytes(t *testing.T) {
	for _, upgrade := range []string{"websocket", "notwebsocket"} {
		t.Run(upgrade, func(t *testing.T) {
			ctx := committedRelayContext(t)
			ctx.Request.Header.Set("Upgrade", upgrade)

			assert.False(t, DownstreamUpgraded(ctx))
			assert.True(t, DownstreamCommitted(ctx), "the header does not prove an upgrade")
			err := types.NewOpenAIError(errors.New("upstream overloaded"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests)
			assert.Equal(t, PolicyDecision{Action: "stop", Reason: "response_committed", Source: "system"}, DecideRelayRetry(ctx, err, 2))
			assert.False(t, ShouldRetryRelayError(ctx, err, 2))
		})
	}
}

// DownstreamCommitted reads the writer state and the upgrade recorded by the
// handshake call site, never the request header.
func TestDownstreamCommittedReadsTheWriterAndTheRecordedUpgrade(t *testing.T) {
	idle, _ := gin.CreateTestContext(httptest.NewRecorder())
	idle.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	assert.False(t, DownstreamCommitted(idle), "an attempt that wrote nothing is not committed")

	written := committedRelayContext(t)
	assert.True(t, DownstreamCommitted(written))

	offered := committedRelayContext(t)
	offered.Request.Header.Set("Upgrade", "websocket")
	assert.True(t, DownstreamCommitted(offered), "an upgrade offer wrote nothing on its own, so the heartbeat commits")

	upgraded := committedRelayContext(t)
	upgraded.Request.Header.Set("Upgrade", "websocket")
	MarkDownstreamUpgraded(upgraded)
	assert.False(t, DownstreamCommitted(upgraded), "a recorded upgrade exempts the written state it settled")
}
