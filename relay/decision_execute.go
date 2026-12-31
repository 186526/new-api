package relay

import (
	"errors"
	"slices"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	host "github.com/186526/new-api/dto"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	media "github.com/186526/new-api/relay/decision"
	"github.com/186526/new-api/relay/helper"
	kit "github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	policy "github.com/186526/new-api/setting/decision_setting"
	"github.com/gin-gonic/gin"
)

type decisionRun struct {
	ctx                *gin.Context
	info               *relaycommon.RelayInfo
	input              *kit.DecisionRequest
	group              string
	noBilling, settled bool
	constraints        host.ChannelConstraints
	media              media.MediaBudget
	attempts           []gin.H
	provider, region   string
	noStore            bool
}

func decisionError(status int, err error) *types.NewAPIError {
	return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, status, types.ErrOptionWithSkipRetry())
}
func decisionInvalid(protocol string, err error) *types.NewAPIError {
	if protocol == kit.SystemOne {
		return decisionError(422, err)
	}
	return decisionError(400, err)
}

// ExecuteDecision is shared by HTTP and isolated internal calls. A single
// RelayInfo owns the reservation throughout all attempts.
func ExecuteDecision(ctx *gin.Context, protocol string, raw []byte, group string, noBilling bool) ([]byte, *types.NewAPIError) {
	input, err := kit.Parse(protocol, raw)
	if protocol == kit.SystemOne && (err != nil || common.IsSystemOneModel(input.Model)) {
		if problems := ValidateSystemOneBody(raw, HeadersEnabled(ctx.GetHeader(SystemOneLongContextHeader)), HeadersEnabled(ctx.GetHeader(SystemOneImagesHeader))); len(problems) > 0 {
			return nil, systemOneValidationRefusal(problems)
		}
	}
	if err != nil {
		return nil, decisionInvalid(protocol, err)
	}
	if group == "" {
		group = common.GetContextKeyString(ctx, constant.ContextKeyUsingGroup)
	}
	if group == "" {
		group = common.GetContextKeyString(ctx, constant.ContextKeyUserGroup)
	}
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, group)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, input.Model)
	ctx.Set("relay_mode", int(relayconstant.RelayModeSystemOne))
	info, err := relaycommon.GenRelayInfo(ctx, types.RelayFormat(protocol), &dto.SystemOneRequest{Model: input.Model, RawBody: raw}, nil)
	if err != nil {
		return nil, decisionError(400, err)
	}
	info.RelayMode = relayconstant.RelayModeSystemOne
	run := &decisionRun{ctx: ctx, info: info, input: input, group: group, noBilling: noBilling}
	original := service.GetChannelConstraints(ctx)
	run.constraints.Pins = slices.Clone(original.Pins)
	for _, filter := range original.Filters {
		if filter.Kind != host.FilterRequestPath {
			run.constraints.AddFilter(filter)
		}
	}
	defer common.SetContextKey(ctx, constant.ContextKeyChannelConstraints, original)
	body, failure := run.execute()
	service.CompleteGatewayRequest(ctx, info, failure == nil)
	return body, failure
}

func (run *decisionRun) execute() (body []byte, failure *types.NewAPIError) {
	defer func() {
		if !run.noBilling && !run.settled && run.info.Billing != nil {
			if failure == nil {
				service.RefundRequestBilling(run.ctx, run.info)
			} else {
				failure = RefundFailedRequestBilling(run.ctx, run.info, failure)
			}
		}
	}()
	name := run.input.Model
	options := policy.Get()
	alias, aliased := options.Aliases[name]
	if !options.Enabled && (run.input.Protocol != kit.SystemOne || !common.IsSystemOneModel(name)) {
		return nil, decisionError(400, errors.New("decision endpoint disabled"))
	}
	if !aliased {
		alias.Members = []policy.Member{{Model: name}}
	}
	if !middleware.DecisionTokenAllows(run.ctx, name) {
		return nil, decisionError(403, errors.New("decision model not authorized"))
	}
	original := run.ctx.GetString("decision_input_model")
	if original != "" && original != name && !middleware.DecisionModelAllowed(run.ctx, original) {
		return nil, decisionError(403, errors.New("decision rewrite not authorized"))
	}
	if aliased && !middleware.DecisionModelAllowed(run.ctx, name) {
		return nil, decisionError(403, errors.New("decision alias not authorized"))
	}
	retryLimit := common.RetryTimes
	if hook, found := middleware.HookPolicyOf(run.ctx); found && hook.MaxRetries != nil {
		retryLimit = min(retryLimit, *hook.MaxRetries)
	}
	for _, member := range alias.Members {
		if !middleware.DecisionTokenAllows(run.ctx, member.Model) {
			continue
		}
		if run.provider != "" && !alias.Failover && member.Provider != "" && member.Provider != run.provider {
			continue
		}

		for len(run.attempts) <= retryLimit {
			if err := run.ctx.Request.Context().Err(); err != nil {
				return nil, decisionError(408, err)
			}
			if !alias.Failover && run.provider != "" {
				member.Provider = run.provider
			}
			ch, err := run.selectChannel(member)
			if err != nil {
				if failure == nil {
					failure = err
				}
				break
			}
			var retry bool
			body, retry, failure = run.attempt(ch, member.Model)
			if !retry || run.constraints.SuppressesRetry() || run.ctx.Request.Context().Err() != nil {
				return body, failure
			}
			run.constraints.AddFilter(host.ChannelFilter{Kind: host.FilterExcludedChannels, ExcludedChannelIDs: []int{ch.Id}})
		}

	}
	if failure == nil {
		failure = decisionError(403, errors.New("no authorized decision target"))
	}
	return nil, failure
}
func (run *decisionRun) selectChannel(member policy.Member) (*model.Channel, *types.NewAPIError) {
	ctx := run.ctx
	filters := run.constraints
	filters.Filters = slices.Clone(filters.Filters)
	filters.AddFilter(host.ChannelFilter{Kind: host.FilterDecision, AllowLegacyDecision: ctx.GetBool("decision_internal_systemone"), DecisionProvider: member.Provider, DecisionRegion: run.region, DecisionNoStore: run.noStore})
	common.SetContextKey(ctx, constant.ContextKeyChannelConstraints, &filters)
	selected, group, failure := service.SelectChannelForRequest(ctx, member.Model, &service.RetryParam{Ctx: ctx, ModelName: member.Model, TokenGroup: run.group, Retry: common.GetPointer(0)})
	if failure != nil && failure.StatusCode == 403 {
		return nil, decisionError(403, errors.New("decision channel not authorized"))
	}
	if failure != nil || selected == nil {
		if !common.KnownDecision(member.Model) {
			return nil, decisionError(400, errors.New("model is not served by a decision endpoint"))
		}
		return nil, decisionError(503, errors.New("no available decision channel"))
	}
	if group == "" {
		group = run.group
	}
	if _, pinned, _ := filters.ResolvedPin(); pinned && !model.IsChannelEnabledForGroupModel(group, member.Model, selected.Id) {
		return nil, decisionError(403, errors.New("channel not authorized for model"))
	}
	run.info.UsingGroup = group
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, group)
	if err := middleware.SetupContextForSelectedChannel(ctx, selected, member.Model); err != nil {
		return nil, err
	}
	return selected, nil
}
func (run *decisionRun) attempt(ch *model.Channel, name string) ([]byte, bool, *types.NewAPIError) {
	info, ctx := run.info, run.ctx
	info.RetryIndex = len(run.attempts)
	info.OriginModelName = name
	info.InitChannelMeta(ctx)
	cfg := info.ChannelSetting.Decision
	target, ok := common.LegacyDecisionTarget(ch.Type, name, cfg, ctx.GetBool("decision_internal_systemone"))
	if !ok {
		return nil, false, decisionError(400, errors.New("unsupported decision provider"))
	}
	info.UpstreamModelName = name
	if err := helper.ModelMappedHelper(ctx, info, nil); err != nil {
		return nil, false, decisionError(400, err)
	}
	info.OriginModelName = run.input.Model
	info.RequestURLPath = target.Path
	run.provider = target.Provider
	if cfg != nil && run.region == "" {
		run.region = cfg.Region
	}
	run.noStore = cfg == nil || !cfg.Store
	ctx.Set("decision_model", name)
	ctx.Set("decision_provider", target.Provider)
	ctx.Set("decision_channel_id", ch.Id)
	log := gin.H{"model": info.UpstreamModelName, "provider": target.Provider, "protocol": target.Protocol, "channel_id": ch.Id}
	run.attempts = append(run.attempts, log)
	ctx.Set("decision_audit", gin.H{"model": info.UpstreamModelName, "provider": target.Provider, "protocol": target.Protocol, "attempts": run.attempts})
	caps := decisionCapabilities(info, target, name)
	converted, err := kit.Convert(run.input, caps)
	if err != nil {
		return nil, false, decisionInvalid(run.input.Protocol, err)
	}
	log["diagnostics"] = converted.Diagnostics
	return run.submit(target, converted, log)
}
func decisionCapabilities(info *relaycommon.RelayInfo, target common.DecisionTarget, name string) kit.DecisionCapabilities {
	caps := kit.DecisionCapabilities{Protocol: target.Protocol, Provider: target.Provider, Model: info.UpstreamModelName, MaxImages: info.ChannelSetting.ImageLimitForModel(info.UpstreamModelName, name)}
	if target.Provider == "cloudflare" && strings.Contains(caps.Model, "clef") {
		caps.Model = caps.Model[strings.LastIndex(caps.Model, "/")+1:]
	}
	cfg := info.ChannelSetting.Decision
	if cfg == nil {
		return caps
	}
	caps.Loss = cfg.Loss
	caps.Store = cfg.Store
	caps.AllowWeb = cfg.AllowWeb
	limits := common.DecisionModelLimits(info.ChannelSetting, name, info.UpstreamModelName)
	caps.MaxQuestions, caps.MaxImages, caps.Context = limits.MaxQuestions, limits.MaxImages, limits.Context
	caps.QuestionTypes, caps.Media = limits.QuestionTypes, limits.Media
	if slices.Contains(caps.Media, "pdf") {
		caps.Media = append(slices.Clone(caps.Media), "document")
	}
	return caps
}
