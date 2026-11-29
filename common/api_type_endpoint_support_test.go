package common

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
)

// chatOnly is the cell set of a channel whose adaptor implements
// ConvertOpenAIRequest only.
var chatOnly = EndpointSupport{Chat: true}

// endpointSupportCases names every channel type in constant.ChannelTypeNames,
// with the cells derived from that channel's adaptor. The table must not leave a
// named channel to its default arm: a channel whose row is missing would
// silently inherit the OpenAI fold, which is exactly the defect this list
// prevents. TestUnnamedChannelTypesGetTheOpenAIFold asserts the other half.
var endpointSupportCases = []struct {
	name        string
	channelType int
	want        EndpointSupport
}{
	{"openai", constant.ChannelTypeOpenAI, allInboundProtocols},
	{"azure", constant.ChannelTypeAzure, allInboundProtocols},
	{"openaimax", constant.ChannelTypeOpenAIMax, allInboundProtocols},
	{"ohmygpt", constant.ChannelTypeOhMyGPT, allInboundProtocols},
	{"custom", constant.ChannelTypeCustom, EndpointSupport{Chat: true, Claude: true, Gemini: true}},
	{"ails", constant.ChannelTypeAILS, allInboundProtocols},
	{"aiproxy", constant.ChannelTypeAIProxy, allInboundProtocols},
	{"api2gpt", constant.ChannelTypeAPI2GPT, allInboundProtocols},
	{"aigc2d", constant.ChannelTypeAIGC2D, allInboundProtocols},
	{"360", constant.ChannelType360, allInboundProtocols},
	{"fastgpt", constant.ChannelTypeFastGPT, allInboundProtocols},
	{"lingyiwanwu", constant.ChannelTypeLingYiWanWu, allInboundProtocols},
	{"openrouter", constant.ChannelTypeOpenRouter, allInboundProtocols},
	{"xinference", constant.ChannelTypeXinference, allInboundProtocols},
	{"newapi", constant.ChannelTypeNewAPI, allInboundProtocols},
	{"sub2api", constant.ChannelTypeSub2API, allInboundProtocols},
	{"anthropic", constant.ChannelTypeAnthropic, allInboundProtocols},
	{"gemini", constant.ChannelTypeGemini, allInboundProtocols},
	{"antigravity", constant.ChannelTypeAntigravity, allInboundProtocols},
	{"zhipuv4", constant.ChannelTypeZhipu_v4, allInboundProtocols},
	{"codex", constant.ChannelTypeCodex, EndpointSupport{Responses: true}},
	{"moonshot", constant.ChannelTypeMoonshot, EndpointSupport{Chat: true, Responses: true, Claude: true}},
	{"deepseek", constant.ChannelTypeDeepSeek, EndpointSupport{Chat: true, Responses: true, Claude: true}},
	{"volcengine", constant.ChannelTypeVolcEngine, EndpointSupport{Chat: true, Responses: true, Claude: true}},
	{"ollama", constant.ChannelTypeOllama, EndpointSupport{Chat: true, Responses: true, Claude: true}},
	{"ali", constant.ChannelTypeAli, EndpointSupport{Chat: true, Responses: true, Claude: true}},
	{"perplexity", constant.ChannelTypePerplexity, EndpointSupport{Chat: true, Responses: true, Claude: true}},
	{"vertexai", constant.ChannelTypeVertexAi, EndpointSupport{Chat: true, Claude: true, Gemini: true}},
	{"aws", constant.ChannelTypeAws, EndpointSupport{Chat: true, Claude: true}},
	{"minimax", constant.ChannelTypeMiniMax, EndpointSupport{Chat: true, Claude: true}},
	{"mistral", constant.ChannelTypeMistral, EndpointSupport{Chat: true, Claude: true}},
	{"xai", constant.ChannelTypeXai, EndpointSupport{Chat: true, Responses: true}},
	{"cloudflare", constant.ChannelCloudflare, EndpointSupport{Chat: true, Responses: true}},
	{"palm", constant.ChannelTypePaLM, chatOnly},
	{"baidu", constant.ChannelTypeBaidu, chatOnly},
	{"zhipu", constant.ChannelTypeZhipu, chatOnly},
	{"xunfei", constant.ChannelTypeXunfei, chatOnly},
	{"cohere", constant.ChannelTypeCohere, chatOnly},
	{"dify", constant.ChannelTypeDify, chatOnly},
	{"mokaai", constant.ChannelTypeMokaAI, EndpointSupport{}},
	{"coze", constant.ChannelTypeCoze, chatOnly},
	{"submodel", constant.ChannelTypeSubmodel, chatOnly},
	{"tencent", constant.ChannelTypeTencent, chatOnly},
	{"advancedcustom", constant.ChannelTypeAdvancedCustom, allInboundProtocols},
	{"vllm", constant.ChannelTypeVLLM, chatOnly},
	{"sglang", constant.ChannelTypeSGLang, chatOnly},
	{"siliconflow", constant.ChannelTypeSiliconFlow, chatOnly},
	{"baiduv2", constant.ChannelTypeBaiduV2, chatOnly},
	{"jina", constant.ChannelTypeJina, EndpointSupport{}},
	{"replicate", constant.ChannelTypeReplicate, EndpointSupport{}},
	{"aiproxylibrary", constant.ChannelTypeAIProxyLibrary, EndpointSupport{}},
	{"midjourney", constant.ChannelTypeMidjourney, EndpointSupport{}},
	{"midjourneyplus", constant.ChannelTypeMidjourneyPlus, EndpointSupport{}},
	{"sunoapi", constant.ChannelTypeSunoAPI, EndpointSupport{}},
	{"kling", constant.ChannelTypeKling, EndpointSupport{}},
	{"jimeng", constant.ChannelTypeJimeng, EndpointSupport{}},
	{"vidu", constant.ChannelTypeVidu, EndpointSupport{}},
	{"doubaovideo", constant.ChannelTypeDoubaoVideo, EndpointSupport{}},
	{"sora", constant.ChannelTypeSora, EndpointSupport{}},
	{"taskplugin", constant.ChannelTypeTaskPlugin, EndpointSupport{}},
}

func TestEndpointSupportByChannelType(t *testing.T) {
	for _, tc := range endpointSupportCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, EndpointSupportFor(tc.channelType))
		})
	}
}

// Every channel type that carries a name must have exactly one row of its own,
// so no named channel can inherit the OpenAI fold by omission, and no row may
// pin a channel number the rest of the tree does not name.
func TestEveryNamedChannelTypeHasItsOwnRow(t *testing.T) {
	named := make(map[int]struct{}, len(endpointSupportCases))
	for _, tc := range endpointSupportCases {
		if !assert.Truef(t, hasChannelTypeName(tc.channelType),
			"case %q pins channel type %d, which carries no name", tc.name, tc.channelType) {
			continue
		}
		_, duplicate := named[tc.channelType]
		assert.Falsef(t, duplicate, "channel type %d appears twice in endpointSupportCases", tc.channelType)
		named[tc.channelType] = struct{}{}
	}
	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		if !hasChannelTypeName(channelType) {
			continue
		}
		_, listed := named[channelType]
		assert.Truef(t, listed, "channel type %d (%s) is named but has no row in endpointSupportCases",
			channelType, constant.GetChannelTypeName(channelType))
	}
}

func hasChannelTypeName(channelType int) bool {
	_, ok := constant.ChannelTypeNames[channelType]
	return ok
}

// The default arm serves only the channel numbers that carry no name. Those
// fold into APITypeOpenAI in ChannelType2APIType, so the OpenAI adaptor answers
// all four formats; a named channel reaching this arm instead would be a
// missing row, which the test above reports.
func TestUnnamedChannelTypesGetTheOpenAIFold(t *testing.T) {
	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		if hasChannelTypeName(channelType) {
			continue
		}
		t.Run(strconv.Itoa(channelType), func(t *testing.T) {
			apiType, _ := ChannelType2APIType(channelType)
			assert.Equal(t, constant.APITypeOpenAI, apiType)
			assert.Equal(t, allInboundProtocols, EndpointSupportFor(channelType))
		})
	}
}

// Each assertion below pins a cell whose value looks like the opposite of what
// the channel's name suggests, so a future edit cannot quietly flip it.

func TestCodexChannelDoesNotAcceptChat(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelTypeCodex).Chat)
}

func TestMoonshotChannelDoesNotAcceptGemini(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelTypeMoonshot).Gemini)
}

func TestCloudflareChannelDoesNotAcceptClaude(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelCloudflare).Claude)
}

func TestVertexChannelDoesNotAcceptResponses(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelTypeVertexAi).Responses)
}

func TestAwsChannelDoesNotAcceptResponses(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelTypeAws).Responses)
}

func TestDeepSeekChannelAcceptsResponses(t *testing.T) {
	assert.True(t, EndpointSupportFor(constant.ChannelTypeDeepSeek).Responses)
}

func TestVolcEngineChannelAcceptsResponses(t *testing.T) {
	assert.True(t, EndpointSupportFor(constant.ChannelTypeVolcEngine).Responses)
}

func TestAnthropicChannelAcceptsResponses(t *testing.T) {
	assert.True(t, EndpointSupportFor(constant.ChannelTypeAnthropic).Responses)
}

// Ollama's chat cell is true even though its GetRequestURL returns the native
// /api/chat path by default: the adaptor converts the OpenAI body into the
// Ollama one, so the entry is served either way.
func TestOllamaChannelAcceptsChat(t *testing.T) {
	assert.True(t, EndpointSupportFor(constant.ChannelTypeOllama).Chat)
}

// SiliconFlow and BaiduV2 both delegate ConvertClaudeRequest to the OpenAI
// adaptor, which builds a chat body, but neither sends it to an entry that
// accepts it: SiliconFlow forwards the client's /v1/messages path unchanged and
// BaiduV2 refuses every relay mode but chat, embeddings, images and rerank. The
// mismatched pair cannot be served, so the Claude cell is false.
func TestSiliconFlowChannelDoesNotAcceptClaude(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelTypeSiliconFlow).Claude)
}

func TestBaiduV2ChannelDoesNotAcceptClaude(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelTypeBaiduV2).Claude)
}

// Mistral's Responses cell is deliberately false: the passthrough at
// relay/channel/mistral/adaptor.go:120-129 is scheduled for deletion by M22,
// after which inbound Responses requests are converted to chat. The Claude cell
// is true because ConvertClaudeRequest converts to chat, which landed with M15.
func TestMistralChannelDoesNotAcceptResponses(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelTypeMistral).Responses)
}

// These channel types accept none of the four text protocols, so each one needs
// a reason recorded here rather than a bare false.
var channelTypesWithoutATextProtocol = map[int]string{
	constant.ChannelTypeJina:           "serves rerank and embeddings only",
	constant.ChannelTypeMokaAI:         "serves embeddings only; ConvertOpenAIRequest reports not implemented for the chat mode",
	constant.ChannelTypeReplicate:      "serves image predictions only",
	constant.ChannelTypeAIProxyLibrary: "ChannelType2APIType maps it to an api type GetAdaptor does not serve",
	constant.ChannelTypeMidjourney:     "served by the task relay",
	constant.ChannelTypeMidjourneyPlus: "served by the task relay",
	constant.ChannelTypeSunoAPI:        "served by the task relay",
	constant.ChannelTypeKling:          "served by the task relay",
	constant.ChannelTypeJimeng:         "served by the task relay; its adaptor refuses SetupRequestHeader",
	constant.ChannelTypeVidu:           "served by the task relay",
	constant.ChannelTypeDoubaoVideo:    "served by the task relay",
	constant.ChannelTypeSora:           "served by the task relay",
	constant.ChannelTypeTaskPlugin:     "served by the task relay, which ChannelType2APIType keeps away from the OpenAI adaptor",
}

// A channel with no text protocol is legitimate only where the table says so,
// and a channel the table marks as accepting nothing must appear here with its
// reason: the two sets are asserted in both directions so neither drifts.
func TestEveryChannelTypeAcceptsSomeProtocol(t *testing.T) {
	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		support := EndpointSupportFor(channelType)
		acceptsProtocol := support.Chat || support.Responses || support.Claude || support.Gemini
		reason, excepted := channelTypesWithoutATextProtocol[channelType]
		if excepted {
			assert.Falsef(t, acceptsProtocol, "channel type %d is listed as accepting no text protocol (%s) but claims one", channelType, reason)
			continue
		}
		assert.True(t, acceptsProtocol, "channel type %d declares no protocol", channelType)
	}
}

// endpointSupportFlag maps a display endpoint type onto the capability field
// that decides whether the handler forwards that entry. Endpoint types outside
// the four text protocols (rerank, embeddings, video, image, compact, alpha
// search, the search and fetch names, System One) have no capability field and
// are not asserted.
func endpointSupportFlag(endpointType constant.EndpointType) (func(EndpointSupport) bool, bool) {
	switch endpointType {
	case constant.EndpointTypeOpenAI:
		return func(s EndpointSupport) bool { return s.Chat }, true
	case constant.EndpointTypeOpenAIResponse:
		return func(s EndpointSupport) bool { return s.Responses }, true
	case constant.EndpointTypeAnthropic:
		return func(s EndpointSupport) bool { return s.Claude }, true
	case constant.EndpointTypeGemini:
		return func(s EndpointSupport) bool { return s.Gemini }, true
	default:
		return nil, false
	}
}

// driftExceptions names a protocol the display table advertises while the
// capability table declines it. Each entry carries the reason the two may
// differ, so a mismatch never appears silently.
var driftExceptions = []struct {
	endpointType constant.EndpointType
	channelTypes []int
	reason       string
}{
	{
		constant.EndpointTypeOpenAI,
		[]int{constant.ChannelTypeCodex},
		"relay/channel/codex/adaptor.go:56-58 rejects /v1/chat/completions while common/endpoint_type.go:64-70 advertises it",
	},
	{
		constant.EndpointTypeOpenAIResponse,
		[]int{constant.ChannelTypeVLLM, constant.ChannelTypeSGLang},
		"common/advanced_custom_presets.go:14 advertises the passthrough route, but the channel's configured converter decides at runtime",
	},
	{
		constant.EndpointTypeAnthropic,
		[]int{constant.ChannelTypeVLLM, constant.ChannelTypeSGLang},
		"common/advanced_custom_presets.go:14 advertises the passthrough route, but the channel's configured converter decides at runtime",
	},
	{
		constant.EndpointTypeOpenAI,
		[]int{
			constant.ChannelTypeMidjourney, constant.ChannelTypeMidjourneyPlus,
			constant.ChannelTypeSunoAPI, constant.ChannelTypeKling,
			constant.ChannelTypeJimeng, constant.ChannelTypeVidu,
			constant.ChannelTypeDoubaoVideo, constant.ChannelTypeTaskPlugin,
		},
		"the task relay serves these (relay/relay_adaptor.go:144-157), but the display table's default arm still advertises the OpenAI endpoint",
	},
	{
		constant.EndpointTypeOpenAI,
		[]int{constant.ChannelTypeReplicate},
		"relay/channel/replicate/adaptor.go:505-507 refuses ConvertOpenAIRequest, but the display table's default arm still advertises the OpenAI endpoint",
	},
	{
		constant.EndpointTypeOpenAI,
		[]int{constant.ChannelTypeMokaAI},
		"relay/channel/mokaai/adaptor.go:71-77 refuses every relay mode but embeddings, but the display table's default arm still advertises the OpenAI endpoint",
	},
	{
		constant.EndpointTypeOpenAI,
		[]int{constant.ChannelTypeAIProxyLibrary},
		"ChannelType2APIType maps it to APITypeAIProxyLibrary, for which relay/relay_adaptor.go:51-131 returns no adaptor, but the display table's default arm still advertises the OpenAI endpoint",
	},
}

func driftExceptionsByKey() map[string]struct{} {
	excepted := make(map[string]struct{})
	for _, exception := range driftExceptions {
		for _, channelType := range exception.channelTypes {
			excepted[driftKey(channelType, exception.endpointType)] = struct{}{}
		}
	}
	return excepted
}

// The display table in common/endpoint_type.go advertises what a channel
// offers to users; this table decides what the handlers forward. Advertising a
// protocol the gate then rejects is a user-visible lie, so every advertised
// text protocol must be accepted here. The reverse is allowed: the gate may
// accept an entry the display row omits.
func TestAdvertisedEndpointsAreAcceptedByEndpointSupport(t *testing.T) {
	excepted := driftExceptionsByKey()
	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		support := EndpointSupportFor(channelType)
		for _, endpointType := range GetEndpointTypesByChannelType(channelType, "") {
			isAccepted, mapped := endpointSupportFlag(endpointType)
			if !mapped || isAccepted(support) {
				continue
			}
			if _, ok := excepted[driftKey(channelType, endpointType)]; ok {
				continue
			}
			assert.Failf(t, "display advertises a rejected protocol",
				"channel type %d advertises %s but EndpointSupportFor declines it", channelType, endpointType)
		}
	}
}

// An exception that stops matching is stale: the two tables agree again and the
// entry should be deleted rather than left to hide a future mismatch.
func TestDriftExceptionsAreStillNeeded(t *testing.T) {
	for _, exception := range driftExceptions {
		isAccepted, mapped := endpointSupportFlag(exception.endpointType)
		if !assert.True(t, mapped, "unmapped endpoint type in drift exception %v", exception.endpointType) {
			continue
		}
		for _, channelType := range exception.channelTypes {
			advertised := false
			for _, listed := range GetEndpointTypesByChannelType(channelType, "") {
				if listed == exception.endpointType {
					advertised = true
					break
				}
			}
			assert.True(t, advertised && !isAccepted(EndpointSupportFor(channelType)),
				"drift exception for channel type %d and %s is stale: %s",
				channelType, exception.endpointType, exception.reason)
		}
	}
}

func driftKey(channelType int, endpointType constant.EndpointType) string {
	return strconv.Itoa(channelType) + "/" + string(endpointType)
}
