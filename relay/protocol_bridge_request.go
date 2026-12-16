package relay

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// nativeRelayFormatOf is the relay format a channel's adaptor writes.
func nativeRelayFormatOf(channelType int) (types.RelayFormat, bool) {
	return common.NativeRelayFormatFor(channelType)
}

// nativeRelayFormatForRequest refines the table for the two channel types whose
// adaptor dispatches on the upstream model name, so one channel type writes more
// than one format:
//
//   - Vertex AI switches on the model name (relay/channel/vertex/adaptor.go:57).
//   - AWS sends a Nova model to handleNovaRequest, which writes an OpenAI chat
//     body (relay/channel/aws/adaptor.go:159, relay/channel/aws/relay-aws.go:361),
//     while every other model goes through the Claude handlers.
func nativeRelayFormatForRequest(info *relaycommon.RelayInfo) (types.RelayFormat, bool) {
	channelType := info.GetChannelType()
	native, ok := nativeRelayFormatOf(channelType)
	if !ok {
		return "", false
	}
	model := strings.ToLower(strings.TrimSpace(info.UpstreamModelName))
	switch channelType {
	case constant.ChannelTypeVertexAi:
		switch {
		case strings.HasPrefix(model, "claude"):
			return types.RelayFormatClaude, true
		case strings.Contains(model, "llama"), strings.Contains(model, "-maas"):
			return types.RelayFormatOpenAI, true
		default:
			return types.RelayFormatGemini, true
		}
	case constant.ChannelTypeAws:
		// aws.isNovaModel, the check the adaptor itself uses.
		if strings.Contains(model, "nova-") {
			return types.RelayFormatOpenAI, true
		}
		return native, true
	}
	return native, true
}

// legacyAccepts reports whether the channel's adaptor serves the inbound
// protocol through its own converter.
func legacyAccepts(channelType int, inbound types.RelayFormat) bool {
	support := common.LegacyEndpointSupportFor(channelType)
	switch inbound {
	case types.RelayFormatOpenAI:
		return support.Chat
	case types.RelayFormatOpenAIResponses:
		return support.Responses
	case types.RelayFormatClaude:
		return support.Claude
	case types.RelayFormatGemini:
		return support.Gemini
	}
	return false
}

// nativeRelayMode returns the relay mode and request path that make the
// adaptors and their GetRequestURL pick the native entry.
func nativeRelayMode(native types.RelayFormat, upstreamModel string) (int, string) {
	switch native {
	case types.RelayFormatClaude:
		return relayconstant.RelayModeChatCompletions, "/v1/messages"
	case types.RelayFormatGemini:
		return relayconstant.RelayModeGemini, "/v1beta/models/" + upstreamModel + ":generateContent"
	case types.RelayFormatOpenAIResponses:
		return relayconstant.RelayModeResponses, "/v1/responses"
	default:
		return relayconstant.RelayModeChatCompletions, "/v1/chat/completions"
	}
}

// bridgeRequest converts an inbound request DTO into the channel's native
// format and runs the adaptor's native converter on it. A nil result means the
// bridge does not apply, so the caller keeps its own conversion path.
//
// The conversion is not cached, which is safe because no caller builds its body
// twice on a bridged request: only relay/mistral_ledger.go sends a second time,
// and both directions it governs on a Mistral channel (Chat and Messages) are
// served by that adaptor's own converters, so bridgeTarget declines them.
func bridgeRequest(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, inbound types.RelayFormat, request any) (any, *types.NewAPIError) {
	native, ok := bridgeTarget(info, inbound)
	if !ok {
		return nil, nil
	}
	// The response half reads this decision instead of re-evaluating the switch,
	// so a setting that changes mid-request cannot split the two halves.
	info.ProtocolBridgeApplied = inbound
	converted := request
	if inbound != native {
		result, err := service.ConvertRequest(c, info, native, request)
		if err != nil {
			return nil, newConvertRequestFailedError(c, info, err)
		}
		converted = result.Value
	}
	converted = requestStreamUsage(converted, info, native)
	return convertNativeRequest(c, info, adaptor, native, converted)
}

// requestStreamUsage asks the upstream for its usage numbers on a bridged
// stream whose inbound protocol rebuilds its frames from them.
//
// The Gemini bridge answers each frame from the usage it accumulated, and a
// chat upstream reports usage only when include_usage asked for it. The Chat
// lane sets that flag from the client's own stream_options, which a Gemini
// client has no way to send, so without this the bridge would never receive the
// upstream's numbers and could only report its own request estimate.
//
// The flag is set before the adaptor's converter runs, not after it: an adaptor
// whose upstream rejects the member clears stream_options in its own converter,
// and that knowledge has to keep the last word. An upstream that strips it
// sends no usage, and the bridge then reports none rather than inventing one.
func requestStreamUsage(converted any, info *relaycommon.RelayInfo, native types.RelayFormat) any {
	if native != types.RelayFormatOpenAI || !info.BridgeDecodesStreamUsage() {
		return converted
	}
	if !info.IsStream || !info.SupportStreamOptions {
		return converted
	}
	req, ok := asOpenAIChatRequest(converted)
	if !ok || req == nil {
		return converted
	}
	req.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
	return req
}

// convertNativeRequest runs the adaptor's converter for the native format.
func convertNativeRequest(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, native types.RelayFormat, converted any) (any, *types.NewAPIError) {
	var (
		out any
		err error
	)
	switch native {
	case types.RelayFormatOpenAI:
		req, ok := asOpenAIChatRequest(converted)
		if !ok {
			return nil, bridgeRequestTypeError(native, converted)
		}
		out, err = adaptor.ConvertOpenAIRequest(c, info, req)
	case types.RelayFormatClaude:
		req, ok := asClaudeRequest(converted)
		if !ok {
			return nil, bridgeRequestTypeError(native, converted)
		}
		out, err = adaptor.ConvertClaudeRequest(c, info, req)
	case types.RelayFormatGemini:
		req, ok := asGeminiRequest(converted)
		if !ok {
			return nil, bridgeRequestTypeError(native, converted)
		}
		out, err = adaptor.ConvertGeminiRequest(c, info, req)
	case types.RelayFormatOpenAIResponses:
		req, ok := asOpenAIResponsesRequest(converted)
		if !ok {
			return nil, bridgeRequestTypeError(native, converted)
		}
		out, err = adaptor.ConvertOpenAIResponsesRequest(c, info, *req)
	default:
		return nil, bridgeRequestTypeError(native, converted)
	}
	if err != nil {
		return nil, newConvertRequestFailedError(c, info, err)
	}
	return out, nil
}

func bridgeRequestTypeError(native types.RelayFormat, converted any) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("protocol bridge: converter for %s received %T", native, converted),
		types.ErrorCodeConvertRequestFailed,
		http.StatusInternalServerError,
		types.ErrOptionWithSkipRetry(),
	)
}

func asOpenAIChatRequest(value any) (*dto.GeneralOpenAIRequest, bool) {
	switch req := value.(type) {
	case *dto.GeneralOpenAIRequest:
		return req, req != nil
	case dto.GeneralOpenAIRequest:
		return &req, true
	}
	return nil, false
}

func asClaudeRequest(value any) (*dto.ClaudeRequest, bool) {
	switch req := value.(type) {
	case *dto.ClaudeRequest:
		return req, req != nil
	case dto.ClaudeRequest:
		return &req, true
	}
	return nil, false
}

func asGeminiRequest(value any) (*dto.GeminiChatRequest, bool) {
	switch req := value.(type) {
	case *dto.GeminiChatRequest:
		return req, req != nil
	case dto.GeminiChatRequest:
		return &req, true
	}
	return nil, false
}

func asOpenAIResponsesRequest(value any) (*dto.OpenAIResponsesRequest, bool) {
	switch req := value.(type) {
	case *dto.OpenAIResponsesRequest:
		return req, req != nil
	case dto.OpenAIResponsesRequest:
		return &req, true
	}
	return nil, false
}
