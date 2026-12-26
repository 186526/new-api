package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	hostdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"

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
	model, _ := policy.Selected()
	request := &dto.SystemOneRequest{Model: model, RawBody: json.RawMessage(body)}
	callCtx, restore, err := enterSafeguardUpstream(ctx, ginCtx, policy, model, int(relayconstant.RelayModeSystemOne))
	if err != nil {
		return nil, err
	}
	defer restore()
	answer, apiErr := runSafeguardSystemOneRound(callCtx, request, body, safeguard.NoBilling(ctx))
	if apiErr != nil {
		return nil, safeguardUpstreamError("systemone", apiErr)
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
	callCtx := ginCtx.Copy()
	callCtx.Request = original.Clone(ctx)
	service.BeginGatewayBudgetChild(callCtx)
	// The copy inherits the caller's keys, and the ones the distributor set for
	// the request being judged — the pinned channel above all — would make the
	// judge land on that channel instead of one serving the judge's model.
	for _, key := range safeguardInheritedKeys {
		delete(callCtx.Keys, key)
	}
	requestPath := safeguardRequestPath(relayMode)
	constraints := service.GetChannelConstraints(ginCtx)
	callConstraints := &hostdto.ChannelConstraints{Pins: slices.Clone(constraints.Pins)}
	for _, filter := range constraints.Filters {
		if filter.Kind != hostdto.FilterRequestPath {
			callConstraints.AddFilter(filter)
		}
	}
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

// runSafeguardSystemOneRound forwards one System One body the way
// SystemOneHelper does: model mapping, the upstream path, the adaptor, and
// settlement on the caller's billing session.
func runSafeguardSystemOneRound(c *gin.Context, request *dto.SystemOneRequest, rawBody []byte, skipBilling bool) ([]byte, *types.NewAPIError) {
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatSystemOne, request, nil)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	info.InitChannelMeta(c)
	info.RequestURLPath = relaycommon.SystemOneUpstreamRequestPath("/v1/systemone")
	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return nil, types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if !skipBilling {
		if apiErr := PrepareRequestBilling(c, info); apiErr != nil {
			service.RefundRequestBilling(c, info)
			return nil, apiErr
		}
	}
	answer, apiErr := sendSafeguardSystemOne(c, info, rawBody)
	if apiErr != nil {
		return nil, refundSystemOneRound(c, info, skipBilling, apiErr)
	}
	if !skipBilling {
		service.PostTextConsumeQuota(c, info, systemOneUsage(answer), nil)
	}
	return answer, nil
}

// sendSafeguardSystemOne maps the model onto the channel's upstream name and
// runs the adaptor exactly as SystemOneHelper does.
func sendSafeguardSystemOne(c *gin.Context, info *relaycommon.RelayInfo, rawBody []byte) ([]byte, *types.NewAPIError) {
	jsonData, err := buildSystemOneRequestBody(rawBody, info.OriginModelName, info.UpstreamModelName)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	outbound, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer closer.Close()
	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return nil, types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)
	resp, err := adaptor.DoRequest(c, info, outbound)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	httpResp, ok := resp.(*http.Response)
	if !ok || httpResp == nil {
		return nil, types.NewOpenAIError(errors.New("invalid http response"), types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return nil, systemOneFailure(c, httpResp, c.GetString("status_code_mapping"))
	}
	answer, err := readSystemOneSuccessBody(httpResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	return answer, nil
}

// refundSystemOneRound releases the reservation of a round that produced no
// answer, so a failed judgement is never charged.
func refundSystemOneRound(c *gin.Context, info *relaycommon.RelayInfo, noBilling bool, apiErr *types.NewAPIError) *types.NewAPIError {
	if !noBilling {
		service.RefundRequestBilling(c, info)
	}
	return apiErr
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
