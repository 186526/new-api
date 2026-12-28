package service

import (
	"cmp"
	"context"
	"errors"

	perfmetrics "github.com/186526/new-api/pkg/perf_metrics"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/upstreamhealth"
	"github.com/gin-gonic/gin"
)

// HealthObservation binds an upstream attempt to the client protocol used
// for selection, including when the connection spans several WS requests.
type HealthObservation struct {
	Context   *gin.Context
	Attempt   *upstreamhealth.Attempt
	ChannelID int
	Protocol  string
}

func (health HealthObservation) Finish(info *relaycommon.RelayInfo, apiErr *types.NewAPIError) perfmetrics.Outcome {
	ctx := health.Context.Request.Context()
	outcome := perfmetrics.ClassifyRelayOutcome(ctx, info, apiErr)
	if health.Attempt == nil || outcome == perfmetrics.OutcomeIgnored {
		return outcome
	}
	if errors.Is(ctx.Err(), context.Canceled) || apiErr != nil && RelayErrorSource(apiErr) == "local" {
		return perfmetrics.OutcomeIgnored
	}
	reason, _ := health.Attempt.Result()
	if reason == "" && info.StreamStatus.IncompleteEnd() {
		reason = "incomplete"
	}
	if reason != "" {
		health.Context.Set("gateway_semantic_failure", true)
		outcome = perfmetrics.OutcomeFailure
	} else if outcome == perfmetrics.OutcomeFailure {
		reason = "upstream_error"
	}
	name := cmp.Or(health.Attempt.RequestModel(), info.GetUpstreamModelName(), info.OriginModelName)
	route := upstreamhealth.Route{ChannelID: health.ChannelID, Model: HealthModel(info.GetChannelType(), name), Protocol: health.Protocol}
	health.Attempt.Record(ctx, route, reason, info.PerformanceOutputTokens)
	return outcome
}
