package common

// RequestShapePlan names how an attempt builds its upstream body, ordered from
// the most general plan to the cheapest one. A cheaper plan is chosen only when
// the attempt's facts prove that nothing beyond its own rewrites touches the
// body.
type RequestShapePlan int

const (
	// RequestShapeFullConversion serializes a request that a converter, an
	// override, a reasoning policy or the channel filter rewrote beyond the
	// model name. The pass-through lane records this plan too: it forwards the
	// client's bytes without converting them, and its ShapeReasonPassThrough is
	// what names it, so the plan alone must not be read as "a converter ran".
	RequestShapeFullConversion RequestShapePlan = iota
	// RequestShapeLocalRewrite serializes the request in place, changing at
	// most the model name and the members the channel disables, or re-encoding
	// an unchanged document.
	RequestShapeLocalRewrite
)

func (plan RequestShapePlan) String() string {
	switch plan {
	case RequestShapeLocalRewrite:
		return "local-rewrite"
	default:
		return "full-conversion"
	}
}

// RequestShapeReason is one observable fact that decided an attempt's plan.
// Reasons are bits so that recording a decision allocates nothing; the set is
// closed so a probe can be compared in tests without matching prose.
type RequestShapeReason uint16

const (
	// ShapeReasonPassThrough: the client's bytes are forwarded as they are, so
	// no plan applies.
	ShapeReasonPassThrough RequestShapeReason = 1 << iota
	// ShapeReasonProtocolBridge: the request was converted into the channel's
	// native protocol, so the body carries a different schema.
	ShapeReasonProtocolBridge
	// ShapeReasonCrossProtocol: the conversion chain holds more than one
	// format, so a protocol hop rewrote the body.
	ShapeReasonCrossProtocol
	// ShapeReasonModelRewritten: the model name sent upstream differs from the
	// one the client sent.
	ShapeReasonModelRewritten
	// ShapeReasonReasoningIntent: model modifiers or the reasoning policy
	// attached an intent that conversion writes into the body.
	ShapeReasonReasoningIntent
	// ShapeReasonParamOverride: the channel's parameter override edits the
	// serialized body.
	ShapeReasonParamOverride
	// ShapeReasonDisabledFields: the channel filter removes at least one member
	// the client sent.
	ShapeReasonDisabledFields
	// ShapeReasonAdaptorFinalizer: the adaptor rewrites the serialized body.
	ShapeReasonAdaptorFinalizer
	// ShapeReasonPreprocessed: image compression or eviction replaced the
	// client's body before the handler ran.
	ShapeReasonPreprocessed
	// ShapeReasonServerSearch: a server-search round rebuilds the body.
	ShapeReasonServerSearch
	// ShapeReasonStreamOptions: the chat handler rewrote stream_options, by
	// dropping them for a channel that does not accept them or by inserting
	// the configured default.
	ShapeReasonStreamOptions
	// ShapeReasonSystemPrompt: the channel's system prompt was inserted into
	// the message list.
	ShapeReasonSystemPrompt
	// ShapeReasonAdaptorBytes: the converter returned the outbound bytes
	// itself, so neither the typed request nor the model name describes the
	// body.
	ShapeReasonAdaptorBytes
	// ShapeReasonSerialized: the lane serializes the request into the body it
	// sends instead of forwarding the client's bytes, so the body is at least a
	// re-encoding of the inbound document.
	ShapeReasonSerialized
)

// AllRequestShapeReasons lists every reason bit, for string formatting and for
// tests that assert the set has no gaps.
var AllRequestShapeReasons = []RequestShapeReason{
	ShapeReasonPassThrough,
	ShapeReasonProtocolBridge,
	ShapeReasonCrossProtocol,
	ShapeReasonModelRewritten,
	ShapeReasonReasoningIntent,
	ShapeReasonParamOverride,
	ShapeReasonDisabledFields,
	ShapeReasonAdaptorFinalizer,
	ShapeReasonPreprocessed,
	ShapeReasonServerSearch,
	ShapeReasonStreamOptions,
	ShapeReasonSystemPrompt,
	ShapeReasonAdaptorBytes,
	ShapeReasonSerialized,
}

func (reason RequestShapeReason) String() string {
	switch reason {
	case ShapeReasonPassThrough:
		return "passthrough"
	case ShapeReasonProtocolBridge:
		return "protocol-bridge"
	case ShapeReasonCrossProtocol:
		return "cross-protocol"
	case ShapeReasonModelRewritten:
		return "model-rewritten"
	case ShapeReasonReasoningIntent:
		return "reasoning-intent"
	case ShapeReasonParamOverride:
		return "param-override"
	case ShapeReasonDisabledFields:
		return "disabled-fields"
	case ShapeReasonAdaptorFinalizer:
		return "adaptor-finalizer"
	case ShapeReasonPreprocessed:
		return "preprocessed"
	case ShapeReasonServerSearch:
		return "server-search"
	case ShapeReasonStreamOptions:
		return "stream-options"
	case ShapeReasonSystemPrompt:
		return "system-prompt"
	case ShapeReasonAdaptorBytes:
		return "adaptor-bytes"
	case ShapeReasonSerialized:
		return "serialized"
	}
	return "unknown"
}

// RequestShape records how an attempt built its upstream body, and the facts
// that decided it. It is a probe: the request path never reads it back, so
// recording it cannot change what is sent.
type RequestShape struct {
	Plan    RequestShapePlan
	Reasons RequestShapeReason
}

// Has reports whether the decision was made under one reason.
func (shape RequestShape) Has(reason RequestShapeReason) bool {
	return shape.Reasons&reason != 0
}

// ReasonList names every recorded reason, in bit order.
func (shape RequestShape) ReasonList() []RequestShapeReason {
	reasons := make([]RequestShapeReason, 0, len(AllRequestShapeReasons))
	for _, reason := range AllRequestShapeReasons {
		if shape.Has(reason) {
			reasons = append(reasons, reason)
		}
	}
	return reasons
}
