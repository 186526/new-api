package service

import (
	"encoding/base64"
	"strconv"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/billingexpr"
	"github.com/186526/new-api/pkg/hookjs"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	hosttypes "github.com/186526/new-api/types"

	"github.com/gin-gonic/gin"
)

// attachSafeguardVerdict copies the automatic safeguard judgement the retry
// loop stored on the request's context into the consume log, so an annotated
// or blocked answer can be audited afterwards. relay imports service, so the
// copy is read through the context member instead of calling relay.
func attachSafeguardVerdict(ctx *gin.Context, other *model.LogOther) {
	if ctx == nil || other == nil {
		return
	}
	stored, found := ctx.Get("newapi_safeguard_classifier_verdict")
	if !found {
		return
	}
	if record, ok := stored.(interface{ LogFields() map[string]any }); ok {
		other.SetPublic("newapi_safeguard_classifier", record.LogFields())
		return
	}
	other.SetPublic("newapi_safeguard_classifier", stored)
}

// attachHookObservation copies the note a stream observation wrote onto the
// request's context into the consume log. A Hook that only observed writes
// nothing, so the member only appears when a script asked for it. The tags
// stay under admin_info so a non-admin log view never shows them.
func attachHookObservation(ctx *gin.Context, other *model.LogOther) {
	if ctx == nil || other == nil {
		return
	}
	note, found := ctx.Get(hookjs.ContextKeyObservation)
	if found {
		if text, ok := note.(string); ok && text != "" {
			other.SetPublic("newapi_hook_observation", text)
		}
	}
	tags, found := ctx.Get(hookjs.ContextKeyObservationTags)
	if !found {
		return
	}
	if values, ok := tags.(map[string]string); ok && len(values) > 0 {
		other.SetAdmin("newapi_hook_observation_tags", values)
	}
}

// attachQuotaSaturationToOther nests a quota saturation marker under
// other.admin_info.quota_saturation. Nesting under admin_info makes it
// admin-only for free, since model.formatUserLogs strips the whole admin_info
// object for non-admin viewers. Creates admin_info if absent. No-op when the
// clamp is nil (the common case: no saturation happened).
func attachQuotaSaturationToOther(other *model.LogOther, clamp *common.QuotaClamp) {
	if clamp == nil || other == nil {
		return
	}
	other.SetAdmin("quota_saturation", clamp.AuditMap())
}

// attachQuotaSaturation records the request's quota clamp (if any) onto the
// consume log's other.admin_info and emits a request-correlated backend audit
// line. Called right before RecordConsumeLog on the text/audio/wss paths.
func attachQuotaSaturation(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil {
		return
	}
	clamp := relayInfo.QuotaClamp
	if clamp == nil {
		return
	}
	attachQuotaSaturationToOther(other, clamp)
	logger.LogWarn(ctx, common.LogText("quota saturation on consume log: op=%s kind=%s original=%g clamped=%d user=%d model=%s",
		clamp.Op, clamp.Kind, clamp.Original, clamp.Clamped, relayInfo.UserId, relayInfo.GetBillingModelName()))
}

func appendRequestPath(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if other == nil {
		return
	}
	if ctx != nil && ctx.Request != nil && ctx.Request.URL != nil {
		if path := ctx.Request.URL.Path; path != "" {
			other.SetPublic("request_path", path)
			return
		}
	}
	if relayInfo != nil && relayInfo.RequestURLPath != "" {
		path := relayInfo.RequestURLPath
		if idx := strings.Index(path, "?"); idx != -1 {
			path = path[:idx]
		}
		other.SetPublic("request_path", path)
	}
}

// AppendRelayLogAdminInfo records relay routing and conversion diagnostics in
// the admin-only scope shared by successful and failed request logs.
func AppendRelayLogAdminInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if ctx == nil || other == nil {
		return
	}
	other.SetAdmin("use_channel", ctx.GetStringSlice("use_channel"))
	appendGatewayDiagnostics(ctx, relayInfo, other, false)
	if ctx != nil {
		if audit, ok := ctx.Get("decision_audit"); ok {
			other.SetAdmin("decision", audit)
		}
	}
	if relayInfo != nil {
		if billingModel := relayInfo.GetBillingModelName(); billingModel != "" && billingModel != relayInfo.OriginModelName {
			other.SetAdmin("billing_model", billingModel)
		}
		if diagnostics := relayInfo.ConversionDiagnostics(); len(diagnostics) > 0 {
			other.SetAdmin("conversion_diagnostics", diagnostics)
		}
		if relayInfo.ConversionDiagnosticsTruncated() {
			other.SetAdmin("conversion_diagnostics_truncated", true)
		}
		appendRequestShapeAdminInfo(relayInfo, other)
	}
	if common.GetContextKeyBool(ctx, constant.ContextKeyChannelIsMultiKey) {
		other.SetAdmin("is_multi_key", true)
		other.SetAdmin("multi_key_index", common.GetContextKeyInt(ctx, constant.ContextKeyChannelMultiKeyIndex))
	}
	if common.GetContextKeyBool(ctx, constant.ContextKeyLocalCountTokens) {
		other.SetAdmin("local_count_tokens", true)
	}

	AppendChannelAffinityAdminInfo(ctx, other)
	appendUpstreamWireAdminInfo(relayInfo, other)
	if events := RequestPolicy(ctx).Events(); len(events) > 0 {
		other.SetAdmin("request_policy", events)
	}
}

// appendRequestShapeAdminInfo publishes the shape probe the handlers recorded
// for this attempt. The zero RequestShape means no handler classified the
// attempt, so nothing is published and every lane that never calls
// RecordRequestShape keeps its log unchanged. The reason set is a closed
// bitmask, so the list cannot grow without a code change.
func appendRequestShapeAdminInfo(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil || other == nil {
		return
	}
	reasons := relayInfo.RequestShape.ReasonList()
	if len(reasons) == 0 {
		return
	}
	names := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		names = append(names, reason.String())
	}
	other.SetAdmin("request_shape", map[string]any{
		"plan":    relayInfo.RequestShape.Plan.String(),
		"reasons": names,
	})
}

// appendUpstreamWireAdminInfo records the connection phases of the successful
// upstream attempt. DNS, connect and TLS are durations; the body-written and
// first-byte values are offsets from the request start, so they can be compared
// directly with upstream_header_ms.
func appendUpstreamWireAdminInfo(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil || other == nil {
		return
	}
	if trace := relayInfo.UpstreamWireTrace; trace != nil {
		if !trace.DNSStart.IsZero() && !trace.DNSDone.IsZero() {
			other.SetAdmin("upstream_dns_ms", trace.DNSDone.Sub(trace.DNSStart).Milliseconds())
		}
		if !trace.ConnectStart.IsZero() && !trace.ConnectDone.IsZero() {
			other.SetAdmin("upstream_connect_ms", trace.ConnectDone.Sub(trace.ConnectStart).Milliseconds())
		}
		if !trace.TLSStart.IsZero() && !trace.TLSDone.IsZero() {
			other.SetAdmin("upstream_tls_ms", trace.TLSDone.Sub(trace.TLSStart).Milliseconds())
		}
		if !trace.BodyWritten.IsZero() {
			other.SetAdmin("upstream_body_written_ms", trace.BodyWritten.Sub(relayInfo.StartTime).Milliseconds())
		}
		if !trace.FirstByte.IsZero() {
			other.SetAdmin("upstream_first_byte_ms", trace.FirstByte.Sub(relayInfo.StartTime).Milliseconds())
		}
		if trace.ConnectAttempts > 0 {
			other.SetAdmin("upstream_connect_attempts", trace.ConnectAttempts)
		}
		if trace.ConnReused {
			other.SetAdmin("upstream_conn_reused", true)
		}
		if trace.RemoteAddr != "" {
			other.SetAdmin("upstream_remote_addr", trace.RemoteAddr)
		}
		if trace.Proto != "" {
			other.SetAdmin("upstream_http_proto", trace.Proto)
		}
	}
	if relayInfo.ClientCanceledUpstream {
		other.SetAdmin("client_canceled_upstream", true)
	}
	if len(relayInfo.UpstreamResponseHeaders) > 0 {
		other.SetAdmin("upstream_response_headers", relayInfo.UpstreamResponseHeaders)
		for key, value := range relayInfo.UpstreamResponseHeaders {
			if key != "x-envoy-upstream-service-time" && key != "x-kong-upstream-latency" {
				continue
			}
			parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				continue
			}
			if key == "x-envoy-upstream-service-time" {
				other.SetAdmin("upstream_envoy_service_ms", parsed)
			} else {
				other.SetAdmin("upstream_kong_latency_ms", parsed)
			}
		}
	}
}

func GenerateTextOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelRatio, groupRatio, completionRatio float64,
	cacheTokens int, cacheRatio float64, modelPrice float64, userGroupRatio float64) *model.LogOther {
	MarkRequestPolicySuccess(ctx, relayInfo.StreamStatus)
	other := model.NewLogOther()
	other.SetPublic("model_ratio", modelRatio)
	other.SetPublic("group_ratio", groupRatio)
	other.SetPublic("completion_ratio", completionRatio)
	other.SetPublic("cache_tokens", cacheTokens)
	other.SetPublic("cache_ratio", cacheRatio)
	other.SetPublic("model_price", modelPrice)
	other.SetPublic("user_group_ratio", userGroupRatio)
	other.SetPublic("frt", float64(relayInfo.FirstResponseTime.UnixMilli()-relayInfo.StartTime.UnixMilli()))
	attachSafeguardVerdict(ctx, other)
	attachHookObservation(ctx, other)
	if !relayInfo.UpstreamHeaderTime.IsZero() {
		other.SetPublic("upstream_header_ms", float64(relayInfo.UpstreamHeaderTime.UnixMilli()-relayInfo.StartTime.UnixMilli()))
		if relayInfo.FirstResponseTime.After(relayInfo.UpstreamHeaderTime) {
			other.SetAdmin("upstream_header_to_first_token_ms", relayInfo.FirstResponseTime.Sub(relayInfo.UpstreamHeaderTime).Milliseconds())
		}
	}
	if relayInfo.ReasoningEffort != "" {
		other.SetPublic("reasoning_effort", relayInfo.ReasoningEffort)
	}
	if relayInfo.IsModelMapped {
		other.SetPublic("is_model_mapped", true)
		other.SetPublic("upstream_model_name", relayInfo.UpstreamModelName)
	}

	isSystemPromptOverwritten := common.GetContextKeyBool(ctx, constant.ContextKeySystemPromptOverride)
	if isSystemPromptOverwritten {
		other.SetPublic("is_system_prompt_overwritten", true)
	}

	AppendRelayLogAdminInfo(ctx, relayInfo, other)
	for key, value := range hookAdminInfo(ctx) {
		other.SetAdmin(key, value)
	}
	AppendResponseModelLogInfo(relayInfo, other)
	appendRequestPath(ctx, relayInfo, other)
	appendRequestConversionChain(relayInfo, other)
	appendFinalRequestFormat(relayInfo, other)
	appendBillingInfo(relayInfo, other)
	appendParamOverrideInfo(relayInfo, other)
	appendStreamStatus(ctx, relayInfo, other)
	appendRequestObservation(relayInfo, other)
	appendContextCompaction(relayInfo, other)
	return other
}

// appendContextCompaction records under other.compaction the summary round a
// compact_20260112 edit spent. The round is settled inside this request, so the
// figure explains the charge instead of adding one.
func appendContextCompaction(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil || relayInfo.ContextCompaction == nil || other == nil {
		return
	}
	other.SetPublic("compaction", gin.H{
		"replaced_turns":    relayInfo.ContextCompaction.ReplacedTurns,
		"prompt_tokens":     relayInfo.ContextCompaction.PromptTokens,
		"completion_tokens": relayInfo.ContextCompaction.CompletionTokens,
	})
}

func AppendResponseModelLogInfo(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil || relayInfo.ResponseModel == nil || other == nil {
		return
	}
	observation := relayInfo.ResponseModel
	if observation.ReturnedModel == observation.RequestedModel &&
		(observation.UpstreamModel == "" || observation.UpstreamModel == observation.RequestedModel) &&
		(relayInfo.ChannelMeta == nil || !relayInfo.IsModelMapped) {
		return
	}
	other.SetPublic("response_model", *observation)
}

func appendParamOverrideInfo(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil || other == nil || len(relayInfo.ParamOverrideAudit) == 0 {
		return
	}
	other.SetPublic("po", relayInfo.ParamOverrideAudit)
}

// appendStreamStatus publishes how an upstream event stream this relay consumed
// ended. The gate is the status itself, not RelayInfo.IsStream: a lane that
// folds the stream into one JSON body for a non-streaming client builds the
// same status, and `IsStream` describes what the client asked for there, not
// what this relay read. Every lane that never built a status leaves the field
// out, which is the same output those lanes published before.
func appendStreamStatus(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil || other == nil || relayInfo.StreamStatus == nil {
		return
	}
	ss := relayInfo.StreamStatus
	if ss.EmptyFailure() {
		other.SetPublic("empty_failure", true)
		if waiveEmptyModelCharge(ctx, relayInfo) {
			other.SetPublic("model_charge_waived", true)
		}
	}
	resolveStreamUsageSource(ctx, ss)
	outcome := ss.OutcomeSnapshot()
	// The status is read through the same predicate the request policy and the
	// performance metrics use, so the log, the policy event and the health
	// sample of one request cannot say different things about it.
	status := "ok"
	if ss.IncompleteEnd() {
		status = "error"
	}
	streamInfo := map[string]any{
		"status":     status,
		"end_reason": string(ss.EndReason()),
	}
	if outcome.TerminalRequired {
		streamInfo["terminal_required"] = true
		streamInfo["missing_terminal"] = outcome.TerminalIncomplete()
	}
	if outcome.HandlingFailed {
		streamInfo["handling_failed"] = true
	}
	if outcome.HandlingFailedAfterDelivery {
		// The answer reached the client, so the stream is not an error; the
		// log still names the failure that followed it.
		streamInfo["handling_failed_after_delivery"] = true
	}
	if value := ss.ResponseOutcome(); value != "" {
		streamInfo["response_status"] = value
	}
	if endErr := ss.EndError(); endErr != nil {
		streamInfo["end_error"] = endErr.Error()
	}
	if ss.ErrorCount > 0 {
		streamInfo["error_count"] = ss.ErrorCount
		messages := make([]string, 0, len(ss.Errors))
		for _, e := range ss.Errors {
			messages = append(messages, e.Message)
		}
		streamInfo["errors"] = messages
	}
	appendStreamObservation(streamInfo, ss.Observation())
	other.SetPublic("stream_status", streamInfo)
}

// resolveStreamUsageSource names the count settlement actually billed with.
// A locally counted request bills the relay's own count even when an upstream
// frame also reported usage, so the local count wins.
func resolveStreamUsageSource(ctx *gin.Context, ss *relaycommon.StreamStatus) {
	if ctx != nil && common.GetContextKeyBool(ctx, constant.ContextKeyLocalCountTokens) {
		ss.SetUsageSource(relaycommon.StreamUsageSourceLocal)
		return
	}
	if ss.Observation().UpstreamUsage {
		ss.SetUsageSource(relaycommon.StreamUsageSourceUpstream)
	}
}

// appendStreamObservation adds the bounded observation. Every value is either
// a counter or one of the trusted constants the observation accepts, so no
// frame content reaches the log.
func appendStreamObservation(streamInfo map[string]any, observation relaycommon.StreamObservation) {
	if observation.ReceivedBytes > 0 {
		streamInfo["received_bytes"] = observation.ReceivedBytes
	}
	if observation.FlushedBytes > 0 {
		streamInfo["flushed_bytes"] = observation.FlushedBytes
	}
	if observation.LastEvent != "" {
		streamInfo["last_event"] = observation.LastEvent
	}
	if observation.UpstreamTerminal != "" {
		streamInfo["upstream_terminal"] = observation.UpstreamTerminal
	}
	if observation.DownstreamTerminalFlushed {
		streamInfo["downstream_terminal_flushed"] = true
	}
	if observation.CancelSource != relaycommon.StreamCancelSourceNone {
		streamInfo["cancel_source"] = string(observation.CancelSource)
	}
	if observation.UpstreamUsage {
		streamInfo["upstream_usage"] = true
	}
	if observation.UsageSource != relaycommon.StreamUsageSourceNone {
		streamInfo["usage_source"] = string(observation.UsageSource)
	}
}

func appendBillingInfo(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil || other == nil {
		return
	}
	// billing_source: "wallet" or "subscription"
	if relayInfo.BillingSource != "" {
		other.SetPublic("billing_source", relayInfo.BillingSource)
	}
	if relayInfo.UserSetting.BillingPreference != "" {
		other.SetPublic("billing_preference", relayInfo.UserSetting.BillingPreference)
	}
	if relayInfo.BillingSource == "subscription" {
		if relayInfo.SubscriptionId != 0 {
			other.SetPublic("subscription_id", relayInfo.SubscriptionId)
		}
		if relayInfo.SubscriptionPreConsumed > 0 {
			other.SetPublic("subscription_pre_consumed", relayInfo.SubscriptionPreConsumed)
		}
		// post_delta: settlement delta applied after actual usage is known (can be negative for refund)
		if relayInfo.SubscriptionPostDelta != 0 {
			other.SetPublic("subscription_post_delta", relayInfo.SubscriptionPostDelta)
		}
		if relayInfo.SubscriptionPlanId != 0 {
			other.SetPublic("subscription_plan_id", relayInfo.SubscriptionPlanId)
		}
		if relayInfo.SubscriptionPlanTitle != "" {
			other.SetPublic("subscription_plan_title", relayInfo.SubscriptionPlanTitle)
		}
		// Compute "this request" subscription consumed + remaining
		consumed := relayInfo.SubscriptionPreConsumed + relayInfo.SubscriptionPostDelta
		usedFinal := relayInfo.SubscriptionAmountUsedAfterPreConsume + relayInfo.SubscriptionPostDelta
		if consumed < 0 {
			consumed = 0
		}
		if usedFinal < 0 {
			usedFinal = 0
		}
		if relayInfo.SubscriptionAmountTotal > 0 {
			remain := max(relayInfo.SubscriptionAmountTotal-usedFinal, 0)
			other.SetPublic("subscription_total", relayInfo.SubscriptionAmountTotal)
			other.SetPublic("subscription_used", usedFinal)
			other.SetPublic("subscription_remain", remain)
		}
		if consumed > 0 {
			other.SetPublic("subscription_consumed", consumed)
		}
		// Wallet quota is not deducted when billed from subscription.
		other.SetPublic("wallet_quota_deducted", 0)
	}
}

func appendRequestConversionChain(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil || other == nil {
		return
	}
	if len(relayInfo.RequestConversionChain) == 0 {
		return
	}
	chain := make([]string, 0, len(relayInfo.RequestConversionChain))
	for _, f := range relayInfo.RequestConversionChain {
		switch f {
		case types.RelayFormatOpenAI:
			chain = append(chain, "OpenAI Compatible")
		case types.RelayFormatClaude:
			chain = append(chain, "Claude Messages")
		case types.RelayFormatGemini:
			chain = append(chain, "Google Gemini")
		case types.RelayFormatOpenAIResponses:
			chain = append(chain, "OpenAI Responses")
		default:
			chain = append(chain, string(f))
		}
	}
	if len(chain) == 0 {
		return
	}
	other.SetPublic("request_conversion", chain)
}

func appendFinalRequestFormat(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil || other == nil {
		return
	}
	if relayInfo.GetFinalRequestRelayFormat() == types.RelayFormatClaude {
		// claude indicates the final upstream request format is Claude Messages.
		// Frontend log rendering uses this to keep the original Claude input display.
		other.SetPublic("claude", true)
	}
}

func GenerateWssOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage, modelRatio, groupRatio, completionRatio, audioRatio, audioCompletionRatio, modelPrice, userGroupRatio float64) *model.LogOther {
	info := GenerateTextOtherInfo(ctx, relayInfo, modelRatio, groupRatio, completionRatio, 0, 0.0, modelPrice, userGroupRatio)
	info.SetPublic("ws", true)
	info.SetPublic("audio_input", usage.InputTokenDetails.AudioTokens)
	info.SetPublic("audio_output", usage.OutputTokenDetails.AudioTokens)
	info.SetPublic("text_input", usage.InputTokenDetails.TextTokens)
	info.SetPublic("text_output", usage.OutputTokenDetails.TextTokens)
	info.SetPublic("audio_ratio", audioRatio)
	info.SetPublic("audio_completion_ratio", audioCompletionRatio)
	return info
}

func GenerateAudioOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, modelRatio, groupRatio, completionRatio, audioRatio, audioCompletionRatio, modelPrice, userGroupRatio float64) *model.LogOther {
	info := GenerateTextOtherInfo(ctx, relayInfo, modelRatio, groupRatio, completionRatio, 0, 0.0, modelPrice, userGroupRatio)
	info.SetPublic("audio", true)
	info.SetPublic("audio_input", usage.PromptTokensDetails.AudioTokens)
	info.SetPublic("audio_output", usage.CompletionTokenDetails.AudioTokens)
	info.SetPublic("text_input", usage.PromptTokensDetails.TextTokens)
	info.SetPublic("text_output", usage.CompletionTokenDetails.TextTokens)
	info.SetPublic("audio_ratio", audioRatio)
	info.SetPublic("audio_completion_ratio", audioCompletionRatio)
	return info
}

func GenerateClaudeOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelRatio, groupRatio, completionRatio float64,
	cacheTokens int, cacheRatio float64,
	cacheCreationTokens int, cacheCreationRatio float64,
	cacheCreationTokens5m int, cacheCreationRatio5m float64,
	cacheCreationTokens1h int, cacheCreationRatio1h float64,
	modelPrice float64, userGroupRatio float64) *model.LogOther {
	info := GenerateTextOtherInfo(ctx, relayInfo, modelRatio, groupRatio, completionRatio, cacheTokens, cacheRatio, modelPrice, userGroupRatio)
	info.SetPublic("claude", true)
	info.SetPublic("cache_creation_tokens", cacheCreationTokens)
	info.SetPublic("cache_creation_ratio", cacheCreationRatio)
	if cacheCreationTokens5m != 0 {
		info.SetPublic("cache_creation_tokens_5m", cacheCreationTokens5m)
		info.SetPublic("cache_creation_ratio_5m", cacheCreationRatio5m)
	}
	if cacheCreationTokens1h != 0 {
		info.SetPublic("cache_creation_tokens_1h", cacheCreationTokens1h)
		info.SetPublic("cache_creation_ratio_1h", cacheCreationRatio1h)
	}
	return info
}

func GenerateMjOtherInfo(relayInfo *relaycommon.RelayInfo, priceData hosttypes.PriceData) *model.LogOther {
	other := model.NewLogOther()
	other.SetPublic("model_price", priceData.ModelPrice)
	other.SetPublic("group_ratio", priceData.GroupRatioInfo.GroupRatio)
	if priceData.GroupRatioInfo.HasSpecialRatio {
		other.SetPublic("user_group_ratio", priceData.GroupRatioInfo.GroupSpecialRatio)
	}
	appendRequestPath(nil, relayInfo, other)
	return other
}

// InjectTieredBillingInfo overlays tiered billing fields onto an existing
// module-specific other map. Call this after GenerateTextOtherInfo /
// GenerateClaudeOtherInfo / etc. when the request used tiered_expr billing.
func InjectTieredBillingInfo(other *model.LogOther, relayInfo *relaycommon.RelayInfo, result *billingexpr.TieredResult) {
	if relayInfo == nil || other == nil {
		return
	}
	snap := relayInfo.TieredBillingSnapshot
	if snap == nil {
		return
	}
	other.SetPublic("billing_mode", "tiered_expr")
	other.SetPublic("expr_b64", base64.StdEncoding.EncodeToString([]byte(snap.ExprString)))
	if result != nil {
		if tokens := result.BillingTokens; tokens != nil && result.BillingUnit == billingexpr.BillingUnitToken {
			other.SetPublic("image_cache_tokens", tokens.ImgCR)
			other.SetPublic("billing_tokens", map[string]float64{
				"p": tokens.P, "c": tokens.C, "len": tokens.Len,
				"cr": tokens.CR, "cc": tokens.CC, "cc1h": tokens.CC1h, "cc12h": tokens.CC12h,
				"img": tokens.Img, "img_cr": tokens.ImgCR, "img_o": tokens.ImgO,
				"ai": tokens.AI, "ao": tokens.AO,
			})
		}
		if result.ImageCount != nil {
			other.SetPublic("image_count", *result.ImageCount)
		}
		other.SetPublic("matched_tier", result.MatchedTier)
		if result.BillingUnit != "" {
			other.SetPublic("billing_unit", result.BillingUnit)
		}
		if result.FixedPrice != nil {
			other.SetPublic("fixed_price", *result.FixedPrice)
		}
		if len(result.RequestRules) > 0 {
			other.SetPublic("request_rules", result.RequestRules)
		}
	} else if snap.EstimatedBillingUnit != "" {
		if snap.EstimatedImageCount != nil {
			other.SetPublic("image_count", *snap.EstimatedImageCount)
		}
		other.SetPublic("matched_tier", snap.EstimatedTier)
		other.SetPublic("billing_unit", snap.EstimatedBillingUnit)
		if snap.EstimatedFixedPrice != nil {
			other.SetPublic("fixed_price", *snap.EstimatedFixedPrice)
		}
	}
}
