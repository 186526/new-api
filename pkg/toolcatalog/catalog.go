// Package toolcatalog defines the capabilities that tool routing and configuration share.
package toolcatalog

import (
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/constant"
)

const (
	Antigravity = "antigravity"
	BaiduV2     = "baidu_v2"
	Codex       = "codex"
	DeepSeek    = "deepseek"
	Exa         = "exa"
	Local       = "local"
	Moonshot    = "moonshot"
	Perplexity  = "perplexity"
	Zhipu       = "zhipu"

	AntigravitySearchModel = "gemini-3.5-flash-lite"
)

type Contract string

const (
	ToolsSearch    = "tools/search"
	ToolsFetch     = "tools/fetch"
	AlphaSearch    = "alpha/search"
	MoonshotSearch = "moonshot/search"
	MoonshotFetch  = "moonshot/fetch"
)

func Contracts() []Contract {
	return []Contract{ToolsSearch, ToolsFetch, AlphaSearch, MoonshotSearch, MoonshotFetch}
}

func (contract Contract) IsSearch() bool {
	switch contract {
	case ToolsSearch, AlphaSearch, MoonshotSearch:
		return true
	default:
		return false
	}
}

func (contract Contract) IsFetch() bool {
	return contract == ToolsFetch || contract == MoonshotFetch
}

type Provider struct {
	Provider          string
	SearchContract    Contract
	FetchContract     Contract
	ManagesSearch     bool
	ManagesFetch      bool
	MappedSearchModel bool
	MappedFetchModel  bool
	PreparedSearch    bool
	PreparedFetch     bool
	FixedSearchModel  string
	ChannelBinding    bool
	GlobalCredential  bool
	LocalExecution    bool
	endpointRule      endpointRule
}

type endpointRule uint8

const (
	defaultEndpoint endpointRule = iota
	restEndpoint
	zhipuChinaEndpoint
)

func (provider Provider) SupportsEndpoint(base string) bool {
	if provider.Provider == "" {
		return false
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" || provider.endpointRule == defaultEndpoint {
		return true
	}
	endpoint, err := url.Parse(base)
	if err != nil || endpoint.Hostname() == "" || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
		return false
	}
	if provider.endpointRule == zhipuChinaEndpoint {
		host := strings.TrimSuffix(strings.ToLower(endpoint.Hostname()), ".")
		return host != "z.ai" && !strings.HasSuffix(host, ".z.ai") && !strings.Contains(strings.ToLower(endpoint.Path), "/coding")
	}
	return true
}

func (provider Provider) Supports(contract Contract) bool {
	switch {
	case contract.IsSearch():
		return provider.SearchContract != "" || provider.ManagesSearch
	case contract.IsFetch():
		return provider.FetchContract != "" || provider.ManagesFetch
	default:
		return false
	}
}

func (provider Provider) RequiresMapping(contract Contract) bool {
	return contract.IsSearch() && provider.MappedSearchModel && contract != provider.SearchContract ||
		contract.IsFetch() && provider.MappedFetchModel && contract != provider.FetchContract
}

func (provider Provider) RequiresPreparation(contract Contract) bool {
	return contract.IsSearch() && provider.PreparedSearch || contract.IsFetch() && provider.PreparedFetch
}

func (provider Provider) Native(contract Contract) bool {
	return contract != "" && (provider.SearchContract == contract || provider.FetchContract == contract)
}

type registration struct {
	capabilities Provider
	channelTypes []int
}

// A provider is listed here only for operations implemented by an Adapter and
// covered by a response replay. Channel bindings are a separate opt-in.
var providers = []registration{
	{Provider{Provider: Antigravity, ManagesSearch: true, FixedSearchModel: AntigravitySearchModel, ChannelBinding: true}, []int{constant.ChannelTypeAntigravity}},
	{Provider{Provider: BaiduV2, ManagesSearch: true, endpointRule: restEndpoint}, []int{constant.ChannelTypeBaiduV2}},
	{Provider{Provider: Codex, SearchContract: AlphaSearch, MappedSearchModel: true}, []int{constant.ChannelTypeCodex}},
	{Provider{Provider: DeepSeek, SearchContract: ToolsSearch, FetchContract: ToolsFetch, ChannelBinding: true}, []int{constant.ChannelTypeDeepSeek, constant.ChannelTypeNewAPI, constant.ChannelTypeSub2API}},
	{Provider{Provider: Exa, ManagesSearch: true, ManagesFetch: true, ChannelBinding: true, GlobalCredential: true}, nil},
	{Provider{Provider: Local, ManagesFetch: true, LocalExecution: true}, nil},
	{Provider{Provider: Moonshot, ManagesSearch: true, ManagesFetch: true}, []int{constant.ChannelTypeMoonshot}},
	{Provider{Provider: Perplexity, ManagesSearch: true}, []int{constant.ChannelTypePerplexity}},
	{Provider{Provider: Zhipu, ManagesSearch: true, ManagesFetch: true, PreparedFetch: true, endpointRule: zhipuChinaEndpoint}, []int{constant.ChannelTypeZhipu_v4}},
	{Provider{Provider: "claude", ManagesSearch: true, ManagesFetch: true, MappedSearchModel: true, MappedFetchModel: true, PreparedSearch: true, PreparedFetch: true, endpointRule: restEndpoint}, []int{constant.ChannelTypeAnthropic}},
	{hostedSearch("gemini"), []int{constant.ChannelTypeGemini}},
	{hostedSearch("vertex"), []int{constant.ChannelTypeVertexAi}},
	{hostedSearch("openai"), []int{constant.ChannelTypeOpenAI}},
	{hostedSearch("azure"), []int{constant.ChannelTypeAzure}},
	{hostedSearch("xai"), []int{constant.ChannelTypeXai}},
	{hostedSearch("ali"), []int{constant.ChannelTypeAli}},
}

func hostedSearch(id string) Provider {
	return Provider{Provider: id, ManagesSearch: true, MappedSearchModel: true, PreparedSearch: true, endpointRule: restEndpoint}
}

// claudeWebSearchChannels names the channel types whose upstream runs the
// Messages protocol's hosted web_search tool itself.
//
// The membership test is one question: does the endpoint this channel sends a
// Messages request to execute web_search_20250305 and report it in
// usage.server_tool_use.web_search_requests? Billing is not the test. A channel
// that runs the tool keeps the client's bytes even when this tree prices the
// answer under no key at all, because stripping the tool would take away a
// search the upstream would have run.
//
// Anthropic is the reference implementation
// (https://platform.claude.com/docs/en/agents-and-tools/tool-use/web-search-tool).
//
// AWS Bedrock and Vertex AI are here for their Claude models: both serve the
// Messages protocol and the tool is part of it. AWS is listed without a
// provider registration because the catalog describes the tools contracts and
// has no AWS entry to hang this flag on; a Nova model on the same channel does
// not reach this branch, since endpoint support admits Claude only for the
// models that speak it.
//
// Ali belongs here because DashScope's /apps/anthropic/v1/messages runs it
// (https://help.aliyun.com/zh/model-studio/anthropic-api-messages):
// relay/channel/ali/web_search.go injects the cc_entrypoint=cli system marker
// precisely so search happens upstream, and relay/channel/ali/adaptor.go bills
// the answer under search_strategy_agent.
//
// DeepSeek belongs here because its /anthropic/v1/messages runs it
// (https://api-docs.deepseek.com/api/create-message/): the reference admits
// web_search_20250305 in tools, returns server_tool_use and
// web_search_tool_result, and counts the run in
// usage.server_tool_use.web_search_requests. relay/channel/deepseek/adaptor.go
// already sends Claude bodies there and sets WebSearchBillingKey to
// deepseek_search, so the pass-through is also the only path that lets those
// keys fire.
//
// MiniMax belongs here because its /anthropic/v1/messages runs it
// (https://platform.minimax.io/docs/guides/server-tools): the server tools
// guide names web_search_20250305 as the one server tool the Messages endpoint
// executes, and documents the same block pair. relay/channel/minimax sends
// Claude bodies to that endpoint.
//
// Moonshot is deliberately absent, and not for a billing reason. Its Messages
// reference (https://platform.kimi.ai/docs/api/messages) documents client tools
// only: the response block list is thinking, text and tool_use, with no
// server_tool_use or web_search_tool_result, and tools has no hosted entry.
// Third-party reports that the endpoint executes the tool do not agree with the
// vendor reference, so the middle layer keeps serving it — that path answers the
// search and is priced, which is the safe side of an unconfirmed capability.
//
// Zhipu GLM is absent as well. Its Anthropic-compatible endpoint accepts the
// tool, but the blocks third parties report back (server_tool_use naming
// web_search_prime, a tool_result carrying a Python-repr string) are not the
// Anthropic pair, and other reports say the tool is ignored outright. Until the
// vendor documents the behaviour, the middle layer serves the search through
// the GLM Chat web_search encoder in relay/channel/zhipu_4v/web_search.go.
//
// VolcEngine, Ollama, Perplexity, Mistral, VLLM and SGLang all reach the
// Messages protocol by conversion rather than by an upstream that speaks it:
// Perplexity and Mistral turn the body into a chat request, and the rest hand it
// to the Claude adaptor over a proxy address, so none of them can promise the
// hosted tool runs. They stay on the middle layer.
var claudeWebSearchChannels = map[int]struct{}{
	constant.ChannelTypeAnthropic: {},
	constant.ChannelTypeAws:       {},
	constant.ChannelTypeVertexAi:  {},
	constant.ChannelTypeAli:       {},
	constant.ChannelTypeDeepSeek:  {},
	constant.ChannelTypeMiniMax:   {},
}

// ServesClaudeWebSearch reports whether a channel type answers the Messages
// protocol's hosted web_search tool on its own. It is decided by channel type,
// never by the base URL a channel points at, so a Claude-compatible gateway
// that is not one of these channels is served by the middle layer instead.
func ServesClaudeWebSearch(channelType int) bool {
	_, ok := claudeWebSearchChannels[channelType]
	return ok
}

func IDs() []string {
	ids := make([]string, 0, len(providers))
	for _, entry := range providers {
		ids = append(ids, entry.capabilities.Provider)
	}
	return ids
}

func Lookup(id string) Provider {
	for _, entry := range providers {
		if entry.capabilities.Provider == id {
			return entry.capabilities
		}
	}
	return Provider{}
}

var byChannel = func() map[int]Provider {
	channels := make(map[int]Provider)
	for _, entry := range providers {
		for _, channelType := range entry.channelTypes {
			channels[channelType] = entry.capabilities
		}
	}
	return channels
}()

func ForChannel(channelType int) Provider {
	return byChannel[channelType]
}

func ChannelTypes() map[int]Provider {
	channelTypes := make(map[int]Provider, len(byChannel))
	for channelType, capabilities := range byChannel {
		channelTypes[channelType] = capabilities
	}
	return channelTypes
}
