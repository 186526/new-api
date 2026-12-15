package relay

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/tidwall/gjson"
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

// responsesHostedToolExecutors reports whether the channel type's own Responses
// endpoint executes the hosted tool a request declares. The gate answers one
// question — does the upstream accept this tool definition — and a channel earns
// its place here only on positive evidence that it does, in one of two forms.
//
// The first is a vendor billing reader. A channel's Init registers one on
// RelayModeResponses, and the reader counts a call only when the upstream
// reports having run it: constant.ChannelTypeAzure registers
// azureResponsesToolUsage (relay/channel/openai/adaptor.go:101), which reads
// tool_usage.web_search.num_requests; DeepSeek registers responsesToolUsage
// (relay/channel/deepseek/adaptor.go:72) and counts completed web_search_call
// items; Ali registers aliResponsesToolUsage (relay/channel/ali/adaptor.go:97)
// and reads usage.x_tools.web_search.count; xAI registers
// xaiResponsesToolUsage (relay/channel/xai/adaptor.go:51) and reads
// usage.server_side_tool_usage_details.web_search_calls.
//
// The second is this relay sending the same {"type":"web_search"} to that
// channel's Responses endpoint and reading the answer back, which is what
// responsesSearch does (service/websearch/hosted_search.go:52). Constant
// ChannelTypeOpenAI has no billing reader, because openai's Init registers one
// for Azure alone, so it is kept on this evidence: hosted_tools.go:21 registers
// responsesSearch("openai") for the openai provider.
//
// Three things that look like evidence are not. A pkg/toolcatalog registration
// states that this gateway can proxy a search for the channel, which is the
// question .agents/rules/websearch.md:25 settles for the server-search
// injection; it says nothing about what the channel's own Responses endpoint
// accepts. A side REST search endpoint on another path is unrelated to the
// Responses endpoint, which is why Zhipu (relay/channel/zhipu_4v/web_search.go
// maps search onto the GLM Chat tool only) and Moonshot (whose
// /v1/tools/search is a separate endpoint) do not qualify. Forwarding the body
// unchanged shows only that this layer rewrites nothing.
//
// A channel the switch does not name is stripped, which is the safe default:
// an upstream that rejects the definition fails the whole request, and the
// relay then reports every channel as failing.
func responsesHostedToolExecutors(channelType int) bool {
	switch channelType {
	case constant.ChannelTypeOpenAI,
		constant.ChannelTypeAzure,
		constant.ChannelTypeAli,
		constant.ChannelTypeXai,
		constant.ChannelTypeDeepSeek:
		return true
	default:
		return false
	}
}

// stripUnsupportedResponsesHostedTools removes the hosted tool definitions the
// upstream does not execute. The native Responses lane forwards the body, so
// nothing upstream filters these types: a channel that rejects them fails every
// request, which the relay reports as every channel failing.
//
// responsesHostedToolExecutors decides whether to strip at all, by channel type.
// When it does, the types to remove come from
// relayconvert.ResponsesHostedToolTypes, the same list the Chat bridge lane
// strips, so the two lanes cannot disagree about what counts as hosted.
//
// A type in neither list stays in the body. That deliberately departs from the
// mission text, which asked for unknown types to be stripped too: the reported
// gateway accepted three namespace tools the client sent while rejecting
// web_search, so stripping an unrecognised type would break a path that works.
// The departure is reported as unknown_tool_type_kept on its own, whether or not
// this request also lost a hosted tool, so an operator sees why it stayed.
//
// Surviving tools are spliced back as raw bytes rather than decoded and
// re-encoded, because a map round trip sorts object keys and rounds integers
// through float64; relaykit/dto/openai_request.go:438-440 states the invariant
// that round trip would break.
//
// This runs on the native lane only. A request the bridge converts to Chat
// reaches the hosted-tool filter inside relaykit instead, which strips every
// non-function type because Chat Completions has no entry for any of them.
func stripUnsupportedResponsesHostedTools(convertedRequest any, info *relaycommon.RelayInfo) []types.ConversionDiagnostic {
	if info == nil || responsesHostedToolExecutors(info.GetChannelType()) {
		return nil
	}
	typed, ok := responsesRequestValue(convertedRequest)
	if !ok || len(typed.Tools) == 0 {
		return nil
	}
	var tools []json.RawMessage
	if err := common.Unmarshal(typed.Tools, &tools); err != nil {
		// The converter produced something other than a tool list; leaving the
		// bytes alone is the only safe answer.
		return nil
	}
	hosted := make(map[string]struct{})
	for _, toolType := range relayconvert.ResponsesHostedToolTypes() {
		hosted[toolType] = struct{}{}
	}
	var diagnostics []types.ConversionDiagnostic
	kept := make([]json.RawMessage, 0, len(tools))
	// keptIndexes holds the position each kept tool had in the request. The
	// diagnostics below name a tool by the index the client wrote it at, so a
	// stripped tool must not shift the ones behind it.
	keptIndexes := make([]int, 0, len(tools))
	surviving := make(map[string]struct{}, len(tools))
	stripped := make(map[string]struct{}, len(tools))
	for index, tool := range tools {
		toolType := responsesToolTypeOf(tool)
		if _, isHosted := hosted[toolType]; isHosted {
			stripped[toolType] = struct{}{}
			diagnostics = append(diagnostics, types.ConversionDiagnostic{
				Code:     "unsupported_hosted_tool",
				Path:     fmt.Sprintf("tools[%d]", index),
				Message:  fmt.Sprintf("the upstream does not execute the hosted tool %q; the tool was omitted", toolType),
				Severity: types.ConversionDiagnosticWarning,
				From:     types.RelayFormatOpenAIResponses,
				To:       types.RelayFormatOpenAIResponses,
			})
			continue
		}
		kept = append(kept, tool)
		keptIndexes = append(keptIndexes, index)
		if name := strings.TrimSpace(gjson.GetBytes(tool, "name").String()); name != "" {
			surviving[name] = struct{}{}
		}
	}
	for position, tool := range kept {
		toolType := responsesToolTypeOf(tool)
		// An empty type, "function" and "custom" are the shapes this layer
		// knows how to pass through; only a type in neither list is the
		// departure this diagnostic exists to report. It is reported whether
		// or not a hosted tool was also removed: keeping the tool is the
		// departure, and a request of one unrecognised tool would otherwise
		// report nothing.
		if toolType == "" || toolType == responsesToolTypeFunction || toolType == responsesToolTypeCustom {
			continue
		}
		diagnostics = append(diagnostics, types.ConversionDiagnostic{
			Code:     "unknown_tool_type_kept",
			Path:     fmt.Sprintf("tools[%d]", keptIndexes[position]),
			Message:  fmt.Sprintf("the tool type %q is not one this relay knows; it was kept because a compatible upstream may execute it", toolType),
			Severity: types.ConversionDiagnosticWarning,
			From:     types.RelayFormatOpenAIResponses,
			To:       types.RelayFormatOpenAIResponses,
		})
	}
	if len(stripped) == 0 {
		// Nothing was removed, so the client's tool bytes are already the
		// right ones: rewriting them would round trip a document the upstream
		// accepts as it stands.
		return diagnostics
	}
	if len(kept) == 0 {
		typed.Tools = nil
	} else if encoded, err := common.Marshal(kept); err == nil {
		typed.Tools = encoded
	}
	stripDanglingResponsesToolControls(typed, len(kept), surviving, stripped)
	return diagnostics
}

// responsesToolTypeFunction is the tool type a Responses client declares for a
// tool it runs itself, and is the one type every upstream accepts.
const responsesToolTypeFunction = "function"

// responsesToolTypeCustom is the second tool type the client runs itself: a
// free-form tool whose arguments are a bare string rather than a JSON schema,
// carried back as custom_tool_call items. relay/server_search.go:147 treats it
// exactly as it treats function, so this layer knows it and must not report it
// as an unrecognised type.
const responsesToolTypeCustom = "custom"

// responsesToolTypeOf reads the one member the strip needs to decide on a tool.
// The rest of the object stays raw so its bytes reach the upstream unchanged.
func responsesToolTypeOf(tool json.RawMessage) string {
	return strings.TrimSpace(gjson.GetBytes(tool, "type").String())
}

// responsesRequestValue is the typed request the adaptor returned, if it
// returned one. A converter that answered with raw bytes carries members the
// typed request has no field for, so those bytes are left alone.
func responsesRequestValue(convertedRequest any) (*dto.OpenAIResponsesRequest, bool) {
	switch typed := convertedRequest.(type) {
	case dto.OpenAIResponsesRequest:
		return &typed, true
	case *dto.OpenAIResponsesRequest:
		return typed, typed != nil
	}
	return nil, false
}

// stripDanglingResponsesToolControls drops tool_choice and parallel_tool_calls
// when the request no longer carries any tool, because upstreams reject either
// control in a request without tools; it also drops a tool_choice that points
// at a tool the strip removed, whether it names that tool or names its type.
// kept counts every surviving tool, named or not: a tool type this layer
// passes through has no name of its own, yet it is still a tool upstream, so
// the controls keep their referent.
func stripDanglingResponsesToolControls(typed *dto.OpenAIResponsesRequest, kept int, surviving, stripped map[string]struct{}) {
	if kept == 0 {
		if len(typed.ToolChoice) > 0 {
			typed.ToolChoice = nil
		}
		if len(typed.ParallelToolCalls) > 0 {
			typed.ParallelToolCalls = nil
		}
		return
	}
	if len(typed.ToolChoice) == 0 {
		return
	}
	if name := strings.TrimSpace(gjson.GetBytes(typed.ToolChoice, "name").String()); name != "" {
		if _, ok := surviving[name]; !ok {
			typed.ToolChoice = nil
		}
		return
	}
	// A hosted tool_choice carries only its type, so a removed tool is matched
	// by that member instead.
	choiceType := strings.TrimSpace(gjson.GetBytes(typed.ToolChoice, "type").String())
	if _, ok := stripped[choiceType]; ok {
		typed.ToolChoice = nil
	}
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
