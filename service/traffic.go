package service

import (
	"fmt"
	"slices"

	"github.com/186526/new-api/model"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
)

// Derive the cohort from the original principal. Route rewrites must not
// allow one identity to inherit another user's allocation.
func trafficExperiment(ctx *gin.Context, mode, group, modelName string) (gatewaypolicy.TrafficExperiment, bool) {
	policy := gatewaypolicy.Get()
	if !policy.Enabled || len(policy.Experiments) == 0 || ctx == nil || ctx.Request == nil || !gatewayRequestPath(ctx.Request.URL.Path) {
		return gatewaypolicy.TrafficExperiment{}, false
	}
	principal := originalSessionPrincipal(ctx)
	if principal.user <= 0 || principal.token <= 0 {
		return gatewaypolicy.TrafficExperiment{}, false
	}
	for _, rule := range policy.Experiments {
		if rule.Mode != mode || rule.Model != modelName || rule.Percent <= 0 ||
			rule.Group != "" && rule.Group != group || rule.UserID > 0 && rule.UserID != principal.user ||
			rule.TokenID > 0 && rule.TokenID != principal.token {
			continue
		}
		session := ctx.GetString("gateway_scoped_session")
		if mode == "mirror" && session == "" {
			continue
		}
		key := fmt.Sprintf("experiment:%q:%d:%d:%q:%s", rule.Version, principal.user, principal.token, group, session)
		return rule, sampleBucket(key) < rule.Percent
	}
	return gatewaypolicy.TrafficExperiment{}, false
}

func assignedCanary(param *RetryParam, group string) int {
	if param.GetRetry() != 0 || len(param.AttemptedChannelIDs) > 0 {
		return 0
	}
	rule, selected := trafficExperiment(param.Ctx, "canary", group, param.ModelName)
	if selected {
		return rule.ChannelID
	}
	return 0
}

// The weighting callback sees a single eligible priority after pins,
// affinity and permission checks. A missing or paused target changes nothing.
func preferCanary(channels []*model.Channel, factors map[int]float64, target int) {
	if target == 0 || factors[target] <= 0 {
		return
	}
	match := slices.IndexFunc(channels, func(channel *model.Channel) bool { return channel != nil && channel.Id == target })
	if match < 0 {
		return
	}
	if channels[match].GetWeight() == 0 && slices.ContainsFunc(channels, func(channel *model.Channel) bool { return channel != nil && channel.GetWeight() > 0 }) {
		return
	}
	for id := range factors {
		if id != target {
			factors[id] = 0
		}
	}
}
