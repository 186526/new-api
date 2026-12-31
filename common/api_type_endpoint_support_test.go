package common

import (
	"strconv"
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/stretchr/testify/assert"
)

// chatOnly is the cell set of a channel whose adaptor implements
// ConvertOpenAIRequest only.
var chatOnly = EndpointSupport{Chat: true}

// legacyEndpointSupportCases names every channel type in constant.ChannelTypeNames,
// with the cells only the channel's own Convert*Request methods serve. It pins
// common.LegacyEndpointSupportFor, the table the handlers used before the
// protocol bridge and the one the bridge reads to keep a direction the adaptor
// already serves on its existing path.
var legacyEndpointSupportCases = []struct {
	name        string
	channelType int
	want        EndpointSupport
}{
	{"typesafe", constant.ChannelTypeTypeSafe, EndpointSupport{}},
	{"compatible", constant.ChannelTypeSystemOneCompatible, EndpointSupport{}},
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
	{"vllm", constant.ChannelTypeVLLM, EndpointSupport{Chat: true, Responses: true, Claude: true}},
	{"sglang", constant.ChannelTypeSGLang, EndpointSupport{Chat: true, Responses: true, Claude: true}},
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

func TestLegacyEndpointSupportByChannelType(t *testing.T) {
	for _, tc := range legacyEndpointSupportCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, LegacyEndpointSupportFor(tc.channelType))
		})
	}
}

// With the bridge on, the capability table depends on whether the channel has a
// native relay format: a channel that has one serves all four inbound protocols,
// and a channel that has none serves nothing. The cells the adaptor happens to
// serve natively no longer narrow the table. The preset channels are the one
// carve-out, because their route list replaces the channel's and the adaptor
// resolves a route from the inbound path.
func TestEndpointSupportIsAllOrNothingForAChannelWithANativeFormat(t *testing.T) {
	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		_, native := NativeRelayFormatFor(channelType)
		want := EndpointSupport{}
		if native {
			want = allInboundProtocols
			if preset := GetAdvancedCustomPreset(channelType); preset != nil {
				want = presetEndpointSupport(preset)
			}
		}
		assert.Equalf(t, want, EndpointSupportFor(channelType),
			"channel type %d: native format reported as %t", channelType, native)
	}
}

// Switching the bridge off must restore the adaptor table exactly, because that
// is what every handler did before the bridge existed.
func TestEndpointSupportFallsBackToTheLegacyTableWhenTheBridgeIsOff(t *testing.T) {
	restore := SetProtocolBridgeEnabledSource(func() bool { return false })
	t.Cleanup(func() { SetProtocolBridgeEnabledSource(restore) })

	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		assert.Equalf(t, LegacyEndpointSupportFor(channelType), EndpointSupportFor(channelType),
			"channel type %d must report the adaptor table while the bridge is off", channelType)
	}
}

// The bridge is on when no setting package registered a getter, which is the
// default this package falls back to. The setting package's own test pins that
// its default carries the same value.
func TestProtocolBridgeDefaultsToOn(t *testing.T) {
	assert.True(t, protocolBridgeEnabled())
}

// Every channel type that carries a name must have exactly one row of its own,
// so no named channel can inherit the OpenAI fold by omission, and no row may
// pin a channel number the rest of the tree does not name.
func TestEveryNamedChannelTypeHasItsOwnRow(t *testing.T) {
	named := make(map[int]struct{}, len(legacyEndpointSupportCases))
	for _, tc := range legacyEndpointSupportCases {
		if !assert.Truef(t, hasChannelTypeName(tc.channelType),
			"case %q pins channel type %d, which carries no name", tc.name, tc.channelType) {
			continue
		}
		_, duplicate := named[tc.channelType]
		assert.Falsef(t, duplicate, "channel type %d appears twice in legacyEndpointSupportCases", tc.channelType)
		named[tc.channelType] = struct{}{}
	}
	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		if !hasChannelTypeName(channelType) {
			continue
		}
		_, listed := named[channelType]
		assert.Truef(t, listed, "channel type %d (%s) is named but has no row in legacyEndpointSupportCases",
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

// The cells below look like the opposite of what the channel's name suggests, so
// each one is pinned on the legacy table, which the bridge reads to decide which
// direction an adaptor already serves.

func TestCodexChannelDoesNotAcceptChatNatively(t *testing.T) {
	assert.False(t, LegacyEndpointSupportFor(constant.ChannelTypeCodex).Chat)
	assert.True(t, EndpointSupportFor(constant.ChannelTypeCodex).Chat,
		"the bridge converts chat to the Responses body the Codex adaptor writes")
}

func TestMoonshotChannelDoesNotAcceptGeminiNatively(t *testing.T) {
	assert.False(t, LegacyEndpointSupportFor(constant.ChannelTypeMoonshot).Gemini)
	assert.True(t, EndpointSupportFor(constant.ChannelTypeMoonshot).Gemini)
}

func TestCloudflareChannelDoesNotAcceptClaudeNatively(t *testing.T) {
	assert.False(t, LegacyEndpointSupportFor(constant.ChannelCloudflare).Claude)
}

func TestVertexChannelDoesNotAcceptResponsesNatively(t *testing.T) {
	assert.False(t, LegacyEndpointSupportFor(constant.ChannelTypeVertexAi).Responses)
}

func TestAwsChannelDoesNotAcceptResponsesNatively(t *testing.T) {
	assert.False(t, LegacyEndpointSupportFor(constant.ChannelTypeAws).Responses)
}

func TestDeepSeekChannelAcceptsResponses(t *testing.T) {
	assert.True(t, LegacyEndpointSupportFor(constant.ChannelTypeDeepSeek).Responses)
}

func TestVolcEngineChannelAcceptsResponses(t *testing.T) {
	assert.True(t, LegacyEndpointSupportFor(constant.ChannelTypeVolcEngine).Responses)
}

func TestAnthropicChannelAcceptsResponses(t *testing.T) {
	assert.True(t, LegacyEndpointSupportFor(constant.ChannelTypeAnthropic).Responses)
}

// Ollama's chat cell is true even though its GetRequestURL returns the native
// /api/chat path by default: the adaptor converts the OpenAI body into the
// Ollama one, so the entry is served either way.
func TestOllamaChannelAcceptsChat(t *testing.T) {
	assert.True(t, LegacyEndpointSupportFor(constant.ChannelTypeOllama).Chat)
}

// SiliconFlow and BaiduV2 both delegate ConvertClaudeRequest to the OpenAI
// adaptor, which builds a chat body, but neither sends it to an entry that
// accepts it: SiliconFlow forwards the client's /v1/messages path unchanged and
// BaiduV2 refuses every relay mode but chat, embeddings, images and rerank. The
// mismatched pair cannot be served natively, so the legacy Claude cell is false.
func TestSiliconFlowChannelDoesNotAcceptClaude(t *testing.T) {
	assert.False(t, LegacyEndpointSupportFor(constant.ChannelTypeSiliconFlow).Claude)
}

func TestBaiduV2ChannelDoesNotAcceptClaude(t *testing.T) {
	assert.False(t, LegacyEndpointSupportFor(constant.ChannelTypeBaiduV2).Claude)
}

// Mistral's Responses cell is false on the legacy table: ConvertOpenAIResponsesRequest
// answers 400 for the protocol, while the Claude cell is true because
// ConvertClaudeRequest converts to chat. The bridge serves the direction anyway
// by converting the Responses request into the chat body the adaptor builds.
func TestMistralChannelDoesNotAcceptResponsesNatively(t *testing.T) {
	assert.False(t, LegacyEndpointSupportFor(constant.ChannelTypeMistral).Responses)
	assert.True(t, EndpointSupportFor(constant.ChannelTypeMistral).Responses)
}

// These channel types accept none of the four text protocols, so each one needs
// a reason recorded here rather than a bare false.
var channelTypesWithoutATextProtocol = map[int]string{
	constant.ChannelTypeTypeSafe:            "served by the decision executor",
	constant.ChannelTypeSystemOneCompatible: "served by the decision executor",
	constant.ChannelTypeJina:                "serves rerank and embeddings only",
	constant.ChannelTypeMokaAI:              "serves embeddings only; ConvertOpenAIRequest reports not implemented for the chat mode",
	constant.ChannelTypeReplicate:           "serves image predictions only",
	constant.ChannelTypeAIProxyLibrary:      "ChannelType2APIType maps it to an api type GetAdaptor does not serve",
	constant.ChannelTypeMidjourney:          "served by the task relay",
	constant.ChannelTypeMidjourneyPlus:      "served by the task relay",
	constant.ChannelTypeSunoAPI:             "served by the task relay",
	constant.ChannelTypeKling:               "served by the task relay",
	constant.ChannelTypeJimeng:              "served by the task relay; its adaptor refuses SetupRequestHeader",
	constant.ChannelTypeVidu:                "served by the task relay",
	constant.ChannelTypeDoubaoVideo:         "served by the task relay",
	constant.ChannelTypeSora:                "served by the task relay",
	constant.ChannelTypeTaskPlugin:          "served by the task relay, which ChannelType2APIType keeps away from the OpenAI adaptor",
}

// A channel with no text protocol is legitimate only where NativeRelayFormatFor
// says so, and a channel it marks as having none must appear here with its
// reason: the two sets are asserted in both directions so neither drifts.
func TestEveryChannelTypeAcceptsSomeProtocol(t *testing.T) {
	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		support := EndpointSupportFor(channelType)
		acceptsProtocol := support.Chat || support.Responses || support.Claude || support.Gemini
		_, native := NativeRelayFormatFor(channelType)
		reason, excepted := channelTypesWithoutATextProtocol[channelType]
		if excepted {
			assert.Falsef(t, native, "channel type %d is listed as having no native text format (%s) but reports one", channelType, reason)
			assert.Falsef(t, acceptsProtocol, "channel type %d is listed as accepting no text protocol (%s) but claims one", channelType, reason)
			continue
		}
		assert.Truef(t, native, "channel type %d (%s) reports no native text format",
			channelType, constant.GetChannelTypeName(channelType))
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

// displayedTextModelNames covers the model-name branches the display table has:
// an ordinary chat name, a Responses-only name, an image name, and the empty
// name the pricing cache passes for an ability that carries no model. A branch
// keyed on the model name must not add or drop a text protocol, because
// EndpointSupportFor decides that from the channel type alone. The branches for
// the two capability names and the System One prefix replace the list outright
// and are asserted separately.
var displayedTextModelNames = []string{"", "gpt-4o", "o3-pro", "dall-e-3"}

// The display table in common/endpoint_type.go and the capability table in
// common/api_type.go must name the same four text protocols for every channel
// type and every model name, in both directions: advertising an entry the
// handler rejects is a user-visible lie, and hiding an entry the handler
// accepts drops a protocol the channel actually serves. Both directions are
// asserted in one pass so a one-sided fix cannot pass.
func TestDisplayedTextEndpointsEqualEndpointSupport(t *testing.T) {
	textEndpoints := []constant.EndpointType{
		constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeAnthropic, constant.EndpointTypeGemini,
	}
	for _, modelName := range displayedTextModelNames {
		for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
			support := EndpointSupportFor(channelType)
			advertised := make(map[constant.EndpointType]bool, len(textEndpoints))
			for _, endpointType := range GetEndpointTypesByChannelType(channelType, modelName) {
				if _, mapped := endpointSupportFlag(endpointType); mapped {
					advertised[endpointType] = true
				}
			}
			for _, endpointType := range textEndpoints {
				isAccepted, _ := endpointSupportFlag(endpointType)
				assert.Equalf(t, isAccepted(support), advertised[endpointType],
					"channel type %d with model %q: display and capability disagree on %s",
					channelType, modelName, endpointType)
			}
		}
	}
}

// The two capability names replace the text list rather than extend it, so they
// are outside the equality above. Each one names every route that speaks it, on
// any channel type that carries the name.
func TestCapabilityNamesReplaceTheTextEndpoints(t *testing.T) {
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeDeepSeekToolsSearch,
		constant.EndpointTypeMoonshotServiceSearch,
	}, GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, constant.ToolsSearchModel))
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeDeepSeekToolsFetch,
		constant.EndpointTypeMoonshotServiceFetch,
	}, GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, constant.ToolsFetchModel))
}

// The two capability names expand on every channel type, because the providers
// that serve them are not all bound to a channel. A fetch route reaches the
// in-process local fetcher from any channel, a search route reaches the globally
// configured Exa credential from any channel, and an AdvancedCustom channel can
// carry its own per-operation Exa endpoint. Restricting the names to the channel
// types pkg/toolcatalog registers would therefore drop the badge for a model
// carried only by one of the other channels, which is the same misreport in the
// other direction.
func TestCapabilityNamesExpandOnEveryChannelType(t *testing.T) {
	cases := map[string][]constant.EndpointType{
		constant.ToolsSearchModel: {
			constant.EndpointTypeDeepSeekToolsSearch,
			constant.EndpointTypeMoonshotServiceSearch,
		},
		constant.ToolsFetchModel: {
			constant.EndpointTypeDeepSeekToolsFetch,
			constant.EndpointTypeMoonshotServiceFetch,
		},
	}
	for modelName, want := range cases {
		for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
			assert.Equalf(t, want, GetEndpointTypesByChannelType(channelType, modelName),
				"channel type %d must advertise %q with every route that speaks it", channelType, modelName)
		}
	}
}

// A decision model is served only by the System One contract on the channels
// SystemOneHelper accepts, so those name that endpoint alone rather than a text
// protocol. The remaining channels reject the contract with a 400 before the
// request is converted, so a decision model there keeps the channel's own text
// entries and gains no systemone badge.
func TestSystemOneEndpointIsGatedOnTheServingChannel(t *testing.T) {
	systemOneModel := constant.SystemOneModelPrefix + "decide"
	for _, channelType := range []int{
		constant.ChannelTypeOpenAI, constant.ChannelTypeNewAPI, constant.ChannelTypeAdvancedCustom,
	} {
		assert.Equalf(t, []constant.EndpointType{constant.EndpointTypeSystemOne},
			GetEndpointTypesByChannelType(channelType, systemOneModel),
			"channel type %d serves System One", channelType)
	}
	for _, channelType := range []int{
		constant.ChannelTypeJina, constant.ChannelTypeMokaAI,
		constant.ChannelTypeReplicate, constant.ChannelTypeSora, constant.ChannelTypeMistral,
	} {
		assert.NotContainsf(t, GetEndpointTypesByChannelType(channelType, systemOneModel),
			constant.EndpointTypeSystemOne, "channel type %d refuses System One", channelType)
	}
}

// The non-text entries come from the adaptor that serves them, not from the
// capability table, so each one is pinned here with its reason rather than
// derived. A channel absent from this list advertises no non-text entry.
func TestNonTextEndpointsComeFromTheirAdaptor(t *testing.T) {
	cases := []struct {
		name        string
		channelType int
		modelName   string
		want        []constant.EndpointType
	}{
		{"jina serves rerank and embeddings", constant.ChannelTypeJina, "jina-reranker-v2",
			[]constant.EndpointType{constant.EndpointTypeJinaRerank, constant.EndpointTypeEmbeddings}},
		{"mokaai serves embeddings", constant.ChannelTypeMokaAI, "m3e-base",
			[]constant.EndpointType{constant.EndpointTypeEmbeddings}},
		{"replicate serves image predictions", constant.ChannelTypeReplicate, "flux-1.1-pro",
			[]constant.EndpointType{constant.EndpointTypeImageGeneration}},
		{"sora serves video", constant.ChannelTypeSora, "sora-2",
			[]constant.EndpointType{constant.EndpointTypeOpenAIVideo}},
		{"newapi carries compaction and alpha search", constant.ChannelTypeNewAPI, "gpt-5",
			[]constant.EndpointType{
				constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse,
				constant.EndpointTypeOpenAIResponseCompact, constant.EndpointTypeAnthropic,
				constant.EndpointTypeGemini, constant.EndpointTypeOpenAIAlphaSearch,
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.ElementsMatch(t, tc.want, GetEndpointTypesByChannelType(tc.channelType, tc.modelName))
		})
	}
}

// A channel type with no text protocol and no non-text entry advertises
// nothing, so its card carries no badge instead of a foreign one.
func TestChannelsWithoutAnEndpointAdvertiseNothing(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeAIProxyLibrary, constant.ChannelTypeTaskPlugin,
		constant.ChannelTypeMidjourney, constant.ChannelTypeKling,
	} {
		assert.Empty(t, GetEndpointTypesByChannelType(channelType, "any-model"),
			"channel type %d should advertise no endpoint", channelType)
	}
}
