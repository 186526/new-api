package service

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/dto"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relay/channel/antigravity/modelname"
	relayconstant "github.com/186526/new-api/relay/constant"
	kitdto "github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/upstreamhealth"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/186526/new-api/setting/reasoning"
	"github.com/gin-gonic/gin"
)

// HealthProtocol identifies the route before conversion, so a protocol
// failure affects only the clients taking that path through the channel.
func HealthProtocol(path string) string {
	path = common.NormalizeRelayPath(path)
	switch path {
	case "/v1/messages":
		return types.RelayFormatClaude
	case "/responses", "/v1/responses":
		return types.RelayFormatOpenAIResponses
	case "/v1/chat/completions", "/v1/completions":
		return string(types.RelayFormatOpenAI)
	}
	if relayconstant.Path2RelayMode(path) == relayconstant.RelayModeGemini && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")) {
		return types.RelayFormatGemini
	}
	return ""
}

func HealthModel(channelType int, name string) string {
	name = reasoning.BaseModelName(name)
	if channelType == constant.ChannelTypeAntigravity {
		return modelname.Collapse(name)
	}
	return name
}

func (policy webSearchGroupPolicy) selectForRequest(param *RetryParam, group string, retry int, filters []dto.ChannelFilter) (*model.Channel, error) {
	if policy.contract != "" {
		return policy.selectChannel(group, param.ModelName, retry, filters)
	}
	target := assignedCanary(param, group)
	if target == 0 && !upstreamhealth.Enabled() {
		return policy.selectChannel(group, param.ModelName, retry, filters)
	}
	path := param.RequestPath
	if path == "" && param.Ctx.Request != nil {
		path = param.Ctx.Request.URL.Path
	}
	protocol := HealthProtocol(path)
	if protocol == "" {
		return policy.selectChannel(group, param.ModelName, retry, filters)
	}
	if target == 0 && !gatewaypolicy.Get().HealthEWMA {
		return healthWeights(param.Ctx, param.ModelName, protocol).Choose(group, param.ModelName, retry, filters)
	}
	return healthDraw{param: param, group: group, protocol: protocol, target: target}.choose(retry, filters)
}

type healthDraw struct {
	param           *RetryParam
	group, protocol string
	target          int
}

func (selection healthDraw) choose(retry int, filters []dto.ChannelFilter) (*model.Channel, error) {
	param := selection.param
	ctx := context.Background()
	if param.Ctx.Request != nil {
		ctx = param.Ctx.Request.Context()
	}
	exclusions := slices.Clone(filters)
	for {
		reports := make(map[int]upstreamhealth.Report)
		var paused []int
		draw := model.ChannelWeighting(func(channels []*model.Channel) map[int]float64 {
			factors := selectionWeights(param.Ctx, param.ModelName, selection.protocol, reports)(channels)
			for id, factor := range factors {
				if factor == 0 {
					paused = append(paused, id)
				}
			}
			preferCanary(channels, factors, selection.target)
			return factors
		})
		channel, err := draw.Choose(selection.group, param.ModelName, retry, exclusions)
		if err != nil || channel == nil && len(paused) == 0 {
			return channel, err
		}
		if channel != nil {
			if reports[channel.Id].AcquireProbe(ctx) {
				return channel, nil
			}
			paused = append(paused, channel.Id)
		}
		// Recompute the priority bucket after excluding paused channels. Never
		// reuse the previous priority's report or remove caller restrictions.
		exclusions = append(exclusions, dto.ChannelFilter{Kind: dto.FilterExcludedChannels, ExcludedChannelIDs: paused})
	}
}

func healthWeights(c *gin.Context, name, protocol string) model.ChannelWeighting {
	return selectionWeights(c, name, protocol, nil)
}

func selectionWeights(c *gin.Context, name, protocol string, reports map[int]upstreamhealth.Report) model.ChannelWeighting {
	return func(channels []*model.Channel) map[int]float64 {
		candidates := make([]upstreamhealth.Candidate, 0, len(channels))
		for _, channel := range channels {
			if channel == nil {
				continue
			}
			route := upstreamhealth.Route{ChannelID: channel.Id, Model: mappedHealthModel(channel, name), Protocol: protocol}
			candidates = append(candidates, HealthCandidate(c, channel, route))
		}
		ctx := context.Background()
		if c.Request != nil {
			ctx = c.Request.Context()
		}
		weights := make(map[int]float64, len(channels))
		for _, report := range upstreamhealth.Reports(ctx, candidates, false) {
			if reports != nil {
				reports[report.ChannelID] = report
			}
			weights[report.ChannelID] = report.Multiplier
		}
		return weights
	}
}

func mappedHealthModel(channel *model.Channel, name string) string {
	mapped := resolveProbeModel(channel, name)
	if mapped == name {
		mapped = resolveProbeModel(channel, reasoning.BaseModelName(name))
	}
	return HealthModel(channel.Type, mapped)
}

// HealthBaseWeight reports the unfiltered priority bucket. A zero-weight
// channel can still be picked when all its remaining peers also weigh zero.
func HealthBaseWeight(channel *model.Channel, upstream string) float64 {
	if !common.MemoryCacheEnabled || channel.GetWeight() > 0 {
		return model.ChannelBaseWeight(uint(channel.GetWeight()), common.MemoryCacheEnabled, false)
	}
	var aliases []string
	for _, name := range channel.GetModels() {
		if mappedHealthModel(channel, name) == upstream {
			aliases = append(aliases, name)
		}
	}
	for _, group := range channel.GetGroups() {
		peers, _ := model.EnabledChannelRouteAbilities(group, aliases, true)
		for _, peer := range peers {
			if peer.Priority == channel.GetPriority() && peer.Weight > 0 {
				return 0
			}
		}
	}
	return model.ChannelBaseWeight(0, true, true)
}

// A key is picked after selection. An account's allowance can influence the
// draw only where the account and ledger are already known.
func HealthCandidate(c *gin.Context, channel *model.Channel, route upstreamhealth.Route) upstreamhealth.Candidate {
	candidate := upstreamhealth.Candidate{Route: route}
	if channel.ChannelInfo.IsMultiKey {
		return candidate
	}
	var settings kitdto.ChannelSettings
	if channel.Setting != nil && *channel.Setting != "" && common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
		return candidate
	}
	switch channel.Type {
	case constant.ChannelTypeMistral:
		candidate.Ledger = healthLedger(c, settings)
		if candidate.Ledger == "" {
			return candidate
		}
	case constant.ChannelTypeOpenAI:
		if settings.BalanceSource != kitdto.BalanceSourceCommandCode {
			return candidate
		}
	case constant.ChannelTypeAntigravity:
	default:
		return candidate
	}
	candidate.Account = QuotaAccount(channel)
	return candidate
}

// QuotaAccount remains stable when an OAuth access token is refreshed.
func QuotaAccount(channel *model.Channel) string {
	if channel.ChannelInfo.IsMultiKey {
		return ""
	}
	key := strings.TrimSpace(channel.Key)
	if channel.Type == constant.ChannelTypeAntigravity {
		credential, err := ParseAntigravityOAuthKey(key)
		if err != nil {
			return ""
		}
		key = credential.RefreshToken
	} else if strings.Contains(key, "\n") {
		return ""
	}
	return upstreamhealth.Account(key)
}

var healthVibeRelease = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func healthLedger(c *gin.Context, settings kitdto.ChannelSettings) string {
	if settings.PassThroughBodyEnabled || model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return ""
	}
	vibe := false
	if c != nil && c.Request != nil {
		agent := strings.TrimPrefix(c.Request.UserAgent(), "mistral-client-python/")
		version, declared := strings.CutPrefix(agent, constant.MistralVibeUserAgentPrefix)
		vibe = declared && healthVibeRelease.MatchString(version)
	}
	if ledger, pinned := settings.PinsLedger(); pinned {
		if ledger == kitdto.LedgerVibe && c != nil && !vibe {
			return ""
		}
		return string(ledger)
	}
	if !vibe || settings.MistralBillingLedger == "" && !settings.UsesMistralVibeAttribution() {
		return MistralBudgetScopeAPI
	}
	// Auto Vibe clients may be in the adaptor's 402 failover window.
	return ""
}
