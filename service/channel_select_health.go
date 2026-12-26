package service

import (
	"context"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/antigravity/modelname"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/upstreamhealth"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/reasoning"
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
	if policy.contract != "" || !upstreamhealth.Enabled() {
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
	weights := healthWeights(param.Ctx, param.ModelName, protocol)
	return weights.Choose(group, param.ModelName, retry, filters)
}

func healthWeights(c *gin.Context, name, protocol string) model.ChannelWeighting {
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
