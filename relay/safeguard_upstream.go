package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	hostdto "github.com/186526/new-api/dto"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/pkg/billingexpr"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/safeguard"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/186526/new-api/setting/safeguard_setting"

	"github.com/gin-gonic/gin"
)

// The safeguard package judges tool calls but cannot send its own request:
// relay already imports service, so service cannot import relay. The two
// senders are registered here, from the side that owns the adaptors and the
// billing session, exactly as relayconvert takes its media resolver.
func init() {
	safeguard.SetTransports(relaySafeguardChat, relaySafeguardSystemOne)
	middleware.RegisterIntentTransport(func(ctx context.Context, c *gin.Context, policy gatewaypolicy.Policy, raw []byte) ([]byte, error) {
		judge := safeguard_setting.Policy{Backend: safeguard_setting.BackendSystemOne, SysoneModel: policy.IntentModel, SysoneGroup: policy.IntentGroup}
		return relaySystemOneDecision(ctx, c, judge, raw)
	})
}

// relaySafeguardChat runs the LLM judge's Chat completion on the channel that
// serves policy.Model in policy.Group, and answers the upstream body. The body
// uses the request's own Gin context, so the judge is billed and attributed to
// the caller like any other request that caller makes.
func relaySafeguardChat(ctx context.Context, ginCtx *gin.Context, policy safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
	callCtx, restore, err := enterSafeguardUpstream(ctx, ginCtx, policy, request.Model, int(relayconstant.RelayModeChatCompletions))
	if err != nil {
		return nil, err
	}
	defer restore()
	body, apiErr := runSafeguardTextRound(callCtx, request, safeguard.NoBilling(ctx))
	if apiErr != nil {
		return nil, safeguardUpstreamError("chat", apiErr)
	}
	return body, nil
}

// relaySafeguardSystemOne runs the System One judge on the channel that serves
// policy.Model, forwarding the body the safeguard package built. The body is
// validated with relay.ValidateSystemOneBody before the upstream sees it, so a
// malformed judge request is reported here rather than as a distant 422.
func relaySafeguardSystemOne(ctx context.Context, ginCtx *gin.Context, policy safeguard_setting.Policy, body []byte) ([]byte, error) {
	return relaySystemOneDecision(ctx, ginCtx, policy, body)
}

func relaySystemOneDecision(ctx context.Context, ginCtx *gin.Context, policy safeguard_setting.Policy, body []byte) ([]byte, error) {
	if problems := ValidateSystemOneBody(body, false, false); len(problems) > 0 {
		return nil, fmt.Errorf("safeguard: systemone body rejected: %s", systemOneValidationSummary(problems))
	}
	if ginCtx == nil {
		return nil, safeguard.ErrNoGinContext
	}
	callCtx := decisionChild(ctx, ginCtx, "/v1/systemone")
	// Older deployments use arbitrary names for private System One judges.
	callCtx.Set("decision_internal_systemone", true)
	answer, err := runInternalDecision(callCtx, decision.SystemOne, body, safeguardSelectGroup(ginCtx, policy))
	if err != nil {
		return nil, err
	}
	// The safeguard package maps this answer; a body it cannot read is a failed
	// judgement, so a JSON syntax error is reported here instead of a verdict.
	if !json.Valid(answer) {
		return nil, errors.New("safeguard: systemone answered invalid JSON")
	}
	return answer, nil
}

// enterSafeguardUpstream selects the judge's channel and installs it on a
// shallow copy of the caller's context: the copy carries the same identity and
// token, while the request's own context keeps what the relay request put there.
// restore puts the original context back so a retry of the main request is not
// judged twice or charged twice.
func enterSafeguardUpstream(ctx context.Context, ginCtx *gin.Context, policy safeguard_setting.Policy, modelName string, relayMode int) (*gin.Context, func(), error) {
	if ginCtx == nil {
		return nil, nil, safeguard.ErrNoGinContext
	}
	original := ginCtx.Request
	callCtx, callConstraints := judgingContext(ctx, ginCtx)
	requestPath := safeguardRequestPath(relayMode)
	callConstraints.AddFilter(hostdto.ChannelFilter{Kind: hostdto.FilterRequestPath, RequestPath: requestPath})
	common.SetContextKey(callCtx, constant.ContextKeyChannelConstraints, callConstraints)
	selected, selectedGroup, selectErr := service.SelectChannelForRequest(callCtx, modelName, &service.RetryParam{
		Ctx: callCtx, ModelName: modelName, TokenGroup: safeguardSelectGroup(ginCtx, policy), RequestPath: requestPath,
	})
	if selectErr != nil {
		return nil, nil, selectChannelFailure(selectErr)
	}
	if selectedGroup != "" {
		common.SetContextKey(callCtx, constant.ContextKeyUsingGroup, selectedGroup)
	}
	if apiErr := middleware.SetupContextForSelectedChannel(callCtx, selected, modelName); apiErr != nil {
		return nil, nil, safeguardUpstreamError("select", apiErr)
	}
	common.SetContextKey(callCtx, constant.ContextKeyOriginalModel, modelName)
	// GenRelayInfo reads the relay mode from this key; without it the judge would
	// be an unknown-mode request and the adaptor would build no upstream URL.
	callCtx.Set("relay_mode", relayMode)
	restore := func() {
		callCtx.Request = original
	}
	return callCtx, restore, nil
}

func judgingContext(ctx context.Context, ginCtx *gin.Context) (*gin.Context, *hostdto.ChannelConstraints) {
	callCtx := ginCtx.Copy()
	callCtx.Request = ginCtx.Request.Clone(ctx)
	service.BeginGatewayBudgetChild(callCtx)
	// The copy inherits the caller's keys, and the ones the distributor set for
	// the request being judged — the pinned channel above all — would make the
	// judge land on that channel instead of one serving the judge's model.
	for _, key := range safeguardInheritedKeys {
		delete(callCtx.Keys, key)
	}
	constraints := service.GetChannelConstraints(ginCtx)
	callConstraints := &hostdto.ChannelConstraints{Pins: slices.Clone(constraints.Pins)}
	for _, filter := range constraints.Filters {
		if filter.Kind != hostdto.FilterRequestPath {
			callConstraints.AddFilter(filter)
		}
	}
	return callCtx, callConstraints
}

// safeguardInheritedKeys are the request-scoped keys the judge's copy must not
// carry: body storage, the selected channel, auto-group and affinity state.
var safeguardInheritedKeys = []string{
	common.KeyBodyStorage, common.KeyRawBodyStorage, common.KeyRequestBody,
	string(constant.ContextKeyAutoGroup), string(constant.ContextKeyAutoGroupIndex),
	string(constant.ContextKeyAutoGroupRetryIndex), string(constant.ContextKeyChannelId),
	string(constant.ContextKeyChannelName), string(constant.ContextKeyChannelType),
	string(constant.ContextKeyChannelKey), string(constant.ContextKeyChannelBaseUrl),
	string(constant.ContextKeyChannelIsMultiKey), string(constant.ContextKeyChannelMultiKeyIndex),
	string(constant.ContextKeyChannelModelMapping), string(constant.ContextKeyChannelStatusCodeMapping),
	"api_version", "region", "model_mapping", "channel_affinity_cache_key",
	"channel_affinity_log_info", "channel_affinity_meta", "channel_affinity_retry_offset",
	"channel_affinity_skip_retry_on_failure",
}

// safeguardSelectGroup answers the group a judgement selects in: the token's
// own group unless an administrator pinned one for the judge.
func safeguardSelectGroup(ginCtx *gin.Context, policy safeguard_setting.Policy) string {
	if _, group := policy.Selected(); group != "" {
		return group
	}
	if group := common.GetContextKeyString(ginCtx, constant.ContextKeyTokenGroup); group != "" {
		return group
	}
	return common.GetContextKeyString(ginCtx, constant.ContextKeyUsingGroup)
}

// safeguardRequestPath names the path a judgement is routed under: the
// request-path filter decides which channels may serve it.
func safeguardRequestPath(relayMode int) string {
	if relayMode == int(relayconstant.RelayModeSystemOne) {
		return relaycommon.SystemOneUpstreamRequestPath("/v1/systemone")
	}
	return "/v1/chat/completions"
}

// runSafeguardTextRound runs one buffered Chat round through TextHelper. A
// buffered writer keeps the judge's answer out of the caller's response.
// skipBilling is set for the administrator self-test: the round is still
// prepared and sent, but no token reservation is made. TextHelper then runs
// through a writer whose context carries the same no-billing marker, which
// suppresses settlement.
func runSafeguardTextRound(c *gin.Context, request *dto.GeneralOpenAIRequest, skipBilling bool) ([]byte, *types.NewAPIError) {
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, request, nil)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	body, err := common.Marshal(request)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	if !skipBilling {
		if apiErr := PrepareRequestBilling(c, info); apiErr != nil {
			service.RefundRequestBilling(c, info)
			return nil, apiErr
		}
	}
	restoreBody, err := installRequestBody(c, body)
	if err != nil {
		refundSafeguardRound(c, info, skipBilling)
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer restoreBody()
	buffered := newBufferedResponseWriter(c.Writer, 0)
	c.Writer = buffered
	info.BillingRequestInput = &billingexpr.RequestInput{Body: body, Headers: info.RequestHeaders}
	apiErr := TextHelper(c, info)
	c.Writer = buffered.ResponseWriter
	if apiErr != nil {
		refundSafeguardRound(c, info, skipBilling)
		return nil, apiErr
	}
	return buffered.Bytes(), nil
}

// refundSafeguardRound releases the pre-charge of a round that never settled,
// so a failed judgement does not spend the caller's quota.
func refundSafeguardRound(c *gin.Context, info *relaycommon.RelayInfo, skipBilling bool) {
	if !skipBilling {
		service.RefundRequestBilling(c, info)
	}
}

// safeguardUpstreamError turns an adaptor or billing fault into the error the
// safeguard package logs; the judgement then reports unavailable and the relay
// request goes on unjudged rather than failing over a diagnostic.
func safeguardUpstreamError(stage string, apiErr *types.NewAPIError) error {
	if apiErr == nil {
		return nil
	}
	return fmt.Errorf("safeguard: %s round failed: %s", stage, apiErr.Error())
}

// selectChannelFailure answers a channel-selection refusal as an error.
func selectChannelFailure(selectErr *service.ChannelSelectError) error {
	if selectErr == nil {
		return errors.New("safeguard: channel selection failed")
	}
	message := selectErr.Message
	if message == "" && selectErr.MessageID != "" {
		message = selectErr.MessageID
	}
	return fmt.Errorf("safeguard: no judging channel: %s", message)
}
