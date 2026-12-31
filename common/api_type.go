package common

import (
	"sync/atomic"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relaykit/dto"
)

func ChannelType2APIType(channelType int) (int, bool) {
	apiType := -1
	switch channelType {
	case constant.ChannelTypeOpenAI:
		apiType = constant.APITypeOpenAI
	case constant.ChannelTypeAnthropic:
		apiType = constant.APITypeAnthropic
	case constant.ChannelTypeBaidu:
		apiType = constant.APITypeBaidu
	case constant.ChannelTypePaLM:
		apiType = constant.APITypePaLM
	case constant.ChannelTypeZhipu:
		apiType = constant.APITypeZhipu
	case constant.ChannelTypeAli:
		apiType = constant.APITypeAli
	case constant.ChannelTypeXunfei:
		apiType = constant.APITypeXunfei
	case constant.ChannelTypeAIProxyLibrary:
		apiType = constant.APITypeAIProxyLibrary
	case constant.ChannelTypeTencent:
		apiType = constant.APITypeTencent
	case constant.ChannelTypeGemini:
		apiType = constant.APITypeGemini
	case constant.ChannelTypeZhipu_v4:
		apiType = constant.APITypeZhipuV4
	case constant.ChannelTypeOllama:
		apiType = constant.APITypeOllama
	case constant.ChannelTypePerplexity:
		apiType = constant.APITypePerplexity
	case constant.ChannelTypeAws:
		apiType = constant.APITypeAws
	case constant.ChannelTypeCohere:
		apiType = constant.APITypeCohere
	case constant.ChannelTypeDify:
		apiType = constant.APITypeDify
	case constant.ChannelTypeJina:
		apiType = constant.APITypeJina
	case constant.ChannelCloudflare:
		apiType = constant.APITypeCloudflare
	case constant.ChannelTypeSiliconFlow:
		apiType = constant.APITypeSiliconFlow
	case constant.ChannelTypeVertexAi:
		apiType = constant.APITypeVertexAi
	case constant.ChannelTypeMistral:
		apiType = constant.APITypeMistral
	case constant.ChannelTypeDeepSeek:
		apiType = constant.APITypeDeepSeek
	case constant.ChannelTypeMokaAI:
		apiType = constant.APITypeMokaAI
	case constant.ChannelTypeVolcEngine:
		apiType = constant.APITypeVolcEngine
	case constant.ChannelTypeBaiduV2:
		apiType = constant.APITypeBaiduV2
	case constant.ChannelTypeOpenRouter:
		apiType = constant.APITypeOpenRouter
	case constant.ChannelTypeXinference:
		apiType = constant.APITypeXinference
	case constant.ChannelTypeXai:
		apiType = constant.APITypeXai
	case constant.ChannelTypeCoze:
		apiType = constant.APITypeCoze
	case constant.ChannelTypeJimeng:
		apiType = constant.APITypeJimeng
	case constant.ChannelTypeMoonshot:
		apiType = constant.APITypeMoonshot
	case constant.ChannelTypeSubmodel:
		apiType = constant.APITypeSubmodel
	case constant.ChannelTypeMiniMax:
		apiType = constant.APITypeMiniMax
	case constant.ChannelTypeReplicate:
		apiType = constant.APITypeReplicate
	case constant.ChannelTypeCodex:
		apiType = constant.APITypeCodex
	case constant.ChannelTypeTypeSafe:
		apiType = constant.APITypeTypeSafe
	case constant.ChannelTypeSystemOneCompatible:
		apiType = constant.APITypeSystemOneCompatible
	case constant.ChannelTypeAntigravity:
		apiType = constant.APITypeAntigravity
	case constant.ChannelTypeAdvancedCustom, constant.ChannelTypeVLLM, constant.ChannelTypeSGLang:
		apiType = constant.APITypeAdvancedCustom
	case constant.ChannelTypeSub2API:
		apiType = constant.APITypeSub2API
	case constant.ChannelTypeNewAPI:
		apiType = constant.APITypeNewAPI
	}
	if apiType == -1 {
		// Task plugin channels are served by the task relay and must never
		// fall back to the OpenAI adaptor.
		if channelType == constant.ChannelTypeTaskPlugin {
			return -1, false
		}
		return constant.APITypeOpenAI, false
	}
	return apiType, true
}

func SupportsResponsesCompact(channelType, apiType int) bool {
	// A Custom channel's base URL is the exact upstream endpoint; the adaptor
	// forwards it unchanged and cannot append /responses/compact.
	if channelType == constant.ChannelTypeCustom {
		return false
	}
	// VLLM and SGLang serve the preset route table only. Their defaults have no
	// compact route, so the advanced-custom adaptor would reject the path.
	if preset := GetAdvancedCustomPreset(channelType); preset != nil {
		return preset.SupportsPathForModel("/v1/responses/compact", "")
	}
	switch apiType {
	case constant.APITypeOpenAI,
		constant.APITypeCodex,
		constant.APITypeAdvancedCustom,
		constant.APITypeSub2API,
		constant.APITypeNewAPI:
		return true
	default:
		return false
	}
}

// EndpointSupport describes which inbound protocols a channel type accepts. A
// true cell means the relay serves that entry, whether the adaptor converts the
// body itself, forwards it natively, or the writer bridge in
// relay/protocol_bridge.go converts it to and from the channel's native format.
type EndpointSupport struct {
	Chat      bool // /v1/chat/completions
	Responses bool // /v1/responses
	Claude    bool // /v1/messages
	Gemini    bool // /v1beta/models/*:generateContent
}

// allInboundProtocols is the cell set of a channel the relay serves all four
// inbound formats for, natively or through the writer bridge.
var allInboundProtocols = EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true}

// protocolBridgeEnabledSource is the getter the capability table reads. The
// setting lives in setting/model_setting, which imports this package and
// therefore cannot be imported back; that package registers its getter through
// SetProtocolBridgeEnabledSource at init, and without a registered source the
// bridge is on, which is the default the setting carries.
//
// It is an atomic pointer rather than a plain function value because the
// test-only setter writes it after requests have started reading it. In
// production the write happens once at init and the load is already safe, but a
// test that switches the bridge per case would otherwise be a write-after-start
// data race under -race.
var protocolBridgeEnabledSource = defaultProtocolBridgeEnabledSource()

// defaultProtocolBridgeEnabledSource leaves the bridge on when the setting
// package has not registered its getter yet.
func defaultProtocolBridgeEnabledSource() *atomic.Pointer[func() bool] {
	source := new(atomic.Pointer[func() bool])
	getter := func() bool { return true }
	source.Store(&getter)
	return source
}

// protocolBridgeEnabled reports whether the bridge is on for a new attempt.
func protocolBridgeEnabled() bool {
	source := protocolBridgeEnabledSource.Load()
	if source == nil {
		return true
	}
	return (*source)()
}

// SetProtocolBridgeEnabledSource installs the getter the capability table reads.
// It returns the previous getter so tests can restore it.
func SetProtocolBridgeEnabledSource(source func() bool) func() bool {
	previous := protocolBridgeEnabledSource.Load()
	if source != nil {
		protocolBridgeEnabledSource.Store(&source)
	}
	if previous == nil {
		return nil
	}
	return *previous
}

// EndpointSupportFor reports the inbound protocols a channel type accepts, so a
// handler can reject an entry the channel cannot serve before the converter
// runs. The retry loop has already pre-consumed the request's billing when a
// handler runs, so the rejection is not ahead of that reservation: it is
// retry-free, which is what lets the attempt be refunded rather than charged.
//
// A channel with a native relay format serves every inbound protocol: the
// adaptor converts or forwards the one it speaks natively, and
// relay/protocol_bridge.go converts the other three to and from that native
// format. A channel without one (the task relay, and the adaptors that answer
// only embeddings, rerank or image predictions) serves none of them. With the
// bridge switched off the table falls back to the adaptor's own converters,
// which is what LegacyEndpointSupportFor records.
//
// The preset channels are the exception to the four cells: their routes replace
// the channel's route list wholesale and relay/channel/advancedcustom resolves a
// route from the inbound path, so a path the preset does not declare answers 500
// however convertible its body is. Their cells therefore come from those routes.
func EndpointSupportFor(channelType int) EndpointSupport {
	if !protocolBridgeEnabled() {
		return LegacyEndpointSupportFor(channelType)
	}
	if _, ok := NativeRelayFormatFor(channelType); !ok {
		return EndpointSupport{}
	}
	if preset := GetAdvancedCustomPreset(channelType); preset != nil {
		return presetEndpointSupport(preset)
	}
	return allInboundProtocols
}

// presetEndpointSupport reads the text cells a preset's route list declares. It
// reads the same function the display table uses, so the badge and the entry
// cannot name different protocols. The preset carries no per-model route
// constraint (common.GetAdvancedCustomPreset returns a fixed default), so the
// empty model name matches every route.
func presetEndpointSupport(preset *dto.AdvancedCustomConfig) EndpointSupport {
	support := EndpointSupport{}
	for _, endpointType := range preset.SupportedEndpointTypesForModel("") {
		switch endpointType {
		case constant.EndpointTypeOpenAI:
			support.Chat = true
		case constant.EndpointTypeOpenAIResponse:
			support.Responses = true
		case constant.EndpointTypeAnthropic:
			support.Claude = true
		case constant.EndpointTypeGemini:
			support.Gemini = true
		}
	}
	return support
}

// LegacyEndpointSupportFor reports the inbound protocols a channel type serves
// through its adaptor's own request converters, without the protocol bridge.
// Every channel type that carries a name has its own arm, because the adaptor
// behind a name is what decides the cells; the default arm covers only the
// unnamed channel numbers. The relay reads it to keep a direction the adaptor
// already serves on its existing path and to bridge only the directions it does
// not.
func LegacyEndpointSupportFor(channelType int) EndpointSupport {
	switch channelType {
	case constant.ChannelTypeTypeSafe, constant.ChannelTypeSystemOneCompatible:
		return EndpointSupport{}
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure,
		constant.ChannelTypeOpenAIMax, constant.ChannelTypeOhMyGPT,
		constant.ChannelTypeAILS, constant.ChannelTypeAIProxy,
		constant.ChannelTypeAPI2GPT, constant.ChannelTypeAIGC2D,
		constant.ChannelType360, constant.ChannelTypeFastGPT,
		constant.ChannelTypeLingYiWanWu, constant.ChannelTypeOpenRouter,
		constant.ChannelTypeXinference:
		// These resolve to relay/channel/openai, whose converters turn Claude
		// and Gemini into chat and forward Responses.
		return allInboundProtocols
	case constant.ChannelTypeCustom:
		// GetRequestURL returns the configured base URL unchanged for every
		// entry, so only the formats the OpenAI adaptor rewrites into a chat body
		// reach it as the address expects: Chat, Claude and Gemini. A Responses
		// body is forwarded as it is, and the configured address is a chat one.
		return EndpointSupport{Chat: true, Claude: true, Gemini: true}
	case constant.ChannelTypeNewAPI, constant.ChannelTypeSub2API:
		return allInboundProtocols
	case constant.ChannelTypeAnthropic, constant.ChannelTypeGemini:
		return allInboundProtocols
	case constant.ChannelTypeAntigravity:
		return allInboundProtocols
	case constant.ChannelTypeZhipu_v4:
		// Gemini is converted to chat, Claude is delegated to the Claude adaptor
		// on the channel's Anthropic entry, and Responses forwards.
		return allInboundProtocols
	case constant.ChannelTypeCodex:
		// The Codex adaptor rejects /v1/chat/completions, so only Responses is
		// served natively.
		return EndpointSupport{Responses: true}
	case constant.ChannelTypeMoonshot:
		// The Moonshot adaptor forwards Responses and delegates Claude to the
		// Claude adaptor, but its Gemini entry is unimplemented.
		return EndpointSupport{Chat: true, Responses: true, Claude: true}
	case constant.ChannelTypeDeepSeek, constant.ChannelTypeVolcEngine:
		// Responses forwards natively; Claude is converted first.
		return EndpointSupport{Chat: true, Responses: true, Claude: true}
	case constant.ChannelTypeOllama:
		// Chat is served: the adaptor converts the OpenAI body to the native
		// /api/chat one, or forwards it when the channel opts into the OpenAI
		// endpoint. Responses is forwarded to /v1/responses and Claude is
		// delegated to the Claude adaptor. Gemini is unimplemented.
		return EndpointSupport{Chat: true, Responses: true, Claude: true}
	case constant.ChannelTypeAli:
		// Claude is served natively for the Anthropic-compatible models and
		// converted to chat for the rest; Responses forwards and Gemini is
		// unimplemented.
		return EndpointSupport{Chat: true, Responses: true, Claude: true}
	case constant.ChannelTypePerplexity:
		// Claude is converted by the OpenAI adaptor and Responses forwards to
		// /v1/responses; Gemini is unimplemented.
		return EndpointSupport{Chat: true, Responses: true, Claude: true}
	case constant.ChannelTypeVertexAi:
		return EndpointSupport{Chat: true, Claude: true, Gemini: true}
	case constant.ChannelTypeAws:
		// Bedrock serves Anthropic natively; a chat request is converted to an
		// Anthropic body, or to a Nova one, before it is sent.
		return EndpointSupport{Chat: true, Claude: true}
	case constant.ChannelTypeMiniMax:
		// Claude is delegated to the Claude adaptor on /anthropic/v1/messages;
		// every other entry is chat, TTS or images, and Responses is unimplemented.
		return EndpointSupport{Chat: true, Claude: true}
	case constant.ChannelTypeMistral:
		// Claude is converted to chat by ConvertClaudeRequest. Responses is
		// refused because ConvertOpenAIResponsesRequest answers 400: the Mistral
		// upstream serves the protocol, but the body it accepts there is not the
		// one the converter builds, so the request is not converted at all.
		return EndpointSupport{Chat: true, Claude: true}
	case constant.ChannelTypeXai, constant.ChannelCloudflare:
		return EndpointSupport{Chat: true, Responses: true}
	case constant.ChannelTypePaLM, constant.ChannelTypeBaidu,
		constant.ChannelTypeZhipu, constant.ChannelTypeXunfei,
		constant.ChannelTypeCohere, constant.ChannelTypeDify,
		constant.ChannelTypeCoze, constant.ChannelTypeSubmodel:
		// Each of these adaptors implements ConvertOpenAIRequest only; Claude,
		// Gemini and Responses all report "not implemented".
		return EndpointSupport{Chat: true}
	case constant.ChannelTypeTencent:
		// The dispatch adaptor picks between the Tencent and OpenAI adaptors
		// from the key shape, which is unknown before dispatch, so only chat is
		// claimed.
		return EndpointSupport{Chat: true}
	case constant.ChannelTypeAdvancedCustom:
		// The route the request matches names its own converter, and the adaptor's
		// four Convert*Request methods each dispatch on it, so a channel whose
		// routes declare the converters it needs serves all four inbound formats.
		// A request no route matches is refused by the adaptor's own route
		// resolution, not by this table.
		return allInboundProtocols
	case constant.ChannelTypeVLLM, constant.ChannelTypeSGLang:
		// model.Channel.Validate and GetOtherSettings replace the routes of these
		// two with common.GetAdvancedCustomPreset, whose native routes cover chat,
		// Responses and Messages, so an operator cannot remove those three entries
		// and the adaptor converts each of them. Gemini has no preset route.
		return EndpointSupport{Chat: true, Responses: true, Claude: true}
	case constant.ChannelTypeSiliconFlow:
		// ConvertClaudeRequest delegates to the OpenAI adaptor, which builds a
		// chat body, while GetRequestURL forwards the client's /v1/messages path
		// unchanged: body and upstream entry do not match, so the entry cannot be
		// served. Gemini and Responses are unimplemented.
		return EndpointSupport{Chat: true}
	case constant.ChannelTypeBaiduV2:
		// GetRequestURL serves chat, embeddings, images and rerank only and
		// returns an error for every other relay mode, so a Claude or Responses
		// request fails before it is sent even though ConvertClaudeRequest builds
		// a chat body.
		return EndpointSupport{Chat: true}
	case constant.ChannelTypeJina:
		// Serves rerank and embeddings only; GetRequestURL refuses every other
		// relay mode.
		return EndpointSupport{}
	case constant.ChannelTypeMokaAI:
		// Serves embeddings only. ConvertOpenAIRequest handles RelayModeEmbeddings
		// and reports "not implemented" for every other mode, which is the mode a
		// /v1/chat/completions request carries, and DoResponse's chat branch is
		// commented out. GetRequestURL still builds <base>/chat/ for a non-m3e
		// model, but no converter produces a body for it.
		return EndpointSupport{}
	case constant.ChannelTypeReplicate:
		// Serves image predictions only; ConvertOpenAIRequest and the three text
		// converters all report "not implemented".
		return EndpointSupport{}
	case constant.ChannelTypeAIProxyLibrary:
		// ChannelType2APIType maps it to APITypeAIProxyLibrary, for which
		// GetAdaptor returns nil.
		return EndpointSupport{}
	case constant.ChannelTypeMidjourney, constant.ChannelTypeMidjourneyPlus,
		constant.ChannelTypeSunoAPI, constant.ChannelTypeKling,
		constant.ChannelTypeJimeng, constant.ChannelTypeVidu,
		constant.ChannelTypeDoubaoVideo, constant.ChannelTypeSora,
		constant.ChannelTypeTaskPlugin:
		// These are served by the task relay (relay/relay_adaptor.go:144-157),
		// not by a text adaptor. TaskPlugin is the one channel type
		// ChannelType2APIType refuses to fold into APITypeOpenAI; Jimeng has an
		// adaptor whose SetupRequestHeader refuses every request.
		return EndpointSupport{}
	default:
		// A channel type without a name resolves to APITypeOpenAI
		// (ChannelType2APIType), whose adaptor converts every format, so the
		// unused channel numbers keep the OpenAI cells. Every named channel has
		// its own row, so this arm is not a claim about channels added later.
		return allInboundProtocols
	}
}
