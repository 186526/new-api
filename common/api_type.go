package common

import "github.com/QuantumNous/new-api/constant"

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

// EndpointSupport describes which inbound protocols a channel type forwards
// upstream itself, without the relay converting the body first.
type EndpointSupport struct {
	Chat      bool // /v1/chat/completions
	Responses bool // /v1/responses
	Claude    bool // /v1/messages
	Gemini    bool // /v1beta/models/*:generateContent
}

// EndpointSupportFor reports the protocols a channel type serves natively. The
// table is keyed by channel type because ChannelType2APIType folds every
// unregistered channel into APITypeOpenAI, which would claim a Responses
// endpoint those channels do not have.
func EndpointSupportFor(channelType int) EndpointSupport {
	switch channelType {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure,
		constant.ChannelTypeOpenRouter, constant.ChannelTypeXinference:
		return EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true}
	case constant.ChannelTypeCodex:
		// The Codex adaptor rejects /v1/chat/completions, so only Responses is
		// served natively.
		return EndpointSupport{Responses: true}
	case constant.ChannelTypeNewAPI, constant.ChannelTypeSub2API, constant.ChannelTypeMoonshot:
		return EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true}
	case constant.ChannelTypeAnthropic:
		return EndpointSupport{Chat: true, Claude: true}
	case constant.ChannelTypeGemini, constant.ChannelTypeVertexAi, constant.ChannelTypeAntigravity:
		return EndpointSupport{Chat: true, Claude: true, Gemini: true}
	case constant.ChannelTypeAws:
		return EndpointSupport{Claude: true}
	case constant.ChannelCloudflare:
		return EndpointSupport{Chat: true, Responses: true}
	case constant.ChannelTypeMistral:
		return EndpointSupport{Chat: true}
	case constant.ChannelTypeAdvancedCustom, constant.ChannelTypeVLLM, constant.ChannelTypeSGLang:
		// The channel's configured route converter decides the rest at runtime.
		return EndpointSupport{Chat: true}
	default:
		// Channels not listed above accept chat only.
		return EndpointSupport{Chat: true}
	}
}
