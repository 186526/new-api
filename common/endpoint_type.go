package common

import "github.com/QuantumNous/new-api/constant"

// GetEndpointTypesByChannelType lists the endpoint types a channel offers for a
// model, in the order the model square shows them. The four text protocols come
// from EndpointSupportFor, the same table the relay handlers use to reject an
// entry before its converter runs, so the badge a user sees and the entry the
// gateway forwards cannot name different protocols. The entries that table has
// no cell for (rerank, embeddings, video, image, compaction, alpha search) stay
// declared per channel in nonTextEndpointTypes.
func GetEndpointTypesByChannelType(channelType int, modelName string) []constant.EndpointType {
	if endpointTypes, ok := capabilityNameEndpointTypes(modelName); ok {
		return endpointTypes
	}
	// A decision model is served only through the System One contract, so the
	// model square must name that endpoint instead of the chat ones.
	if IsSystemOneModel(modelName) {
		return []constant.EndpointType{constant.EndpointTypeSystemOne}
	}
	if preset := GetAdvancedCustomPreset(channelType); preset != nil {
		// The preset replaces this channel's routes wholesale, and it derives the
		// list from those routes, so it lists both the text and the non-text
		// entries the operator can reach.
		return preset.SupportedEndpointTypesForModel(modelName)
	}
	endpointTypes := textEndpointTypes(channelType, EndpointSupportFor(channelType))
	endpointTypes = append(endpointTypes, nonTextEndpointTypes(channelType)...)
	if IsImageGenerationModel(modelName) && !refusesImageGeneration(channelType) {
		endpointTypes = prependImageEndpoint(endpointTypes)
	}
	return endpointTypes
}

// refusesImageGeneration names the channel types whose adaptor answers the
// image entry with "not implemented" or an unsupported-endpoint error, plus the
// video-only task channels, so an image model on such a channel must not carry
// the image badge. It is a deny list rather than an allow list because the task
// relay serves images for channel types that have no text adaptor at all (Ali's
// Bailian models, the Jimeng and Midjourney task plugins), and those keep the
// badge.
func refusesImageGeneration(channelType int) bool {
	switch channelType {
	case constant.ChannelTypeOllama, constant.ChannelTypePaLM,
		constant.ChannelTypeAnthropic, constant.ChannelTypeBaidu,
		constant.ChannelTypeZhipu, constant.ChannelTypeXunfei,
		constant.ChannelTypeAIProxyLibrary, constant.ChannelTypeTencent,
		constant.ChannelTypePerplexity, constant.ChannelTypeAws,
		constant.ChannelTypeCohere, constant.ChannelTypeDify,
		constant.ChannelTypeJina, constant.ChannelCloudflare,
		constant.ChannelTypeMistral, constant.ChannelTypeDeepSeek,
		constant.ChannelTypeMokaAI, constant.ChannelTypeBaiduV2,
		constant.ChannelTypeCoze, constant.ChannelTypeSubmodel,
		constant.ChannelTypeCodex, constant.ChannelTypeAntigravity,
		// These four task channels serve video, not images.
		constant.ChannelTypeSora, constant.ChannelTypeKling,
		constant.ChannelTypeVidu, constant.ChannelTypeDoubaoVideo:
		return true
	}
	return false
}

// capabilityNameEndpointTypes answers for the two virtual capability names,
// which stand for search and fetch rather than for a protocol: one name serves
// every route that reaches the pipeline, so the model square lists every
// contract those routes speak.
func capabilityNameEndpointTypes(modelName string) ([]constant.EndpointType, bool) {
	switch modelName {
	case constant.ToolsSearchModel:
		return []constant.EndpointType{
			constant.EndpointTypeDeepSeekToolsSearch,
			constant.EndpointTypeMoonshotServiceSearch,
		}, true
	case constant.ToolsFetchModel:
		return []constant.EndpointType{
			constant.EndpointTypeDeepSeekToolsFetch,
			constant.EndpointTypeMoonshotServiceFetch,
		}, true
	}
	return nil, false
}

// textEndpointTypes projects the capability cells onto the endpoint types the
// channel advertises. Chat leads, because the first entry is the one the model
// square presents as the model's default; a channel whose own API speaks Claude
// or Gemini keeps that protocol first instead.
func textEndpointTypes(channelType int, support EndpointSupport) []constant.EndpointType {
	native := nativeTextEndpointType(channelType)
	ordered := []struct {
		endpointType constant.EndpointType
		accepted     bool
	}{
		{constant.EndpointTypeOpenAI, support.Chat},
		{constant.EndpointTypeOpenAIResponse, support.Responses},
		{constant.EndpointTypeAnthropic, support.Claude},
		{constant.EndpointTypeGemini, support.Gemini},
	}
	endpointTypes := make([]constant.EndpointType, 0, len(ordered))
	// The first pass takes the channel's own protocol, the second every other
	// accepted one, so the native entry leads without a second ordering list.
	for _, isNative := range []bool{true, false} {
		for _, cell := range ordered {
			if !cell.accepted || (cell.endpointType == native) != isNative {
				continue
			}
			endpointTypes = append(endpointTypes, cell.endpointType)
		}
	}
	return endpointTypes
}

// nativeTextEndpointType is the protocol the channel's own API speaks.
func nativeTextEndpointType(channelType int) constant.EndpointType {
	switch channelType {
	case constant.ChannelTypeAnthropic, constant.ChannelTypeAws:
		return constant.EndpointTypeAnthropic
	case constant.ChannelTypeGemini, constant.ChannelTypeVertexAi:
		return constant.EndpointTypeGemini
	}
	return ""
}

// nonTextEndpointTypes lists the endpoint types a channel serves that
// EndpointSupportFor has no cell for. Each entry is taken from the adaptor that
// serves it, named in the comment, and a channel without one serves none.
func nonTextEndpointTypes(channelType int) []constant.EndpointType {
	switch channelType {
	case constant.ChannelTypeJina:
		// GetRequestURL serves /v1/rerank and /v1/embeddings and refuses every
		// other relay mode.
		return []constant.EndpointType{constant.EndpointTypeJinaRerank, constant.EndpointTypeEmbeddings}
	case constant.ChannelTypeMokaAI:
		// ConvertOpenAIRequest handles RelayModeEmbeddings only.
		return []constant.EndpointType{constant.EndpointTypeEmbeddings}
	case constant.ChannelTypeReplicate:
		// ConvertImageRequest builds the prediction body; the four text
		// converters report "not implemented".
		return []constant.EndpointType{constant.EndpointTypeImageGeneration}
	case constant.ChannelTypeSora:
		// The task relay serves the video routes for this channel.
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	case constant.ChannelTypeCodex, constant.ChannelTypeNewAPI, constant.ChannelTypeSub2API:
		// SupportsResponsesCompact covers these three channel types, and
		// pkg/toolcatalog registers the alpha search route for them.
		return []constant.EndpointType{constant.EndpointTypeOpenAIResponseCompact, constant.EndpointTypeOpenAIAlphaSearch}
	}
	return nil
}

// prependImageEndpoint puts the image endpoint first for an image model, which
// is the entry the model square treats as the model's default.
func prependImageEndpoint(endpointTypes []constant.EndpointType) []constant.EndpointType {
	ordered := []constant.EndpointType{constant.EndpointTypeImageGeneration}
	for _, endpointType := range endpointTypes {
		if endpointType != constant.EndpointTypeImageGeneration {
			ordered = append(ordered, endpointType)
		}
	}
	return ordered
}
