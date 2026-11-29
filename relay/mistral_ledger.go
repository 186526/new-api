package relay

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/mistral"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// ledgerDoer is the one adaptor method the retry needs, so a test can count the
// requests a switch sends without standing up an upstream.
type ledgerDoer interface {
	DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error)
}

// retryLedgerAnswer answers a request whose ledger reported its allowance
// exhausted: it moves the channel to the other ledger and sends the request
// again. The second answer, including a second refusal, goes back to the caller
// to be handled the way the first one would have been. switched is false when
// the request is not one this retry applies to, and the caller then keeps the
// answer it already holds.
//
// The switch is a request-level decision. The upstream keeps its prompt cache
// across a ledger switch, so retrying on the other allowance does not cost a
// cache miss.
//
// buildBody rebuilds the request body, which is what writes the other ledger's
// metadata: the conversion reads the ledger from the process state. It is only
// called once the switch is decided, because the caller's answer is read by the
// error handler on every other path.
func retryLedgerAnswer(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	adaptor ledgerDoer,
	buildBody func() (io.Reader, io.Closer, *types.NewAPIError),
	resp *http.Response,
) (replacement *http.Response, switched bool, apiErr *types.NewAPIError) {
	if resp == nil || resp.StatusCode != http.StatusPaymentRequired {
		return nil, false, nil
	}
	if info == nil || info.GetChannelType() != constant.ChannelTypeMistral {
		return nil, false, nil
	}
	// A pass-through request is the client's own body, so there is no ledger
	// metadata to rewrite: sending it again would repeat the same request.
	if mistral.PassThroughRequest(info) {
		return nil, false, nil
	}
	failed := mistral.LedgerDrawnFrom(info)
	next, switched := mistral.FailOverLedger(info)
	if !switched {
		return nil, false, nil
	}
	// The first answer is replaced, so its body is released here rather than by
	// the error handler, which never sees it on this path.
	service.CloseResponseBodyGracefully(resp)
	logger.LogInfo(c.Request.Context(), common.LogText(
		"mistral channel #%d exhausted the %s ledger, retrying on %s", info.GetChannelID(), failed, next))
	requestBody, closer, apiErr := buildBody()
	if apiErr != nil {
		return nil, true, apiErr
	}
	if closer != nil {
		defer closer.Close()
	}
	answer, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return nil, true, types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	httpAnswer, ok := answer.(*http.Response)
	if !ok || httpAnswer == nil {
		return nil, true, types.NewOpenAIError(
			errors.New("mistral ledger retry answered no response"),
			types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	return httpAnswer, true, nil
}
