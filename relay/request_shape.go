package relay

import (
	"math"

	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
)

// The plan and reason vocabulary lives in relay/common because RelayInfo
// carries the probe; this package classifies and records it.
type RequestShapePlan = relaycommon.RequestShapePlan

const (
	RequestShapeFullConversion = relaycommon.RequestShapeFullConversion
	RequestShapeLocalRewrite   = relaycommon.RequestShapeLocalRewrite
)

type RequestShapeReason = relaycommon.RequestShapeReason

// RequestShapeDecision is the plan an attempt was prepared under and the facts
// that decided it.
type RequestShapeDecision = relaycommon.RequestShape

// RequestShapeFacts are the pipeline facts the plan is decided from. Every
// field is filled by the callers from state they already hold, so recording the
// decision costs no extra decode.
type RequestShapeFacts struct {
	PassThrough     bool
	Bridged         bool
	CrossProtocol   bool
	ModelRewritten  bool
	ReasoningIntent bool
	ParamOverride   bool
	DisabledFields  bool
	Finalizer       bool
	Preprocessed    bool
	ServerSearch    bool
	// StreamOptions and SystemPrompt are chat-only rewrites: the handler drops
	// or inserts stream_options, and can insert the channel's system prompt
	// into the message list.
	StreamOptions bool
	SystemPrompt  bool
	// AdaptorBytes marks a converter that returned bytes instead of a typed
	// request; the serialized body is the converter's own output.
	AdaptorBytes bool
	// Serialized marks a lane that builds the upstream bytes itself instead of
	// forwarding the client's bytes, so the body is at least a re-encoding of
	// the inbound document.
	Serialized bool
}

// ClassifyRequestShape maps the attempt's facts onto the cheapest plan they
// prove. Every lane this fork serves that builds a body from the request
// serializes it, so those lanes cannot forward the client's bytes and there is
// no reuse-original plan; the cheapest plan they can take is a local rewrite.
// The pass-through lane forwards the bytes unchanged and is named by its
// pass-through reason instead.
func ClassifyRequestShape(facts RequestShapeFacts) RequestShapeDecision {
	// Full conversion is the zero plan, so a probe nobody recorded reads
	// conservatively. Classification starts from the cheapest plan instead.
	decision := RequestShapeDecision{Plan: RequestShapeLocalRewrite}
	add := func(reason RequestShapeReason) {
		decision.Reasons |= reason
	}
	if facts.PassThrough {
		add(relaycommon.ShapeReasonPassThrough)
		decision.Plan = RequestShapeFullConversion
		return decision
	}
	// Serialization is recorded alongside whatever else fired: it states that
	// the lane built the body itself, which stays true under a conversion.
	if facts.Serialized {
		add(relaycommon.ShapeReasonSerialized)
	}
	for _, full := range []struct {
		reason RequestShapeReason
		set    bool
	}{
		{relaycommon.ShapeReasonProtocolBridge, facts.Bridged},
		{relaycommon.ShapeReasonCrossProtocol, facts.CrossProtocol},
		{relaycommon.ShapeReasonReasoningIntent, facts.ReasoningIntent},
		{relaycommon.ShapeReasonParamOverride, facts.ParamOverride},
		{relaycommon.ShapeReasonAdaptorFinalizer, facts.Finalizer},
		{relaycommon.ShapeReasonPreprocessed, facts.Preprocessed},
		{relaycommon.ShapeReasonServerSearch, facts.ServerSearch},
		{relaycommon.ShapeReasonStreamOptions, facts.StreamOptions},
		{relaycommon.ShapeReasonSystemPrompt, facts.SystemPrompt},
		{relaycommon.ShapeReasonAdaptorBytes, facts.AdaptorBytes},
	} {
		if full.set {
			add(full.reason)
			decision.Plan = RequestShapeFullConversion
		}
	}
	if decision.Plan == RequestShapeFullConversion {
		return decision
	}
	if facts.ModelRewritten {
		add(relaycommon.ShapeReasonModelRewritten)
		decision.Plan = RequestShapeLocalRewrite
	}
	if facts.DisabledFields {
		add(relaycommon.ShapeReasonDisabledFields)
	}
	return decision
}

// RecordRequestShape stores the attempt's plan on the relay info as a probe.
// Nothing in the request path branches on the value, so recording it cannot
// change what is sent; settlement publishes it on the consume log.
// ResetRequestAttemptObservations clears it at the top of every attempt, so it
// always describes the attempt the log entry is for.
func RecordRequestShape(info *relaycommon.RelayInfo, facts RequestShapeFacts) {
	if info == nil {
		return
	}
	info.RequestShape = ClassifyRequestShape(facts)
}

// chatRequestNeedsResponsesRoundTrip reports whether the Chat request needs
// pre-conversion handling. A simple temperature assignment is handled on a copy.
//
// The round trip is not an identity: MarshalJSON drops thinking_budget on a
// non-Qwen model and the Kimi K3 tool-loading content key, and decoding drops
// every json:"-" field. The first two do not change the converted body (the
// Responses request drops thinking_budget the same way), but ReasoningConversion
// is read by the converter and would survive only without the round trip, so a
// request carrying it keeps the round trip. A channel parameter override is
// applied to the serialized Chat body before conversion, which is a different
// point in the pipeline than applying it to the Responses body after, so those
// requests must complete their override before the conversion.
func chatRequestNeedsResponsesRoundTrip(request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) bool {
	if request == nil || info == nil {
		return true
	}
	if len(info.ParamOverride) > 0 {
		return true
	}
	return request.ReasoningConversion != nil
}

// chatTemperatureOverride is only valid when the filter, the reasoning
// synchronizer and the model-specific marshal rules have no work to do.
func chatTemperatureOverride(request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) (float64, bool) {
	if request == nil || len(info.ParamOverride) != 1 {
		return 0, false
	}
	value, numeric := info.ParamOverride["temperature"].(float64)
	if !numeric || math.IsInf(value, 0) || math.IsNaN(value) {
		return 0, false
	}
	if request.ReasoningConversion != nil || request.ReasoningEffort != "" || len(request.Reasoning) != 0 || len(request.ThinkingBudget) != 0 {
		return 0, false
	}
	if chatRequestHasDisabledField(request, info.ChannelOtherSettings) || request.PromptCacheKey != "" ||
		len(request.PromptCacheOptions) != 0 || len(request.PromptCacheRetention) != 0 {
		return 0, false
	}
	return value, true
}

// responsesRequestHasDisabledField reports whether the typed request carries a
// member RemoveDisabledFields would delete for this channel. It answers from
// the request the body is serialized from, so it agrees with the byte-level
// scan without reading the bytes.
func responsesRequestHasDisabledField(request *dto.OpenAIResponsesRequest, settings dto.ChannelOtherSettings) bool {
	if request == nil {
		return false
	}
	if !settings.AllowServiceTier && request.ServiceTier != "" {
		return true
	}
	if settings.DisableStore && len(request.Store) > 0 {
		return true
	}
	if !settings.AllowSafetyIdentifier && len(request.SafetyIdentifier) > 0 {
		return true
	}
	if !settings.AllowIncludeObfuscation && request.StreamOptions != nil && request.StreamOptions.IncludeObfuscation {
		return true
	}
	// inference_geo and speed are Claude-only members; a Responses request has
	// no field for either, so a body serialized from one cannot carry them.
	return false
}

// chatRequestHasDisabledField reports whether the typed chat request carries a
// member RemoveDisabledFields would delete for this channel. The chat DTO keeps
// each filtered member as raw JSON, so a non-empty value means the key is
// present in the body serialized from it.
func chatRequestHasDisabledField(request *dto.GeneralOpenAIRequest, settings dto.ChannelOtherSettings) bool {
	if request == nil {
		return false
	}
	if !settings.AllowServiceTier && len(request.ServiceTier) > 0 {
		return true
	}
	if settings.DisableStore && len(request.Store) > 0 {
		return true
	}
	if !settings.AllowSafetyIdentifier && len(request.SafetyIdentifier) > 0 {
		return true
	}
	if !settings.AllowIncludeObfuscation && request.StreamOptions != nil && request.StreamOptions.IncludeObfuscation {
		return true
	}
	return false
}
