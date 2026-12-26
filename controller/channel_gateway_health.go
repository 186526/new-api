package controller

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/upstreamhealth"
	"github.com/gin-gonic/gin"
)

type channelHealthAttempt struct {
	observer  *upstreamhealth.Attempt
	ctx       *gin.Context
	channelID int
	protocol  string
}

func beginChannelHealth(c *gin.Context, channelID int, started time.Time) channelHealthAttempt {
	protocol := service.HealthProtocol(c.Request.URL.Path)
	if protocol == "" || channelID <= 0 {
		return channelHealthAttempt{ctx: c}
	}
	return channelHealthAttempt{upstreamhealth.Begin(c, started), c, channelID, protocol}
}

func (health channelHealthAttempt) finish(info *relaycommon.RelayInfo, apiErr *types.NewAPIError) perfmetrics.Outcome {
	observation := service.HealthObservation{Context: health.ctx, Attempt: health.observer, ChannelID: health.channelID, Protocol: health.protocol}
	return observation.Finish(info, apiErr)
}

// The probe logs a bounded excerpt. Its health check needs the entire answer
// already held by httptest.ResponseRecorder, including the actual terminal.
func (health channelHealthAttempt) validate(info *relaycommon.RelayInfo, body []byte, stream bool) error {
	if health.observer == nil {
		return nil
	}
	if info.StreamStatus.IncompleteEnd() {
		return errors.New("incomplete upstream stream")
	}
	var reason string
	if stream {
		reason = upstreamhealth.CheckStream(body)
	} else {
		reason = upstreamhealth.CheckBody(body)
	}
	if reason != "" {
		return errors.New("invalid upstream response: " + reason)
	}
	return nil
}

type gatewayHealthRow struct {
	upstreamhealth.Report
	ChannelName     string  `json:"channel_name"`
	BaseWeight      float64 `json:"base_weight"`
	EffectiveWeight float64 `json:"effective_weight"`
}

// GatewayHealth returns only the public projection of each observed lane.
// Account fingerprints and request metadata stay out of the admin response.
func GatewayHealth(c *gin.Context) {
	ctx := c.Request.Context()
	routes := upstreamhealth.ActiveRoutes(ctx)
	if len(routes) == 0 {
		common.ApiSuccess(c, []gatewayHealthRow{})
		return
	}
	ids := make(map[int]bool)
	for _, route := range routes {
		ids[route.ChannelID] = true
	}
	channels, err := model.GetChannelsByIds(slices.Collect(maps.Keys(ids)))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, healthRows(ctx, routes, channels))
}

func healthRows(ctx context.Context, routes []upstreamhealth.Route, channels []*model.Channel) []gatewayHealthRow {
	byID := make(map[int]*model.Channel, len(channels))
	for _, channel := range channels {
		byID[channel.Id] = channel
	}
	candidates := make([]upstreamhealth.Candidate, 0, len(routes))
	for _, route := range routes {
		if channel := byID[route.ChannelID]; channel != nil {
			candidates = append(candidates, service.HealthCandidate(nil, channel, route))
		}
	}
	rows := make([]gatewayHealthRow, 0, len(candidates))
	for _, report := range upstreamhealth.Reports(ctx, candidates, true) {
		channel := byID[report.ChannelID]
		base := service.HealthBaseWeight(channel, report.Model)
		rows = append(rows, gatewayHealthRow{report, channel.Name, base, base * report.Multiplier})
	}
	slices.SortFunc(rows, func(left, right gatewayHealthRow) int {
		return cmp.Or(cmp.Compare(left.ChannelID, right.ChannelID), cmp.Compare(left.Model, right.Model), cmp.Compare(left.Protocol, right.Protocol))
	})
	return rows
}
