package service

import (
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/hookjs"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

const (
	serverSearchExecutedKey = "server_search_executed"
	downstreamUpgradedKey   = "downstream_upgraded"
)

func MarkServerSearchExecuted(c *gin.Context) {
	c.Set(serverSearchExecutedKey, true)
}

// MarkDownstreamUpgraded records that the relay actually upgraded this
// connection. Only the handshake call site knows that: a request header merely
// offering an upgrade proves nothing, and the hijacked writer reports itself as
// written because the handshake settled the HTTP status.
func MarkDownstreamUpgraded(c *gin.Context) {
	c.Set(downstreamUpgradedKey, true)
}

// DownstreamUpgraded reports whether the relay upgraded this connection. The
// handshake carries no relay answer, so the written state it settles does not
// commit the response by itself.
func DownstreamUpgraded(c *gin.Context) bool {
	return c != nil && c.GetBool(downstreamUpgradedKey)
}

// DownstreamCommitted reports whether the attempt already reached the client.
// A retry after that point would append a second answer to the body the client
// already reads. An upgraded connection is exempt: the relay upgrades before it
// dials the upstream, so the only failure the decision sees there is a failed
// dial, before any relay answer was forwarded.
func DownstreamCommitted(c *gin.Context) bool {
	if c == nil || c.Writer == nil {
		return false
	}
	if !c.Writer.Written() {
		return false
	}
	return !DownstreamUpgraded(c)
}

func inboundRequestCanceled(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

// DecideRelayRetry is the single retry decision for relay attempts. The reason
// is recorded in the request policy decision events of the log details.
func DecideRelayRetry(c *gin.Context, err *types.NewAPIError, retryTimes int) PolicyDecision {
	decision := nativeRelayRetry(c, err, retryTimes)
	if decision.Action != "retry" || !hookjs.Enabled("retry") {
		return decision
	}
	input := gin.H{"model": c.GetString("original_model"), "group": common.GetContextKeyString(c, constant.ContextKeyUsingGroup), "status": err.StatusCode, "attempt": max(1, common.RetryTimes-retryTimes+1)}
	var result struct{ Action string }
	apply, runErr := hookjs.Decide(c, "retry", input, func(raw json.RawMessage) error {
		if err := json.Unmarshal(raw, &result); err != nil {
			return err
		}
		if result.Action != "skip" && result.Action != "default" {
			return hookjs.ErrInvalidResult
		}
		return nil
	})
	if runErr != nil || apply && result.Action == "skip" {
		return PolicyDecision{Action: "stop", Reason: "hook_retry_stopped", Source: "hook"}
	}
	return decision
}

func nativeRelayRetry(c *gin.Context, err *types.NewAPIError, retryTimes int) PolicyDecision {
	if err == nil {
		return PolicyDecision{Action: "stop", Reason: "request_completed", Source: "system"}
	}
	if c.GetBool(serverSearchExecutedKey) {
		return PolicyDecision{Action: "stop", Reason: "server_search_executed", Source: "system"}
	}
	// A client that closed the request reads no further attempt, and the
	// canceled context fails every attempt that follows.
	if inboundRequestCanceled(c) {
		return PolicyDecision{Action: "stop", Reason: "client_canceled", Source: "system"}
	}
	// The attempt already wrote to the client. A retry would append a second
	// answer below the bytes the client already receives.
	if DownstreamCommitted(c) {
		return PolicyDecision{Action: "stop", Reason: "response_committed", Source: "system"}
	}
	if ShouldSkipRetryAfterChannelAffinityFailure(c) {
		source := RequestPolicy(c).SessionModeSource
		if source == "" {
			source = "session_rule"
		}
		return PolicyDecision{Action: "stop", Reason: "strict_session", Source: source}
	}
	if GetChannelConstraints(c).SuppressesRetry() {
		return PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}
	}
	if types.IsChannelError(err) {
		return PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}
	}
	if types.IsSkipRetryError(err) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}
	}
	// A request new-api rejected before contacting the upstream fails the same
	// way on every channel, whatever status it carries.
	if RelayErrorSource(err) == "local" {
		return PolicyDecision{Action: "stop", Reason: "local_rejection", Source: "system"}
	}
	if retryTimes <= 0 {
		return PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}
	}
	code := err.StatusCode
	if code >= 200 && code < 300 {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if code < 100 || code > 599 {
		return PolicyDecision{Action: "retry", Reason: "unrecognized_status", Source: "system"}
	}
	if operation_setting.IsAlwaysSkipRetryCode(err.GetErrorCode()) || operation_setting.IsAlwaysSkipRetryStatusCode(code) {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if operation_setting.ShouldRetryByStatusCode(code) {
		return PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}
	}
	return PolicyDecision{Action: "stop", Reason: "status_not_retryable", Source: "global"}
}

func ShouldRetryRelayError(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	return DecideRelayRetry(c, openaiErr, retryTimes).Action == "retry"
}

const (
	// Upstream 5xx replies arrive in bursts that last for seconds, so retrying
	// an attempt immediately usually lands in the same burst. The wait starts
	// under a second and doubles per attempt until it reaches the ceiling.
	retryBackoffBase = 800 * time.Millisecond
	retryBackoffMax  = 8 * time.Second
)

// RetryBackoff is the wait before the next attempt after a failed one. Only an
// upstream overload or rate limit can recover on its own within a request, so
// a deterministic 4xx gets no wait. The jitter keeps concurrent requests from
// retrying in lockstep and rebuilding the burst they are waiting out.
func RetryBackoff(err *types.NewAPIError, attempt int) time.Duration {
	if err == nil || attempt < 0 {
		return 0
	}
	status := err.StatusCode
	if status != http.StatusTooManyRequests && status < 500 {
		return 0
	}
	delay := retryBackoffBase
	for i := 0; i < attempt && delay < retryBackoffMax; i++ {
		delay *= 2
	}
	if delay > retryBackoffMax {
		delay = retryBackoffMax
	}
	return delay + rand.N(delay/4)
}

func ProcessChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	if err == nil {
		return
	}
	upstreamURLs := common.UpstreamAddresses(c)
	logger.LogError(c, common.LogText("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.MaskSensitiveErrorWithStatusCode(upstreamURLs...))))
	if ShouldDisableChannel(err) && channelError.AutoBan {
		reason := err.MaskSensitiveErrorWithStatusCode(upstreamURLs...)
		gopool.Go(func() {
			DisableChannel(channelError, reason)
		})
	}

	// Tools write a single final usage observation after attempt handling.
	if c.Request != nil && webSearchGroupPolicyContract(c.Request.URL.Path) != "" {
		return
	}
	if constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		other := model.NewLogOther()
		appendGatewayDiagnostics(c, relayInfo, other, true)
		if c.Request != nil && c.Request.URL != nil {
			other.SetPublic("request_path", c.Request.URL.Path)
		}
		other.SetPublic("error_type", err.GetErrorType())
		other.SetPublic("error_code", err.GetErrorCode())
		other.SetPublic("status_code", err.StatusCode)
		if relayInfo != nil && relayInfo.StreamStatus.EmptyFailure() {
			other.SetPublic("empty_failure", true)
		}
		for key, value := range hookAdminInfo(c) {
			other.SetAdmin(key, value)
		}
		AppendResponseModelLogInfo(relayInfo, other)
		appendRequestObservation(relayInfo, other)
		AppendTaskPluginContextAuditInfo(c, other)
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		model.RecordErrorLog(c, userId, channelError.ChannelId, modelName, tokenName, err.MaskSensitiveErrorWithStatusCode(upstreamURLs...), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
	}
}
