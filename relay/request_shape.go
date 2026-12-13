package relay

import (
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
)

// The plan and reason vocabulary lives in relay/common because RelayInfo
// carries the probe; this package classifies and records it.
type RequestShapePlan = relaycommon.RequestShapePlan

const (
	RequestShapeFullConversion = relaycommon.RequestShapeFullConversion
	RequestShapeLocalRewrite   = relaycommon.RequestShapeLocalRewrite
	RequestShapeReuseOriginal  = relaycommon.RequestShapeReuseOriginal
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
	// forwarding the client's bytes. It still allows a local rewrite; it only
	// rules out reuse of the inbound body.
	Serialized bool
}

// ClassifyRequestShape maps the attempt's facts onto the cheapest plan they
// prove. Every fact that rewrites more than the model name and the disabled
// members forces a full conversion; the model name and the disabled-member
// filter alone allow a local rewrite; nothing at all allows reuse of the
// client's bytes.
func ClassifyRequestShape(facts RequestShapeFacts) RequestShapeDecision {
	// The zero plan is the full conversion, so a probe nobody recorded reads
	// conservatively. Classification starts from the cheapest plan instead.
	decision := RequestShapeDecision{Plan: RequestShapeReuseOriginal}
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
		if decision.Plan == RequestShapeReuseOriginal {
			decision.Plan = RequestShapeLocalRewrite
		}
	}
	// Serialization rules out forwarding the client's bytes, but nothing beyond
	// a local rewrite: the body is still the same document.
	if facts.Serialized && decision.Plan == RequestShapeReuseOriginal {
		decision.Plan = RequestShapeLocalRewrite
	}
	return decision
}

// RecordRequestShape stores the attempt's plan on the relay info as a probe.
// Nothing in the request path reads the value back, so recording it cannot
// change what is sent; the tests read it.
func RecordRequestShape(info *relaycommon.RelayInfo, facts RequestShapeFacts) {
	if info == nil {
		return
	}
	info.RequestShape = ClassifyRequestShape(facts)
}

// stripDisabledResponsesFields serializes a converted Responses request and
// removes the members the channel disables.
func stripDisabledResponsesFields(convertedRequest any, info *relaycommon.RelayInfo) ([]byte, error) {
	switch typed := convertedRequest.(type) {
	case dto.OpenAIResponsesRequest:
		stripResponsesFields(&typed, info)
		return common.Marshal(typed)
	case *dto.OpenAIResponsesRequest:
		if typed == nil {
			return common.Marshal(convertedRequest)
		}
		// Copy before rewriting: the pointer may belong to an adaptor that
		// reuses it across attempts, and the value members are cleared in place.
		copied := *typed
		stripResponsesFields(&copied, info)
		return common.Marshal(copied)
	}
	jsonData, isRaw := convertedRequest.([]byte)
	if !isRaw {
		var err error
		jsonData, err = common.Marshal(convertedRequest)
		if err != nil {
			return nil, err
		}
	}
	return relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
}

// stripResponsesFields clears the members the channel disables. It mirrors
// RemoveDisabledFields: a pass-through channel keeps the body as the client
// sent it, and a member is cleared only when the filter would delete it.
func stripResponsesFields(typed *dto.OpenAIResponsesRequest, info *relaycommon.RelayInfo) {
	if typed == nil || info == nil {
		return
	}
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		return
	}
	settings := info.ChannelOtherSettings
	// RemoveDisabledFields only touched stream_options when it fired on some
	// filtered member, and then dropped the whole key if clearing
	// include_obfuscation left it empty. Capture that condition before the
	// members below are cleared so the typed rewrite keeps an empty object
	// exactly when the byte filter would have.
	filterFires := responsesRequestHasDisabledField(typed, settings)
	if !settings.AllowServiceTier {
		typed.ServiceTier = ""
	}
	if settings.DisableStore {
		typed.Store = nil
	}
	if !settings.AllowSafetyIdentifier {
		typed.SafetyIdentifier = nil
	}
	if !settings.AllowIncludeObfuscation && typed.StreamOptions != nil {
		// Replace the object instead of mutating it: the converted request is a
		// value whose pointer members may still be shared with the request the
		// adaptor holds, and a retried attempt must start from the client's value.
		streamOptions := *typed.StreamOptions
		streamOptions.IncludeObfuscation = false
		if filterFires && !streamOptions.IncludeUsage && len(streamOptions.ReasoningSummaryDelivery) == 0 {
			typed.StreamOptions = nil
		} else {
			typed.StreamOptions = &streamOptions
		}
	}
	// inference_geo and speed are Claude-only members; a Responses request has
	// no field for either, so a body serialized from one cannot carry them.
}

// chatRequestNeedsResponsesRoundTrip reports whether a Chat request must be
// serialized and decoded again before the Responses converter reads it.
//
// The round trip is not an identity: MarshalJSON drops thinking_budget on a
// non-Qwen model and the Kimi K3 tool-loading content key, and decoding drops
// every json:"-" field. The first two do not change the converted body (the
// Responses request drops thinking_budget the same way), but ReasoningConversion
// is read by the converter and would survive only without the round trip, so a
// request carrying it keeps the round trip. A channel parameter override is
// applied to the serialized Chat body before conversion, which is a different
// point in the pipeline than applying it to the Responses body after, so those
// requests keep the round trip too.
func chatRequestNeedsResponsesRoundTrip(request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) bool {
	if request == nil || info == nil {
		return true
	}
	if len(info.ParamOverride) > 0 {
		return true
	}
	return request.ReasoningConversion != nil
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
