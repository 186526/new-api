package relay

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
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
	return relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled, relaycommon.TargetRequestFieldsFor(info))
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
	filterFires := responsesRequestHasDisabledField(typed, settings) || responsesRequestHasTargetDisabledField(typed, info)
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
	target := relaycommon.TargetRequestFieldsFor(info)
	if !target.ResponsesStateful {
		typed.PreviousResponseID = ""
		typed.Conversation = nil
	}
	if !target.ReadsPromptCacheKey {
		typed.PromptCacheKey = nil
	}
	if !target.ReadsPromptCacheOptions {
		typed.PromptCacheOptions = nil
		typed.PromptCacheRetention = nil
	}
}

// responsesRequestHasTargetDisabledField reports whether the typed request
// carries a member the selected upstream cannot read, which is what makes
// RemoveDisabledFields rewrite the body.
func responsesRequestHasTargetDisabledField(request *dto.OpenAIResponsesRequest, info *relaycommon.RelayInfo) bool {
	if request == nil {
		return false
	}
	target := relaycommon.TargetRequestFieldsFor(info)
	if !target.ResponsesStateful && (strings.TrimSpace(request.PreviousResponseID) != "" || len(request.Conversation) > 0) {
		return true
	}
	if !target.ReadsPromptCacheKey && len(request.PromptCacheKey) > 0 {
		return true
	}
	if !target.ReadsPromptCacheOptions && (len(request.PromptCacheOptions) > 0 || len(request.PromptCacheRetention) > 0) {
		return true
	}
	return false
}

// responsesHostedToolsFor is the tool types each channel's own Responses
// endpoint accepts in a tools[] entry. A channel absent from the switch accepts
// none of them, and every hosted type is then stripped.
//
// Every entry but one is a hosted type, a tool the provider executes. The
// exception is namespace, the container a client groups its own functions in
// (relaykit/relayconvert/internal/toolconv/decode.go:337-380): an endpoint
// either parses that container or rejects the entry, so it answers the same
// question, and a channel that declares it receives the container as the client
// wrote it. A channel that does not declare it cannot be shown to parse one, so
// the strip dissolves the container into its member tools instead of removing
// the grouped functions with it (flattenResponsesNamespaceTool).
//
// The gate answers one question: does this upstream accept this tool
// definition. A channel earns an entry only on positive evidence, and the
// comment on each entry names which of the two accepted kinds it rests on and
// where to check it. A channel with no entry has no evidence either way, and the
// strip is the conservative answer: an upstream that rejects the definition
// fails the whole request, which the relay then reports as every channel
// failing.
//
// The set is what the same evidence covers, and nothing wider. One counter in a
// billing reader proves the one tool it counts, so a channel whose reader reads
// web_search alone declares web_search alone: xAI's Responses reference lists
// functions and web search as the supported tool types and reports HTTP 400 for
// an unrecognised tools[].type (docs.grok.com, "Inference / responses"), so a
// wider claim there would recreate the failure this strip exists to prevent.
//
// An entry rests on evidence that the endpoint accepts the tool. Forwarding a
// request unchanged is not such evidence, and neither is a side REST search
// endpoint on another path, and neither is a pkg/toolcatalog registration: that
// registry answers whether this gateway can proxy a search for the channel,
// which is the question .agents/rules/websearch.md:25 settles for the
// server-search injection. Perplexity is the case that shows what the three
// together do not prove — its Responses lane forwards the body to
// /v1/responses and it manages search, yet nothing documents the endpoint
// accepting a hosted tool, so the strip is the answer.
func responsesHostedToolsFor(channelType int) map[string]struct{} {
	switch channelType {
	case constant.ChannelTypeAzure:
		// Vendor billing reader: openai's Init registers azureResponsesToolUsage
		// on RelayModeResponses (relay/channel/openai/adaptor.go:101), and it
		// reads tool_usage.web_search.num_requests, which Azure documents as the
		// count of completed searches. Azure serves the OpenAI Responses tool
		// set, so the entry is the OpenAI list, and it parses the namespace
		// container that set lists.
		return responsesToolTypesWithNamespace(responsesOpenAIHostedTools())
	case constant.ChannelTypeDeepSeek:
		// Vendor billing reader: deepseek's Init registers responsesToolUsage on
		// RelayModeResponses (relay/channel/deepseek/adaptor.go:72), and it counts
		// a completed web_search_call item. That counter proves the search tool
		// alone: an open_page action is an action of the web_search tool, not a
		// separate {"type":"web_fetch"} definition, and no DeepSeek document
		// lists web_fetch as a tool type.
		return responsesToolTypes("web_search")
	case constant.ChannelTypeAli:
		// Vendor billing reader: ali's Init registers aliResponsesToolUsage on
		// RelayModeResponses (relay/channel/ali/adaptor.go:97), and it reads
		// usage.x_tools.web_search.count. Only the search tool has a counter, so
		// only it is claimed.
		return responsesToolTypes("web_search")
	case constant.ChannelTypeXai:
		// Vendor billing reader: xai's Init registers xaiResponsesToolUsage on
		// RelayModeResponses (relay/channel/xai/adaptor.go:51), and it reads
		// usage.server_side_tool_usage_details.web_search_calls. Its Responses
		// reference lists functions and web search alone.
		return responsesToolTypes("web_search")
	case constant.ChannelTypeOpenAI:
		// Vendor documentation: the Responses API reference (platform.openai.com,
		// "Create a model response") enumerates the Tool union in
		// responsesOpenAIHostedTools below, and this relay posts the same
		// {"type":"web_search"} to the endpoint itself
		// (service/websearch/hosted_search.go:52, registered for "openai" in
		// service/websearch/hosted_tools.go:21). The union carries the namespace
		// container too, and relaykit expands it rather than stripping it.
		return responsesToolTypesWithNamespace(responsesOpenAIHostedTools())
	case constant.ChannelTypeMoonshot:
		// Vendor documentation: the Kimi Responses API reference
		// (platform.kimi.ai/docs/api/responses, platform.kimi.com/docs/api/responses)
		// lists function, namespace, custom and web_search, and states that
		// web_search runs on the server and puts a web_search_call item first in
		// output. relay/channel/moonshot/adaptor.go:119 forwards to that very
		// {base}/v1/responses, so the container it lists is forwarded as written.
		return responsesToolTypesWithNamespace(responsesToolTypes("web_search"))
	case constant.ChannelTypeZhipu_v4:
		// Vendor documentation: the Zhipu Response API compatibility page and
		// the create-response reference (docs.bigmodel.cn, "Response API" and
		// "创建 Response") list function, namespace, custom and web_search, and
		// state that web_search runs on the server and produces a call in output.
		// relay/channel/zhipu_4v/adaptor.go:85 builds the {base}/api/v1/responses
		// endpoint those documents describe.
		return responsesToolTypesWithNamespace(responsesToolTypes("web_search"))
	case constant.ChannelTypeCodex:
		// Vendor source: the endpoint is the one OpenAI's own Codex client talks
		// to (relay/channel/codex/adaptor.go:184 builds
		// /backend-api/codex/responses), and that client's tool vocabulary is the
		// three types below and nothing else:
		//
		//   - web_search is ToolSpec::WebSearch
		//     (codex-rs/tools/src/tool_spec.rs:21-55), which the spec builder
		//     injects into every Responses request while web search is not
		//     disabled. The client sends the whole array as it stands
		//     (codex-rs/core/src/client.rs:1414, create_tools_raw_json_for_responses_api),
		//     so the backend accepts what it wrote.
		//   - namespace is ToolSpec::Namespace, which the spec plan synthesises by
		//     merging grouped tools (codex-rs/core/src/tools/spec_plan.rs:918,
		//     merge_into_namespaces) before the same serialisation. It groups the
		//     client's own functions, so the endpoint parses the container and the
		//     client reads the calls back by the names inside it.
		//   - tool_search is ToolSpec::ToolSearch, the discovery tool the client's
		//     own vocabulary carries beside the other two.
		//
		// Codex carries a TODO of its own that some provider combinations answer
		// web_search with an error although the docs list it, so acceptance is not
		// unconditional; this entry claims the three types the client itself
		// writes, not a guarantee for every upstream behind it.
		return responsesToolTypesWithNamespace(responsesToolTypes("web_search", responsesToolTypeToolSearch))
	}
	return nil
}

// responsesHostedSearchExecutableOn reports whether the channel's own endpoint
// runs a hosted web search itself, which is the question that decides whether
// this relay serves one on the client's behalf.
//
// The evidence is what the converter actually writes into the upstream body, not
// the channel type. responsesHostedToolsFor answers a narrower question — which
// tool types an endpoint that reads a Responses body accepts in its tools[] —
// and it is empty for every channel whose converter rewrites the body into
// another protocol. Reading that empty answer as "cannot run the search" took a
// search the vendor executes away from Anthropic, Gemini, Vertex, Aws and
// Antigravity, and replaced its grounding and its billing with this relay's.
//
// The four protocols each answer differently:
//
//   - Claude. The encoder writes web_search_20250305
//     (relaykit/relayconvert/internal/toolconv/encode_claude.go:55-70), and no
//     channel registers an encoder for the Claude target that omits it: the
//     encoders in relay/channel/{ali,mistral,zhipu_4v}/web_search.go all answer
//     nil unless call.Chat is set. toolcatalog's claudeWebSearchChannels
//     (pkg/toolcatalog/catalog.go:211-218) names the channel types that run the
//     tool on their own Messages endpoint, and it agrees with this predicate
//     for every type whose protocol is fixed. The advanced-custom family is the
//     exception: its protocol lives in the matched route rather than in the
//     channel type, so a route that names the Messages converter writes the
//     tool while claudeWebSearchChannels answers false for the family. This
//     predicate follows the bytes the converter writes, which is the question
//     it asks.
//   - Gemini. The encoder writes {"googleSearch":{}} when the source is not
//     Gemini (encode_gemini.go:90-108), and Gemini and Vertex ground on it.
//   - Chat. The default encoding writes web_search_options, which is an OpenAI
//     member and not evidence about the endpoint behind it. mistral is the case
//     this predicate exists for: its encoder answers Omitted
//     (relay/channel/mistral/web_search.go:20-25) because Mistral rejects an
//     unknown member with 422, and no other chat-bridged channel documents a
//     hosted search either, so the chat target stays with the middle layer.
//   - Responses. The body is the client's own, so responsesHostedToolsFor is
//     exactly the right evidence and the strip and this predicate share it.
func responsesHostedSearchExecutableOn(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	switch responsesHostedSearchEmittedFormat(info) {
	case types.RelayFormatClaude, types.RelayFormatGemini:
		return true
	case types.RelayFormatOpenAI:
		return false
	}
	_, declared := responsesHostedToolsFor(info.GetChannelType())[websearch.ServerSearchTool]
	return declared
}

// responsesHostedSearchEmittedFormat is the protocol the attempt's converter
// writes into the upstream body of a Responses request.
//
// On the bridged lane bridgeTarget names it, refined per model for the two
// adaptors that dispatch on the model name (Vertex, Aws) by
// nativeRelayFormatForRequest. On the native lane the adaptor's own
// ConvertOpenAIResponsesRequest decides, and four adaptors answer with a
// vendor request type rather than the Responses bytes:
//
//   - claude (relay/channel/claude/adaptor.go:145) converts to a Messages
//     request.
//   - gemini (relay/channel/gemini/adaptor.go:244) converts to a
//     generateContent request.
//   - antigravity (relay/channel/antigravity/adaptor.go:105) converts to a
//     Gemini request and encodes it. common.NativeRelayFormatFor names OpenAI
//     for it because that table describes what DoResponse writes, not what this
//     converter emits, so the row is stated here.
//   - advancedcustom (relay/channel/advancedcustom/adaptor.go:107) dispatches on
//     the route the request matched, which an operator configures per incoming
//     path; one of its converters writes a Gemini request, another a Messages
//     request, a third a chat request. The family is named by channel type here
//     and the protocol is read from the matched route by
//     advancedCustomResponsesConverter, so the answer follows the configuration
//     rather than a per-channel constant.
//
// Every other adaptor that serves /v1/responses either forwards the Responses
// body or writes a body of a protocol whose endpoint is not shown to run the
// tool, so the answer is RelayFormatOpenAIResponses.
func responsesHostedSearchEmittedFormat(info *relaycommon.RelayInfo) types.RelayFormat {
	if bridgeApplies(info, types.RelayFormatOpenAIResponses) {
		if native, ok := bridgeTarget(info, types.RelayFormatOpenAIResponses); ok {
			return native
		}
	}
	if converter, ok := advancedCustomResponsesConverter(info); ok {
		switch converter {
		case relayconvert.ConverterOpenAIResponsesToGemini:
			return types.RelayFormatGemini
		case relayconvert.ConverterOpenAIResponsesToClaudeMessages:
			return types.RelayFormatClaude
		case relayconvert.ConverterOpenAIResponsesToOpenAIChat:
			return types.RelayFormatOpenAI
		}
	}
	switch info.GetChannelType() {
	case constant.ChannelTypeAnthropic:
		return types.RelayFormatClaude
	case constant.ChannelTypeGemini, constant.ChannelTypeAntigravity:
		return types.RelayFormatGemini
	}
	return types.RelayFormatOpenAIResponses
}

// advancedCustomResponsesConverter is the converter the advanced-custom adaptor
// resolves for this attempt's /v1/responses request, which is what decides the
// protocol that family writes.
//
// The route is matched the way the adaptor matches it
// (relay/channel/advancedcustom/adaptor.go:372-400): the normalized request path
// and the origin model name, against the routes the channel's settings carry.
// The pre-set channels (VLLM, SGLang) receive their route table from
// common.GetAdvancedCustomPreset in model.Channel.GetOtherSettings, so the same
// lookup reads them.
func advancedCustomResponsesConverter(info *relaycommon.RelayInfo) (string, bool) {
	if info == nil || !constant.IsAdvancedCustomChannel(info.GetChannelType()) {
		return "", false
	}
	// RelayInfo carries the request URL as the client wrote it, while the
	// adaptor matches a path; parsing keeps the query and the authority out of
	// the comparison the same way incomingRequestPath does.
	parsed, err := url.Parse(info.RequestURLPath)
	if err != nil {
		return "", false
	}
	route, ok := info.ChannelOtherSettings.AdvancedCustom.MatchPathForModel(common.NormalizeRelayPath(parsed.Path), info.OriginModelName)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(route.Converter), true
}

// responsesToolTypesWithNamespace is a declared set plus the namespace
// container. Namespace is not a hosted type — it groups the client's own
// functions rather than running on the provider — but it is declared in the
// same table because a channel answers the same question about it: does this
// endpoint parse a tools[] entry of this type.
func responsesToolTypesWithNamespace(declared map[string]struct{}) map[string]struct{} {
	declared[responsesToolTypeNamespace] = struct{}{}
	return declared
}

// responsesOpenAIHostedTools is the subset of the OpenAI Responses Tool union
// this relay declares for that dialect. Each line names the member and the
// evidence for it:
//
//   - web_search, web_search_2025_08_26: the current search tool and its dated
//     form, and the tool this relay itself posts to the endpoint
//     (service/websearch/hosted_tools.go:21).
//   - web_search_preview, web_search_preview_2025_03_11: the earlier preview
//     pair the union still lists.
//   - file_search, code_interpreter, image_generation: the server-run tools the
//     union lists under those names.
//   - mcp: the remote MCP server tool.
//   - computer: the union's computer-use tool, whose name relaykit already
//     recognises (relaykit/relayconvert/internal/toolconv/decode.go:1060).
//   - local_shell and apply_patch: relaykit's own tool vocabulary carries
//     local_shell_call and apply_patch_call items
//     (relaykit/relayconvert/internal/toolconv/decode.go:1082), which an
//     upstream only emits for a tool it ran.
//   - shell: the hosted shell tool, listed beside local_shell.
//   - tool_search: the hosted tool-discovery member.
//
// namespace is on the union as well, but it is not listed here: it groups the
// client's own functions instead of running on the provider, so it is not a
// hosted type. responsesToolTypesWithNamespace adds it to the channels whose
// endpoint parses the container.
//
// Three union members are not declared: clock, programmatic_tool_calling and
// video_read. This tree has no handler for any of them — nothing writes such a
// tool, nothing reads it back — so there is no execution path this relay could
// claim, and listing them would only promise something the endpoint is never
// asked for. A request carrying one is reported as unsupported_tool_type: the
// relay knows the name from the union and has no rule that could send it, which
// is the narrower statement the unknown bucket makes.
//
// web_fetch and web_fetch_20250910 are not on it: the union does not name them,
// and in this tree they are Anthropic tool names (service/websearch/
// hosted_claude.go:71) that the Claude lane handles, never an OpenAI type.
// computer_use is not on it either, for the same reason: the union lists
// computer and computer_use_preview, and nothing documents the undated
// computer_use form.
func responsesOpenAIHostedTools() map[string]struct{} {
	return responsesToolTypes(
		"web_search",
		"web_search_2025_08_26",
		"web_search_preview",
		"web_search_preview_2025_03_11",
		"file_search",
		"code_interpreter",
		"image_generation",
		"mcp",
		"computer",
		"computer_use_preview",
		"local_shell",
		"apply_patch",
		"shell",
		"tool_search",
	)
}

// responsesAllHostedTools is the Chat lane's hosted list, the part of the
// native lane's vocabulary both lanes share.
func responsesAllHostedTools() map[string]struct{} {
	hosted := make(map[string]struct{})
	for _, toolType := range relayconvert.ResponsesHostedToolTypes() {
		hosted[toolType] = struct{}{}
	}
	return hosted
}

// responsesHostedVocabulary is every type the native lane treats as running on
// the provider side: the Chat lane's list plus the three members of the OpenAI
// Tool union that list does not carry. A type on it is kept where the channel
// declares it and stripped as unsupported_hosted_tool where it does not; a type
// off it is unsupported_tool_type.
//
// namespace is off it deliberately. It runs nothing on the provider: it groups
// the client's own function and custom tools, and relaykit flattens those into
// the top-level list (relaykit/relayconvert/internal/toolconv/decode.go:337-380).
// Treating it as hosted removed the container and every function inside it on a
// channel that does not declare it, so the client lost its whole toolset while
// the upstream reported nothing. The namespace bucket is handled before this
// vocabulary is consulted (flattenResponsesNamespaceTool).
func responsesHostedVocabulary() map[string]struct{} {
	hosted := responsesAllHostedTools()
	for _, toolType := range []string{
		responsesToolTypeComputer,
		responsesToolTypeShell,
		responsesToolTypeToolSearch,
	} {
		hosted[toolType] = struct{}{}
	}
	return hosted
}

func responsesToolTypes(toolTypes ...string) map[string]struct{} {
	hosted := make(map[string]struct{}, len(toolTypes))
	for _, toolType := range toolTypes {
		hosted[toolType] = struct{}{}
	}
	return hosted
}

// stripUnsupportedResponsesHostedTools removes the tool definitions the
// upstream cannot be shown to accept. The native Responses lane forwards the
// body, so nothing upstream filters these types: a channel that rejects them
// fails every request, which the relay reports as every channel failing.
//
// Every tools[].type falls in exactly one of five buckets, and there is no
// sixth answer:
//
//   - function and custom are the client-run tools; they pass through untouched
//     (relay/server_search.go:147 treats custom exactly as function).
//   - namespace groups those client-run tools. It is not a tool the provider
//     executes, so it is decided by its own rule rather than by the hosted
//     vocabulary: a channel that declares it receives the container as the
//     client wrote it, and any other channel receives its members hoisted into
//     the top-level list (flattenResponsesNamespaceTool). The members are the
//     client's own functions, so dropping the container without them would take
//     the client's whole toolset away while the upstream reported nothing.
//   - hosted is a type on responsesHostedVocabulary: a tool the provider runs.
//     responsesHostedToolsFor decides per channel which of them the endpoint
//     accepts; the ones it does not name are removed as unsupported_hosted_tool.
//   - unknown is any other type. Nothing in this relay has a rule for it, so it
//     is removed as unsupported_tool_type.
//
// The unknown bucket used to be kept, on the report that a gateway accepted
// three namespace tools while rejecting web_search. namespace has a rule of its
// own now, which is what that report called for: the container is dissolved and
// its functions are forwarded. What remains in the unknown bucket is a type with
// no handler here, and forwarding it puts the whole request at risk on an
// upstream that answers an unrecognised tools[].type with an error — xAI answers
// 400.
//
// Surviving tools are spliced back as raw bytes rather than decoded and
// re-encoded, because a map round trip sorts object keys and rounds integers
// through float64; relaykit/dto/openai_request_tool.go:34-35 states the invariant
// that round trip would break.
//
// This runs on the native lane only. A request the bridge converts to Chat
// reaches the hosted-tool filter inside relaykit instead, which flattens the
// same container (relaykit/relayconvert/internal/toolconv/decode.go:337-380)
// and strips every non-function type because Chat Completions has no entry for
// any of them.
//
// It returns the request to send along with the diagnostics, and the caller
// must send what it returns. A converter may answer by value, and such an
// answer cannot be modified through the interface: responsesRequestValue hands
// back a pointer to this function's own copy, so a rewrite applied in place is
// lost the moment the function returns. Returning the request makes the rewrite
// and the report travel together — a caller that reads the diagnostics but
// forwards the request it passed in has itself, not this function, to blame for
// a request that reports a strip it did not make.
func stripUnsupportedResponsesHostedTools(convertedRequest any, info *relaycommon.RelayInfo) (any, []types.ConversionDiagnostic) {
	if info == nil {
		return convertedRequest, nil
	}
	typed, ok := responsesRequestValue(convertedRequest)
	if !ok || len(typed.Tools) == 0 {
		return convertedRequest, nil
	}
	var tools []json.RawMessage
	if err := common.Unmarshal(typed.Tools, &tools); err != nil {
		// The converter produced something other than a tool list; leaving the
		// bytes alone is the only safe answer.
		return convertedRequest, nil
	}
	hosted := responsesHostedVocabulary()
	executed := responsesHostedToolsFor(info.GetChannelType())
	_, namespaceDeclared := executed[responsesToolTypeNamespace]
	var diagnostics []types.ConversionDiagnostic
	kept := make([]json.RawMessage, 0, len(tools))
	surviving := make(map[string]struct{}, len(tools))
	// A member hoisted out of a namespace must not take a name another tool on
	// the same wire already holds, and the top-level tools are decided later in
	// the loop below, so the names that will reach the wire are collected first.
	// Only a tool that survives the strip reserves its name: a stripped tool is
	// not on the wire and must not block a hoisted member.
	for _, tool := range tools {
		toolType := responsesToolTypeOf(tool)
		_, runs := executed[toolType]
		if toolType != "" && toolType != responsesToolTypeFunction && toolType != responsesToolTypeCustom && !runs {
			continue
		}
		if toolType == responsesToolTypeNamespace && !namespaceDeclared {
			continue
		}
		if name := strings.TrimSpace(gjson.GetBytes(tool, "name").String()); name != "" {
			surviving[name] = struct{}{}
		}
	}
	stripped := make(map[string]struct{}, len(tools))
	flattenedChoices := make(map[responsesNamespaceToolKey]string)
	rewritten := false
	for index, tool := range tools {
		toolType := responsesToolTypeOf(tool)
		if toolType == responsesToolTypeNamespace {
			if namespaceDeclared {
				// The endpoint parses the container, so it reaches the wire as
				// the client wrote it and its members are not rewritten.
				kept = append(kept, tool)
				continue
			}
			members, memberDiagnostics := flattenResponsesNamespaceTool(tool, index, surviving, flattenedChoices)
			kept = append(kept, members...)
			diagnostics = append(diagnostics, memberDiagnostics...)
			// The container itself is gone, so the list no longer matches the
			// client's bytes even when every member was hoisted.
			rewritten = true
			continue
		}
		if toolType == "" || toolType == responsesToolTypeFunction || toolType == responsesToolTypeCustom {
			kept = append(kept, tool)
			continue
		}
		_, isHosted := hosted[toolType]
		_, runs := executed[toolType]
		if isHosted && runs {
			kept = append(kept, tool)
			continue
		}
		stripped[toolType] = struct{}{}
		code, message := "unsupported_tool_type", responsesUnsupportedToolTypeMessage(toolType)
		if isHosted {
			code, message = "unsupported_hosted_tool", responsesHostedToolStrippedMessage(executed, toolType)
		}
		diagnostics = append(diagnostics, types.ConversionDiagnostic{
			Code:     code,
			Path:     fmt.Sprintf("tools[%d]", index),
			Message:  message,
			Severity: types.ConversionDiagnosticWarning,
			From:     types.RelayFormatOpenAIResponses,
			To:       types.RelayFormatOpenAIResponses,
		})
		rewritten = true
	}
	if !rewritten {
		// Nothing was removed and no name changed, so the client's tool bytes
		// are already the right ones: rewriting them would round trip a document
		// the upstream accepts as it stands.
		return convertedRequest, diagnostics
	}
	if len(kept) == 0 {
		typed.Tools = nil
	} else if encoded, err := common.Marshal(kept); err == nil {
		typed.Tools = encoded
	}
	stripDanglingResponsesToolControls(typed, len(kept), surviving, stripped, flattenedChoices)
	return typed, diagnostics
}

// responsesNamespaceToolKey names one member of a namespace container the way
// the client wrote it, so a tool_choice that referred to the member can be
// pointed at the name the member now travels under.
type responsesNamespaceToolKey struct {
	namespace string
	name      string
}

// flattenResponsesNamespaceTool dissolves a namespace container into the client
// tools it groups, for a channel whose endpoint cannot be shown to parse the
// container. Each member keeps its own definition and is hoisted into the
// top-level list under convmeta.NamespacedToolName, the name relaykit gives the
// same member on the bridged lane
// (relaykit/relayconvert/internal/toolconv/decode.go:337-380); the container is
// removed.
//
// surviving holds every name already taken; a member whose flattened name is
// taken is dropped instead of shadowing it, and the drop is reported as
// namespaced_tool_dropped — the code relaykit reports for the same collision. A
// member that is not a client tool (a hosted type, an unknown type, or an object
// with no name) cannot be hoisted, and it is dropped and reported the same way:
// the container is gone, so nothing could refer to it any more.
func flattenResponsesNamespaceTool(tool json.RawMessage, index int, surviving map[string]struct{}, flattenedChoices map[responsesNamespaceToolKey]string) ([]json.RawMessage, []types.ConversionDiagnostic) {
	namespaceName := strings.TrimSpace(gjson.GetBytes(tool, "name").String())
	var diagnostics []types.ConversionDiagnostic
	kept := make([]json.RawMessage, 0, len(gjson.GetBytes(tool, "tools").Array()))
	for memberIndex, member := range gjson.GetBytes(tool, "tools").Array() {
		raw := json.RawMessage(member.Raw)
		memberType := responsesToolTypeOf(raw)
		name := strings.TrimSpace(gjson.GetBytes(raw, "name").String())
		path := fmt.Sprintf("tools[%d].tools[%d]", index, memberIndex)
		if (memberType != responsesToolTypeFunction && memberType != responsesToolTypeCustom) || name == "" {
			diagnostics = append(diagnostics, responsesNamespacedToolDropped(path,
				fmt.Sprintf("a namespace carries the client's own function and custom tools; this entry carries %s and could not be hoisted out of namespace %q",
					responsesToolTypeOrNone(memberType), namespaceName)))
			continue
		}
		flattenedName := convmeta.NamespacedToolName(namespaceName, name)
		if _, taken := surviving[flattenedName]; taken {
			diagnostics = append(diagnostics, responsesNamespacedToolDropped(path,
				fmt.Sprintf("tool %q from namespace %q is sent as %q, a name another tool already uses, so it was omitted", name, namespaceName, flattenedName)))
			continue
		}
		encoded, err := sjson.SetBytes(raw, "name", flattenedName)
		if err != nil {
			diagnostics = append(diagnostics, responsesNamespacedToolDropped(path,
				fmt.Sprintf("tool %q from namespace %q could not be renamed to %q, so it was omitted", name, namespaceName, flattenedName)))
			continue
		}
		surviving[flattenedName] = struct{}{}
		flattenedChoices[responsesNamespaceToolKey{namespace: namespaceName, name: name}] = flattenedName
		kept = append(kept, encoded)
	}
	// The container is gone, so the member list this function returns is what
	// the caller sends. The strip returns that request, so the rewrite needs no
	// report to travel through; this diagnostic states what happened to the
	// container and nothing else. It is emitted for every dissolved container,
	// the default namespace included, where it states that the members are now
	// top-level tools rather than claiming a name changed.
	if namespaceName == "" {
		diagnostics = append(diagnostics, responsesNamespaceFlattened(index,
			"the namespace carries no name of its own, so its tools are sent as top-level tools"))
	} else if namespaceName == convmeta.DefaultResponsesToolNamespace {
		diagnostics = append(diagnostics, responsesNamespaceFlattened(index,
			fmt.Sprintf("namespace %q groups the client's tools under the names they already have, so they are sent as top-level tools under those names", namespaceName)))
	} else {
		diagnostics = append(diagnostics, responsesNamespaceFlattened(index,
			fmt.Sprintf("tools in namespace %q are sent as functions named %q", namespaceName, convmeta.NamespacedToolName(namespaceName, "<name>"))))
	}
	return kept, diagnostics
}

// responsesNamespaceFlattened reports one dissolved namespace container. It says
// what this relay did with the container, not that anything was lost: a member
// that did not survive is reported separately as namespaced_tool_dropped.
func responsesNamespaceFlattened(index int, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{
		Code:     "tool_namespace_flattened",
		Path:     fmt.Sprintf("tools[%d]", index),
		Message:  message,
		Severity: types.ConversionDiagnosticWarning,
		From:     types.RelayFormatOpenAIResponses,
		To:       types.RelayFormatOpenAIResponses,
	}
}

// responsesToolTypeOrNone names a member's type for a diagnostic, so an entry
// with no type reads as that fact instead of as an empty string.
func responsesToolTypeOrNone(toolType string) string {
	if toolType == "" {
		return "no type"
	}
	return fmt.Sprintf("type %q", toolType)
}

// responsesNamespacedToolDropped reports one namespace member that did not
// survive the flatten, under the code relaykit already uses for a namespace
// member lost while flattening. It is a semantic loss in relaykit's vocabulary —
// the client offered a tool the upstream will never see — so it keeps that
// severity.
func responsesNamespacedToolDropped(path string, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{
		Code:     "namespaced_tool_dropped",
		Path:     path,
		Message:  message,
		Severity: types.ConversionDiagnosticError,
		From:     types.RelayFormatOpenAIResponses,
		To:       types.RelayFormatOpenAIResponses,
	}
}

// responsesUnsupportedToolTypeMessage names the reason a type outside every
// bucket's vocabulary was omitted. It must not claim this relay does not know
// the type: the relay knows the type by name and has no rule that can send it,
// which is a different and narrower statement.
func responsesUnsupportedToolTypeMessage(toolType string) string {
	return fmt.Sprintf("this relay has no rule for the tool type %q, so the tool was omitted", toolType)
}

// responsesHostedToolStrippedMessage names the reason a hosted tool was
// omitted. Two situations reach it, and neither supports a claim about what the
// upstream would have done with the tool.
//
// A channel that declares no hosted type has no evidence that its endpoint
// executes any of them, and no evidence that it refuses them either: the table
// is built from positive evidence alone, so an empty set is the absence of an
// entry, not an observation of refusal. The message therefore reports only what
// this relay did — it did not forward the tool — and names the reason, that the
// channel declares no hosted type.
//
// A channel that declares some other hosted type is the same case with a
// non-empty set. The absence of a type from that list is not evidence that the
// endpoint rejects it: no vendor document was consulted for this type either
// way. So the message prints the declared set, so an operator reads "we did not
// forward this" rather than "the upstream refused it".
func responsesHostedToolStrippedMessage(executed map[string]struct{}, toolType string) string {
	if len(executed) > 0 {
		return fmt.Sprintf("this relay does not forward the hosted tool %q on this channel; the channel's declared set is {%s}",
			toolType, strings.Join(sortedToolTypes(executed), ", "))
	}
	return fmt.Sprintf("this relay does not forward the hosted tool %q on this channel; no hosted tool is declared for it", toolType)
}

// sortedToolTypes lists a declared set in a fixed order, so the same channel
// always words its message the same way and a test can assert the text.
func sortedToolTypes(toolTypes map[string]struct{}) []string {
	sorted := make([]string, 0, len(toolTypes))
	for toolType := range toolTypes {
		sorted = append(sorted, toolType)
	}
	sort.Strings(sorted)
	return sorted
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

// The three hosted members of the OpenAI Tool union that the Chat lane's list
// does not carry, plus the namespace container. Each is a real type, not a name
// this relay invented: computer is the union's computer-use tool and relaykit
// maps it to KindComputerUse
// (relaykit/relayconvert/internal/toolconv/decode.go:1060); shell and
// tool_search are listed beside local_shell in the same union; and namespace is
// the container a client groups its own functions in, which relaykit flattens
// into the top-level list
// (relaykit/relayconvert/internal/toolconv/decode.go:337-380). The first three
// run on the provider, namespace does not; the constants are named together
// because the classification has to tell all four apart from a type with no
// handler at all.
const (
	responsesToolTypeComputer   = "computer"
	responsesToolTypeShell      = "shell"
	responsesToolTypeToolSearch = "tool_search"
	responsesToolTypeNamespace  = "namespace"
)

// responsesToolTypeOf reads the one member the strip needs to decide on a tool.
// The rest of the object stays raw so its bytes reach the upstream unchanged.
func responsesToolTypeOf(tool json.RawMessage) string {
	return strings.TrimSpace(gjson.GetBytes(tool, "type").String())
}

// responsesRequestValue is the typed request a converter answered with, if it
// answered with one. A converter that answered with raw bytes carries members
// the typed request has no field for, so those bytes are left alone.
//
// Both shapes are accepted. Every adaptor answers by value: the native
// Responses ones return dto.OpenAIResponsesRequest itself
// (relay/channel/ali/adaptor.go:209, relay/channel/deepseek/adaptor.go:225,
// relay/channel/xai/adaptor.go:106), and the rest return a non-Responses
// request, nil or an error. The pointer case exists for direct callers that
// already hold a request by pointer and pass it here rather than dereferencing
// it, so it is served rather than rejected.
//
// The value case returns a pointer into a copy this function owns. That copy is
// unreachable from the caller, so a rewrite applied through it survives only
// when it is handed back: every writer here returns the request it wrote
// (stripUnsupportedResponsesHostedTools is the one) and the caller adopts the
// return value instead of its argument. Reading through the pointer is safe for
// any caller, since a value answer is already the caller's own copy.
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
//
// A tool_choice that named a member of a flattened namespace is not dangling:
// the member is still there under its flattened name, so the choice is rewritten
// to that name rather than dropped. The client sent the member and its
// namespace, which is the pair relaykit reads on the bridged lane
// (relaykit/relayconvert/internal/toolconv/decode.go:868), so the same pair
// identifies the hoisted definition here.
func stripDanglingResponsesToolControls(typed *dto.OpenAIResponsesRequest, kept int, surviving, stripped map[string]struct{}, flattenedChoices map[responsesNamespaceToolKey]string) {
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
		namespace := strings.TrimSpace(gjson.GetBytes(typed.ToolChoice, "namespace").String())
		if flattenedName, ok := flattenedChoices[responsesNamespaceToolKey{namespace: namespace, name: name}]; ok {
			if rewritten, err := sjson.DeleteBytes(typed.ToolChoice, "namespace"); err == nil {
				typed.ToolChoice = rewritten
			}
			if rewritten, err := sjson.SetBytes(typed.ToolChoice, "name", flattenedName); err == nil {
				typed.ToolChoice = rewritten
			}
			return
		}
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
