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
	// A decision model is served only through the System One contract, and only
	// the channels SystemOneHelper accepts serve that contract, so the model
	// square must name that endpoint instead of the chat ones. On any other
	// channel the model keeps the channel's own entries, because the handler
	// rejects the entry outright.
	if IsSystemOneModel(modelName) && servesSystemOne(channelType) {
		return []constant.EndpointType{constant.EndpointTypeSystemOne}
	}
	// A video model is submitted through the task relay and polled through the
	// OpenAI Video contract (relay/relay_task.go:489-498 serves /v1/videos/ from
	// the task adaptor), and no text converter builds that body, so the model
	// square must name that endpoint alone. Unlike an image model, which some
	// channels also serve over a text protocol, a video model replaces the list:
	// keeping the channel's text entries would advertise protocols the handler
	// rejects. It sits before the preset because a preset lists inbound text
	// routes only.
	if IsVideoGenerationModel(modelName) && servesVideoGeneration(channelType) {
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	}
	// The preset replaces this channel's routes wholesale, so it lists the
	// entries those routes name. The routes are matched on the inbound path, not
	// on the format the bridge would convert to: relay/channel/advancedcustom
	// resolves the route from the client's own path, so a request whose inbound
	// path has no route answers 500 even when the body could be bridged. The
	// list therefore stays as the preset's routes declare it, rather than
	// subtracting only the cells the bridge cannot route to.
	if preset := GetAdvancedCustomPreset(channelType); preset != nil {
		return preset.SupportedEndpointTypesForModel(modelName)
	}
	endpointTypes := textEndpointTypes(channelType, EndpointSupportFor(channelType))
	endpointTypes = append(endpointTypes, nonTextEndpointTypes(channelType)...)
	if IsImageGenerationModel(modelName) && !refusesImageGeneration(channelType) {
		endpointTypes = prependImageEndpoint(endpointTypes)
	}
	return endpointTypes
}

// servesSystemOne reports whether the channel type accepts the System One
// contract. SystemOneHelper refuses every other channel type with a 400 before
// the request is converted, so a decision model on one of those channels must
// not carry the badge. The list mirrors relay/systemone_handler.go:40-44; it is
// an allow list because that handler lists the channels it accepts.
func servesSystemOne(channelType int) bool {
	switch channelType {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeNewAPI, constant.ChannelTypeAdvancedCustom:
		return true
	}
	return false
}

// servesVideoGeneration reports whether a channel type serves video through one
// of the built-in task plugin keys, which is the only path a gateway video
// submission takes by default: relay.RelayTaskSubmit reads the platform from
// GetTaskPlatform (relay/relay_adaptor.go:133-141), and for a channel with no
// plugin key that is TaskPlatform(itoa(channelType)). taskPluginKeys (:144-157)
// maps the eleven numeric types below to a plugin, so those resolve; NewAPI and
// TaskPlugin carry a plugin key themselves (middleware/distributor.go:194-196
// consults BindsTaskPlugin for exactly those two, and :547-555 sets the key), so
// they resolve too. Every other channel type that reaches the fallback lands on
// TaskPlatformUnavailableError with "invalid api platform" (:175-189).
//
// One route is deliberately outside this list. The shared-endpoint and
// declarative task routes set task_plugin_key from the pinned plugin itself
// (middleware/task_plugin.go:266-268 and :788-789), before GetTaskPlatform can
// fall back, and they select a channel by plugin.Meta.ChannelTypes
// (middleware/task_plugin.go:360-363 → model/channel_constraint.go:118-134)
// rather than by taskPluginKeys. Two shipped plugins declare a channel type the
// table omits: xai (channelTypes [48], protocol openai_video) and sunoapi ([36],
// music and not video). That list is runtime data, so a switch here cannot track
// it: a video model those plugins serve on such a type is denied the badge until
// this function is widened. No plugin declares a veo- model on one of those
// types today, so no Veo badge is wrong, and this rule stays honest by keying on
// the built-in table instead of trying to mirror runtime declarations.
func servesVideoGeneration(channelType int) bool {
	switch channelType {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAli,
		constant.ChannelTypeGemini, constant.ChannelTypeMiniMax,
		constant.ChannelTypeVertexAi, constant.ChannelTypeVolcEngine,
		constant.ChannelTypeKling, constant.ChannelTypeJimeng,
		constant.ChannelTypeVidu, constant.ChannelTypeDoubaoVideo,
		constant.ChannelTypeSora,
		// These two serve a task plugin bound in the channel's own settings.
		constant.ChannelTypeNewAPI, constant.ChannelTypeTaskPlugin:
		return true
	}
	return false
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
// every route that reaches the pipeline, so the model square lists the
// contracts those routes speak, on every channel type. Three paths supply a
// provider. A fetch route is served by the in-process local fetcher on any
// channel (service/websearch/abstract/candidates.go adds ProviderLocal for every
// non-search contract). A search route reaches the globally configured Exa
// credential on any channel (the same file adds it whenever the Exa key is set).
// An AdvancedCustom channel can carry its own per-operation Exa endpoint, which
// it validates itself (docs/third-party-web-tools.md). Only the last of the
// three is bound to a channel type, and pkg/toolcatalog registers exactly those
// bindings, so it describes part of the supply and cannot be used as the gate
// here: doing so would drop the badge for a model carried only by a channel it
// does not list.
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
