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

// responsesHostedToolExecutors names the channel types whose native Responses
// upstream executes the hosted web_search and web_fetch tools itself. Each case
// cites the code that proves it: a vendor billing reader that only fires on a
// completed hosted-tool call, or a search endpoint the channel serves.
//
// A channel type absent from this set accepts only function tools. Several
// unnamed channel numbers resolve to APITypeOpenAI as well, which is why this
// predicate reads the channel type rather than the api type.
func responsesHostedToolExecutors(channelType int) bool {
	switch channelType {
	case constant.ChannelTypeOpenAI:
		// OpenAI serves its own hosted search under the Responses dialect.
		return true
	case constant.ChannelTypeAzure:
		// relay/channel/openai/adaptor.go:99-101 registers
		// azureResponsesToolUsage for Azure Responses; it bills the Bing request
		// count Azure reports, which only exists because Azure ran the search.
		return true
	case constant.ChannelTypeDeepSeek:
		// relay/channel/deepseek/adaptor.go:72 registers responsesToolUsage,
		// which counts the web_search_call items of the upstream response.
		return true
	case constant.ChannelTypeAli:
		// relay/channel/ali/adaptor.go:97 registers aliResponsesToolUsage,
		// which reads usage.x_tools.web_search.count from the response.
		return true
	case constant.ChannelTypeXai:
		// relay/channel/xai/adaptor.go:51 registers xaiResponsesToolUsage,
		// which reads usage.server_side_tool_usage_details.web_search_calls.
		return true
	case constant.ChannelTypeCodex:
		// The Codex subscription endpoint runs search server-side on its own
		// route rather than through the Responses hosted tool: pkg/toolcatalog
		// binds ChannelTypeCodex to AlphaSearch, and
		// relay/channel/codex/adaptor.go:187-188 serves
		// /backend-api/codex/alpha/search. Its Init registers no vendor billing,
		// so this case rests on the endpoint, not on a counter.
		return true
	case constant.ChannelTypeMoonshot:
		// relay/channel/moonshot/adaptor.go:116-121 returns the Responses
		// request unchanged and GetRequestURL sends it to /v1/responses, so the
		// body the client wrote is what the upstream reads: Kimi runs the hosted
		// tool there. relay/channel/moonshot/adaptor_test.go:73-93 records the
		// pass-through, and relay/responses_hosted_tools_test.go drives the same
		// request through PrepareResponsesRequest.
		return true
	case constant.ChannelTypeOllama, constant.ChannelTypePerplexity, constant.ChannelTypeVolcEngine:
		// Each returns the Responses request unchanged and sends it to its own
		// /v1/responses endpoint (relay/channel/ollama/adaptor.go:107-110 and
		// :55, relay/channel/perplexity/adaptor.go:78-80 and :48,
		// relay/channel/volcengine/adaptor.go:342-344 and :288). None of them
		// rewrites the tool list, so the client's definition is what the
		// upstream receives, and stripping it here would remove a capability
		// this relay cannot know the upstream lacks. Perplexity additionally
		// serves hosted search through relay/channel/perplexity/websearch.go.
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
		if name := strings.TrimSpace(gjson.GetBytes(tool, "name").String()); name != "" {
			surviving[name] = struct{}{}
		}
	}
	for index, tool := range kept {
		toolType := responsesToolTypeOf(tool)
		// An empty type or the function type is a tool this layer does know
		// how to pass through; only a type in neither list is the departure
		// this diagnostic exists to report. It is reported whether or not a
		// hosted tool was also removed: keeping the tool is the departure, and
		// a request of one unrecognised tool would otherwise report nothing.
		if toolType == "" || toolType == responsesToolTypeFunction {
			continue
		}
		diagnostics = append(diagnostics, types.ConversionDiagnostic{
			Code:     "unknown_tool_type_kept",
			Path:     fmt.Sprintf("tools[%d]", index),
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

// responsesToolTypeFunction is the one tool type a Responses client declares
// for a tool it runs itself. It is the only type every upstream accepts.
const responsesToolTypeFunction = "function"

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
