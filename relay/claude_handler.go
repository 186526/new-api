package relay

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/relay/channel"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relay/requestplugin"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/safeguard"
	"github.com/186526/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
)

// claudeErrorEnvelopeRefusal reads a non-200 answer of a channel that speaks
// the Anthropic Messages API as the image-ceiling envelope it may be, and raises
// it with the status the upstream answered with. That status is the whole
// condition the image-ceiling translation reads, so a refusal the upstream
// answered with a 400 stays a 400 instead of the bad_response_status_code
// service.RelayErrorHandler raises for a body it does not unwrap. It is read by
// both relays that talk to such a channel: ClaudeHelper for a request already in
// the Claude format, and ResponsesHelper for a /v1/responses request it converts.
//
// Only a message that names the ceiling is read. Every other answer goes back to
// service.RelayErrorHandler untouched, so an error of another kind keeps the
// code, the source and the retry and health decisions it had before this reader
// existed: raising a rate limit or an admission error as the envelope would
// turn a reply new-api skips into one it retries, and a channel fault into one
// that disables the channel.
//
// An upstream may also write its envelope as an event stream, and that shape is
// read too, so the answer is taken as a whole and put back: a stream either
// reader leaves alone is scanned as it was written, byte for byte.
func claudeErrorEnvelopeRefusal(httpResp *http.Response, info *relaycommon.RelayInfo) *types.NewAPIError {
	return channelErrorEnvelopeRefusal(httpResp, info, constant.APITypeAnthropic)
}

// channelErrorEnvelopeRefusal is claudeErrorEnvelopeRefusal read for the given
// channel API type: an answer of another provider is left to
// service.RelayErrorHandler, whatever the route asked for. A Claude channel
// answers every route it serves with the envelope of the Messages API, so the
// relay path that converts a request into Claude (ClaudeHelper) and the one that
// converts a Claude channel's answer into another format (ResponsesHelper) read
// it the same way.
func channelErrorEnvelopeRefusal(httpResp *http.Response, info *relaycommon.RelayInfo, apiType int) *types.NewAPIError {
	if info == nil || info.ApiType != apiType {
		return nil
	}
	body, err := io.ReadAll(httpResp.Body)
	if err != nil {
		return nil
	}
	httpResp.Body = io.NopCloser(bytes.NewReader(body))
	return claudeImageCeilingEnvelopeErrorOf(claudeEnvelopeAnswer(string(body)), httpResp.StatusCode)
}

// claudeEnvelopeAnswer is the Claude error envelope an answer carries: the body
// itself, or the payload of the last data line of an answer written as an event
// stream.
func claudeEnvelopeAnswer(body string) string {
	if strings.HasPrefix(strings.TrimSpace(body), "data:") || strings.Contains(body, "\ndata:") {
		var last string
		for _, line := range strings.Split(body, "\n") {
			if data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:"); ok {
				last = strings.TrimSpace(data)
			}
		}
		return last
	}
	return body
}

// claudeImageCeilingEnvelopeErrorOf raises the error an envelope carries when its
// message names the upstream image ceiling, and returns nil for every other
// document: one that does not unpack as an envelope, one without an error type,
// and one that describes any other failure.
func claudeImageCeilingEnvelopeErrorOf(document string, statusCode int) *types.NewAPIError {
	var claudeResponse dto.ClaudeResponse
	if common.Unmarshal([]byte(document), &claudeResponse) != nil {
		return nil
	}
	claudeError := claudeResponse.GetClaudeError()
	if claudeError == nil || claudeError.Type == "" || !NamesUpstreamImageLimit(claudeError.Message) {
		return nil
	}
	return types.WithClaudeError(*claudeError, statusCode)
}

func ClaudeHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {

	info.InitChannelMeta(c)

	claudeReq, ok := info.Request.(*dto.ClaudeRequest)

	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid request type, expected *dto.ClaudeRequest, got %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	request, err := common.DeepCopy(claudeReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to ClaudeRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if refusal := requestplugin.Request(c, info); refusal != nil {
		return refusal
	}
	if err := helper.ApplyReasoningModelSuffix(c, info, request); err != nil {
		return newConvertRequestFailedError(c, info, err)
	}
	// A client that spells an integer argument as a float (2500.0) is refused
	// by a strict upstream parser, so the arguments are rewritten to their
	// integer form before the channel sees them.
	relayconvert.NormalizeClaudeToolArguments(request)

	adaptor := adaptorFor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	round := claudeRound{
		adaptor:     adaptor,
		passThrough: model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled,
		localReview: c.GetBool(claudeReviewActive) && !nativeClaudeReview(info),
	}
	if round.localReview {
		request.DropMember("safeguards")
	}
	if !round.passThrough {
		round.bridged = bridgeApplies(info, types.RelayFormatClaude)
	}

	if info.ChannelSetting.SystemPrompt != "" {
		if request.System == nil {
			request.SetStringSystem(info.ChannelSetting.SystemPrompt)
		} else if info.ChannelSetting.SystemPromptOverride {
			common.SetContextKey(c, constant.ContextKeySystemPromptOverride, true)
			if request.IsStringSystem() {
				existing := strings.TrimSpace(request.GetStringSystem())
				if existing == "" {
					request.SetStringSystem(info.ChannelSetting.SystemPrompt)
				} else {
					request.SetStringSystem(info.ChannelSetting.SystemPrompt + "\n" + existing)
				}
			} else {
				systemContents := request.ParseSystem()
				newSystem := dto.ClaudeMediaMessage{Type: dto.ContentTypeText}
				newSystem.SetText(info.ChannelSetting.SystemPrompt)
				if len(systemContents) == 0 {
					request.System = []dto.ClaudeMediaMessage{newSystem}
				} else {
					request.System = append([]dto.ClaudeMediaMessage{newSystem}, systemContents...)
				}
			}
		}
	}

	if hosted, serveSearch := shouldUseClaudeServerSearch(c, info, request); serveSearch {
		// The channel cannot run the hosted search tool itself, so the request is
		// served here as function-tool rounds and only the final answer reaches
		// the client.
		return runClaudeServerSearch(c, info, request, round, hosted)
	}

	// A retried attempt starts from the client's own body, so the result the
	// earlier attempt filled in is written again from what that attempt paid for.
	claudeResumeClientSearchBackfill(c, request)
	if apiErr := relayClientSearchBackfill(c, info, request); apiErr != nil {
		return apiErr
	}
	// A compact_20260112 edit run by the gateway before the body is built: the
	// channel cannot apply it, and the summary round is billed with this request.
	if apiErr := applyContextCompaction(c, info, request); apiErr != nil {
		return apiErr
	}
	if !round.passThrough {
		// A gateway carrier written by an earlier hop is gateway state: a native
		// Anthropic, Bedrock or Vertex upstream would reject it or read it as a
		// real redacted_thinking block, and the request also carries whatever
		// breakpoints the client wrote. Both are repaired before the body is built.
		if err := relayconvert.ApplyNativeContextManagement(c.Request.Context(), request); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		relayconvert.StripGatewayCarriers(request)
		if info.GetChannelType() != constant.ChannelTypeAnthropic {
			stripClaudeBillingHeader(request)
		}
		if info.GetFinalRequestRelayFormat() == types.RelayFormatClaude {
			relayconvert.ApplyPromptCachePolicy(request, promptCachePolicy(), info.GetEstimatePromptTokens())
		} else {
			relayconvert.TrimPromptCacheBreakpoints(request)
		}
	}

	if !round.passThrough &&
		!model_setting.GetGlobalSettings().PassThroughRequestEnabled &&
		!info.ChannelSetting.PassThroughBodyEnabled &&
		ShouldUpgradeChatToResponses(info, nil) {
		usage, newApiErr := textRequestViaResponses(c, info, adaptor, request)
		if newApiErr != nil {
			return newApiErr
		}
		if safeguard.NoBilling(c.Request.Context()) {
			return nil
		}
		service.PostTextConsumeQuota(c, info, usage, nil)
		return nil
	}

	usage, apiErr := round.run(c, info, request)
	if apiErr != nil {
		return apiErr
	}
	usage = settleContextCompactionUsage(info, usage)
	// The compaction summary round runs through this helper with NoBilling set:
	// its usage is folded into this request, so the round writes no log of its
	// own and only the outer request settles once.
	if safeguard.NoBilling(c.Request.Context()) {
		return nil
	}
	service.PostTextConsumeQuota(c, info, usage, nil)
	return nil
}

// claudeLedgerBody converts the Claude request into the chat body Mistral
// accepts, applies the channel's rewrites, and returns it as the outbound body.
// The retry of a ledger switch builds it again so the conversion reads the
// renewed ledger and writes that ledger's metadata. The conversion chain is
// recorded once, so a retry does not append the same format twice.
//
// When bridged is true the channel's adaptor does not serve the Messages
// protocol itself, so the request is first converted into the channel's native
// format and the adaptor's native converter builds the body.
func claudeLedgerBody(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, request *dto.ClaudeRequest, bridged bool) (io.Reader, io.Closer, *types.NewAPIError) {
	var (
		convertedRequest any
		err              error
	)
	if bridged {
		bridgedRequest, apiErr := bridgeRequest(c, info, adaptor, types.RelayFormatClaude, request)
		if apiErr != nil {
			return nil, nil, apiErr
		}
		convertedRequest = bridgedRequest
	} else {
		convertedRequest, err = adaptor.ConvertClaudeRequest(c, info, request)
		if err != nil {
			return nil, nil, newConvertRequestFailedError(c, info, err)
		}
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
	jsonData, isRaw := convertedRequest.([]byte)
	if !isRaw {
		jsonData, err = common.Marshal(convertedRequest)
		if err != nil {
			return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	if info.IsStream {
		// Install before the outbound body is built, so the Claude writer,
		// which writes the judgment before the first upstream event, sees it
		// on the very first attempt.
		InstallClaudeStreamPrelude(c)
	}
	// remove disabled fields for Claude API
	jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled, relaycommon.TargetRequestFieldsFor(info))
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	if !c.GetBool(ginKeyServerSearchRound) {
		jsonData = PrepareOutboundBody(jsonData, info.ChannelId, info.OriginModelName)
	}
	// apply param override
	jsonData, refusal := requestplugin.Outbound(c, info, jsonData)
	if refusal != nil {
		return nil, nil, refusal
	}
	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, nil, newAPIErrorFromParamOverride(err)
		}
	}
	logger.LogDebug(c, "requestBody: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return body, closer, nil
}
