package common

import (
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relaykit/types"
)

// NativeRelayFormatFor names the relay format a channel's adaptor writes when
// its DoResponse runs with that format already selected, which is the format
// relay/protocol_bridge.go converts away from when an inbound protocol differs.
// A false result marks a channel type that serves no text protocol at all:
// the task relay, or an adaptor that answers only embeddings, rerank or image
// predictions.
//
// Each row is read from the adaptor's DoResponse, not from its name:
//
//   - claude — relay/channel/claude/adaptor.go:160 calls the Claude handlers,
//     and relay/channel/aws/adaptor.go:155-160 delegates to that adaptor for the
//     Mantle API type. The AWS InvokeModel path is not Claude for every model:
//     relay/channel/aws/adaptor.go:159 sends a Nova model to handleNovaRequest,
//     which writes an OpenAI chat body (relay/channel/aws/relay-aws.go:361-388).
//     The relay layer refines this row from the upstream model name, exactly as
//     it does for Vertex.
//   - gemini — relay/channel/gemini/adaptor.go:260 writes Gemini frames. Vertex
//     is listed here too, but its DoResponse dispatches on
//     vertex.Adaptor.RequestMode (relay/channel/vertex/adaptor.go:331), so the
//     relay layer refines this row from the upstream model name.
//   - openai_responses — relay/channel/codex/adaptor.go:151 answers only the
//     Responses and alpha-search modes and writes Responses frames.
//   - openai — every other text adaptor, including the ones that write their
//     vendor's own JSON through an OpenAI-shaped envelope: zhipu, baidu,
//     xunfei, cohere, dify, coze, palm, tencent, submodel, siliconflow,
//     mistral, moonshot, deepseek, volcengine, ali, cloudflare, xai, ollama,
//     perplexity, newapi, sub2api, antigravity and the advanced-custom family.
//     They all answer c.Writer with OpenAI chat completions bodies or chunks,
//     whichever RelayMode they were called in.
func NativeRelayFormatFor(channelType int) (types.RelayFormat, bool) {
	switch channelType {
	case constant.ChannelTypeAnthropic, constant.ChannelTypeAws:
		return types.RelayFormatClaude, true
	case constant.ChannelTypeGemini, constant.ChannelTypeVertexAi:
		return types.RelayFormatGemini, true
	case constant.ChannelTypeCodex:
		return types.RelayFormatOpenAIResponses, true
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure,
		constant.ChannelTypeOpenAIMax, constant.ChannelTypeOhMyGPT,
		constant.ChannelTypeCustom, constant.ChannelTypeAILS,
		constant.ChannelTypeAIProxy, constant.ChannelTypeAPI2GPT,
		constant.ChannelTypeAIGC2D, constant.ChannelType360,
		constant.ChannelTypeFastGPT, constant.ChannelTypeLingYiWanWu,
		constant.ChannelTypeOpenRouter, constant.ChannelTypeXinference,
		constant.ChannelTypeNewAPI, constant.ChannelTypeSub2API,
		constant.ChannelTypeZhipu_v4, constant.ChannelTypeMoonshot,
		constant.ChannelTypeDeepSeek, constant.ChannelTypeVolcEngine,
		constant.ChannelTypeOllama, constant.ChannelTypeAli,
		constant.ChannelTypePerplexity, constant.ChannelTypeMiniMax,
		constant.ChannelTypeMistral, constant.ChannelTypeXai,
		constant.ChannelCloudflare, constant.ChannelTypePaLM,
		constant.ChannelTypeBaidu, constant.ChannelTypeZhipu,
		constant.ChannelTypeXunfei, constant.ChannelTypeCohere,
		constant.ChannelTypeDify, constant.ChannelTypeCoze,
		constant.ChannelTypeSubmodel, constant.ChannelTypeTencent,
		constant.ChannelTypeAdvancedCustom, constant.ChannelTypeVLLM,
		constant.ChannelTypeSGLang, constant.ChannelTypeSiliconFlow,
		constant.ChannelTypeBaiduV2, constant.ChannelTypeAntigravity:
		return types.RelayFormatOpenAI, true
	}
	// Jina serves rerank and embeddings, MokaAI embeddings, Replicate image
	// predictions, and AIProxyLibrary maps to an API type GetAdaptor does not
	// serve. The task channels (Midjourney, Suno, Kling, Jimeng, Vidu, Doubao
	// video, Sora, TaskPlugin) are served by the task relay, not a text adaptor.
	switch channelType {
	case constant.ChannelTypeJina, constant.ChannelTypeMokaAI,
		constant.ChannelTypeReplicate, constant.ChannelTypeAIProxyLibrary,
		constant.ChannelTypeMidjourney, constant.ChannelTypeMidjourneyPlus,
		constant.ChannelTypeSunoAPI, constant.ChannelTypeKling,
		constant.ChannelTypeJimeng, constant.ChannelTypeVidu,
		constant.ChannelTypeDoubaoVideo, constant.ChannelTypeSora,
		constant.ChannelTypeTypeSafe, constant.ChannelTypeSystemOneCompatible, constant.ChannelTypeTaskPlugin:
		return "", false
	}
	// Every remaining channel type, including the unnamed numbers, folds into
	// APITypeOpenAI in common.ChannelType2APIType and is served by the OpenAI
	// adaptor, which writes chat completions bodies.
	return types.RelayFormatOpenAI, true
}
