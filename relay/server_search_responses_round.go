package relay

import (
	"fmt"
	"io"
	"net/http"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	relaychannel "github.com/186526/new-api/relay/channel"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

// responsesSearchRound is the Responses relay's one-attempt send, which every
// round of the search loop shares, together with the per-tool takeover the gate
// decided: search and fetch record which hosted web tool this loop executes.
// A channel that runs the hosted search itself keeps that tool, so search is
// false for it while fetch may still be true.
//
// bridged records that the channel's adaptor does not serve the Responses
// protocol itself, so the body is converted into the channel's native format and
// the answer converted back.
//
// The round carries no adaptor of its own. PrepareResponsesRequest builds the
// instance that converted the body and each rebuild replaces it; roundSender
// sends each body through the instance of the build that produced it, because a
// converting adaptor keeps its route and its conversion decision on itself. The
// advanced-custom adaptor refuses a converter route the same instance did not
// convert (relay/channel/advancedcustom/adaptor.go:288), so sending a body
// through another instance answers 500 do_request_failed.
type responsesSearchRound struct {
	bridged bool
	search  bool
	fetch   bool
}

// roundSender is what sendUpstream and sendWithLedgerRetry call for this round.
// builder is the body build the sender is currently working on, so a ledger
// retry, which rebuilds the body, sends and reads through the instance of the
// rebuild rather than the one the previous attempt used.
type roundSender struct {
	builder func() (relaychannel.Adaptor, io.Reader, io.Closer, *types.NewAPIError)
	doer    relaychannel.Adaptor
}

func (sender *roundSender) build() (io.Reader, io.Closer, *types.NewAPIError) {
	adaptor, body, closer, apiErr := sender.builder()
	sender.doer = adaptor
	return body, closer, apiErr
}

func (sender *roundSender) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return sender.doer.DoRequest(c, info, requestBody)
}

func (sender *roundSender) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	return sender.doer.DoResponse(c, resp, info)
}

func (round responsesSearchRound) run(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (*dto.Usage, *types.NewAPIError) {
	return round.send(c, info, request)
}

func (round responsesSearchRound) send(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (usage *dto.Usage, apiErr *types.NewAPIError) {
	// A direction the channel's adaptor does not serve is converted into the
	// channel's native format by body, and the writer converts the answer back.
	if round.bridged {
		bridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
		if bridge == nil {
			return nil, bridgeUnavailableError()
		}
		// The defer delivers the answer and restores the relay info when send
		// returns, which is before the loop reads the captured answer: a refused
		// write becomes send's error here.
		defer func() {
			if err := bridge.Restore(); err != nil && apiErr == nil {
				apiErr = err
			}
		}()
	}
	// The sender holds the build, so each body is sent and read through the
	// adaptor instance that produced it; a ledger retry rebuilds the body and
	// with it the instance.
	sender := &roundSender{builder: func() (relaychannel.Adaptor, io.Reader, io.Closer, *types.NewAPIError) {
		return round.body(c, info, request)
	}}
	httpResp, apiErr := sendWithLedgerRetry(c, info, sender, sender.build)
	if apiErr != nil {
		return nil, apiErr
	}
	statusCodeMappingStr := c.GetString("status_code_mapping")
	if httpResp != nil && httpResp.StatusCode != http.StatusOK {
		newAPIError := channelErrorEnvelopeRefusal(httpResp, info, constant.APITypeAnthropic)
		if newAPIError == nil {
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
		}
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return nil, newAPIError
	}
	reported, responseErr := sender.DoResponse(c, httpResp, info)
	if responseErr != nil {
		service.ResetStatusCode(responseErr, statusCodeMappingStr)
		return nil, responseErr
	}
	settled, ok := reported.(*dto.Usage)
	if !ok {
		return nil, types.NewError(fmt.Errorf("unexpected usage type %T", reported), types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
	}
	return settled, nil
}

// body builds this round's upstream body. A pass-through body never reaches
// here, because the gate declines pass-through requests; the body is the one the
// ordinary path would send, read back so the stream flag can be turned off and
// the round's prompt estimated before it is sent.
func (round responsesSearchRound) body(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (relaychannel.Adaptor, io.Reader, io.Closer, *types.NewAPIError) {
	// The adaptor PrepareResponsesRequest builds is the one that converted this
	// body, and a converting adaptor carries its route and its conversion
	// decision on itself; it is therefore returned with the bytes so the sender
	// uses it.
	adaptor, body, closer, apiErr := PrepareResponsesRequest(c, info, request)
	if apiErr != nil {
		return nil, nil, nil, apiErr
	}
	raw, err := io.ReadAll(body)
	closer.Close()
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	// The format is the one the same predicate the gate used answers, so the
	// stream override and the prompt estimate read the bytes the converter
	// wrote rather than the lane the round believed it was on.
	format := responsesHostedSearchEmittedFormat(info)
	// Every round is read as one document, so the upstream must not answer with
	// an event stream. The Responses protocol and the chat body it is bridged to
	// both read the member; Gemini picks streaming from the request URL and its
	// native body has no stream field, so the override stops short of it.
	if format != types.RelayFormatGemini {
		raw, err = sjson.SetBytes(raw, "stream", false)
		if err != nil {
			return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	if apiErr := estimateServerSearchRound(c, info, raw, format); apiErr != nil {
		return nil, nil, nil, apiErr
	}
	logger.LogDebug(c, "responses server search round body: %s", raw)
	out, outCloser, err := relaycommon.NewOutboundJSONBody(raw)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return adaptor, out, outCloser, nil
}
