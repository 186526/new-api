package common

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
)

// endpointSupportCases lists every channel type the table names explicitly.
// A channel absent from this list falls through to the chat-only default, which
// TestEveryChannelTypeAcceptsSomeProtocol covers.
var endpointSupportCases = []struct {
	name        string
	channelType int
	want        EndpointSupport
}{
	{
		"openai", constant.ChannelTypeOpenAI,
		EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true},
	},
	{
		"azure", constant.ChannelTypeAzure,
		EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true},
	},
	{
		"openrouter", constant.ChannelTypeOpenRouter,
		EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true},
	},
	{
		"xinference", constant.ChannelTypeXinference,
		EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true},
	},
	{
		"codex", constant.ChannelTypeCodex,
		EndpointSupport{Responses: true},
	},
	{
		"newapi", constant.ChannelTypeNewAPI,
		EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true},
	},
	{
		"sub2api", constant.ChannelTypeSub2API,
		EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true},
	},
	{
		"moonshot", constant.ChannelTypeMoonshot,
		EndpointSupport{Chat: true, Responses: true, Claude: true},
	},
	{
		"xai", constant.ChannelTypeXai,
		EndpointSupport{Chat: true, Responses: true},
	},
	{
		"deepseek", constant.ChannelTypeDeepSeek,
		EndpointSupport{Chat: true, Responses: true, Claude: true},
	},
	{
		"volcengine", constant.ChannelTypeVolcEngine,
		EndpointSupport{Chat: true, Responses: true, Claude: true},
	},
	{
		"anthropic", constant.ChannelTypeAnthropic,
		EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true},
	},
	{
		"gemini", constant.ChannelTypeGemini,
		EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true},
	},
	{
		"vertexai", constant.ChannelTypeVertexAi,
		EndpointSupport{Chat: true, Claude: true, Gemini: true},
	},
	{
		"antigravity", constant.ChannelTypeAntigravity,
		EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true},
	},
	{
		"aws", constant.ChannelTypeAws,
		EndpointSupport{Chat: true, Claude: true},
	},
	{
		"cloudflare", constant.ChannelCloudflare,
		EndpointSupport{Chat: true, Responses: true},
	},
	{
		"mistral", constant.ChannelTypeMistral,
		EndpointSupport{Chat: true, Claude: true},
	},
	{
		"jina", constant.ChannelTypeJina,
		EndpointSupport{},
	},
	{
		"advancedcustom", constant.ChannelTypeAdvancedCustom,
		EndpointSupport{Chat: true},
	},
	{
		"vllm", constant.ChannelTypeVLLM,
		EndpointSupport{Chat: true},
	},
	{
		"sglang", constant.ChannelTypeSGLang,
		EndpointSupport{Chat: true},
	},
	{
		"tencent", constant.ChannelTypeTencent,
		EndpointSupport{Chat: true},
	},
	{
		"baidu", constant.ChannelTypeBaidu,
		EndpointSupport{Chat: true},
	},
}

func TestEndpointSupportByChannelType(t *testing.T) {
	for _, tc := range endpointSupportCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, EndpointSupportFor(tc.channelType))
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

// Mistral's Responses cell is deliberately false: the passthrough in
// relay/channel/mistral/adaptor.go:84-92 is scheduled for deletion, after which
// inbound Responses requests are converted to chat.
func TestMistralChannelDoesNotAcceptResponses(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelTypeMistral).Responses)
}

func TestJinaChannelAcceptsNoTextProtocol(t *testing.T) {
	assert.Equal(t, EndpointSupport{}, EndpointSupportFor(constant.ChannelTypeJina))
}

// These channel types are served by a runtime-selected route, or serve entries
// outside the four text protocols, so none of the four cells describes them:
// an AdvancedCustom channel resolves its converter from the channel's own
// config, Tencent picks between its own adaptor and the OpenAI one from the key
// shape, Jina serves rerank and embeddings, and Sora serves video.
var channelTypesWithoutATextProtocol = map[int]string{
	constant.ChannelTypeAdvancedCustom: "route converter chosen by the channel config",
	constant.ChannelTypeTencent:        "adaptor chosen from the key shape at dispatch",
	constant.ChannelTypeJina:           "serves rerank and embeddings only",
	constant.ChannelTypeSora:           "serves video only",
}

func TestEveryChannelTypeAcceptsSomeProtocol(t *testing.T) {
	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		if reason, ok := channelTypesWithoutATextProtocol[channelType]; ok {
			t.Logf("channel type %d skipped: %s", channelType, reason)
			continue
		}
		support := EndpointSupportFor(channelType)
		acceptsProtocol := support.Chat || support.Responses || support.Claude || support.Gemini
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
	channelType  int
	endpointType constant.EndpointType
	reason       string
}{
	{
		constant.ChannelTypeCodex,
		constant.EndpointTypeOpenAI,
		"relay/channel/codex/adaptor.go:56-58 rejects /v1/chat/completions while common/endpoint_type.go:64-70 advertises it",
	},
	{
		constant.ChannelTypeVLLM,
		constant.EndpointTypeOpenAIResponse,
		"common/advanced_custom_presets.go:14 advertises the passthrough route, but the channel's configured converter decides at runtime",
	},
	{
		constant.ChannelTypeVLLM,
		constant.EndpointTypeAnthropic,
		"common/advanced_custom_presets.go:14 advertises the passthrough route, but the channel's configured converter decides at runtime",
	},
	{
		constant.ChannelTypeSGLang,
		constant.EndpointTypeOpenAIResponse,
		"common/advanced_custom_presets.go:14 advertises the passthrough route, but the channel's configured converter decides at runtime",
	},
	{
		constant.ChannelTypeSGLang,
		constant.EndpointTypeAnthropic,
		"common/advanced_custom_presets.go:14 advertises the passthrough route, but the channel's configured converter decides at runtime",
	},
}

// The display table in common/endpoint_type.go advertises what a channel
// offers to users; this table decides what the handlers forward. Advertising a
// protocol the gate then rejects is a user-visible lie, so every advertised
// text protocol must be accepted here. The reverse is allowed: the gate may
// accept an entry the display row omits.
func TestAdvertisedEndpointsAreAcceptedByEndpointSupport(t *testing.T) {
	excepted := make(map[string]struct{}, len(driftExceptions))
	for _, exception := range driftExceptions {
		excepted[driftKey(exception.channelType, exception.endpointType)] = struct{}{}
	}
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
		advertised := false
		for _, listed := range GetEndpointTypesByChannelType(exception.channelType, "") {
			if listed == exception.endpointType {
				advertised = true
				break
			}
		}
		isAccepted, mapped := endpointSupportFlag(exception.endpointType)
		if !assert.True(t, mapped, "unmapped endpoint type in drift exception %v", exception.endpointType) {
			continue
		}
		assert.True(t, advertised && !isAccepted(EndpointSupportFor(exception.channelType)),
			"drift exception for channel type %d and %s is stale: %s",
			exception.channelType, exception.endpointType, exception.reason)
	}
}

func driftKey(channelType int, endpointType constant.EndpointType) string {
	return strconv.Itoa(channelType) + "/" + string(endpointType)
}
