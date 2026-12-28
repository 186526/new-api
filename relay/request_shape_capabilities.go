package relay

import (
	"net/url"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/websearch"
)

// responsesHostedToolsFor is the tool types each channel's own Responses
// endpoint accepts in a tools[] entry. A channel absent from the switch accepts
// none of them, and every hosted type is then stripped.
//
// Every entry but one is a hosted type, a tool the provider executes. The
// exception is namespace, the container a client groups its own functions in
// (toolconv.decodeOpenAIResponsesDefinitions): an endpoint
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
//     recognises (toolconv.kindFromNativeType).
//   - local_shell and apply_patch: relaykit's own tool vocabulary carries
//     local_shell_call and apply_patch_call items
//     (toolconv.isResponsesHostedHistoryType), which an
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
// the top-level list (toolconv.decodeOpenAIResponsesDefinitions).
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
