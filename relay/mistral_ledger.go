package relay

import (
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

// sendWithLedgerRetry sends the request and, when the answer is a Mistral
// channel's refusal on a ledger the relay governs, sends it once more on the
// other ledger. Each answer decides the stream flag from its own media type, so
// the retry is read on its answer alone rather than on the first one's, and a
// second refusal reaches the caller to be handled the way the first would have
// been.
//
// The switch is a request-level decision. The upstream keeps its prompt cache
// across a ledger switch, so retrying on the other allowance does not cost a
// cache miss.
func sendWithLedgerRetry(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	doer requestDoer,
	buildBody func() (io.Reader, io.Closer, *types.NewAPIError),
) (*http.Response, *types.NewAPIError) {
	// The send only raises the flag, so the first answer's flag has to be put
	// back before the retry: otherwise a refusal written as an event stream
	// leaves the flag raised for the answer that replaces it.
	streamBefore := info.IsStream
	httpResp, apiErr := sendUpstream(c, info, doer, buildBody)
	if apiErr != nil || httpResp == nil {
		return httpResp, apiErr
	}
	if !switchLedgerOnRefusal(c, info, httpResp) {
		return httpResp, nil
	}
	info.IsStream = streamBefore
	// The switch is written to the process state before the body is built
	// again, because that conversion is what writes the other ledger's
	// metadata.
	return sendUpstream(c, info, doer, buildBody)
}

// switchLedgerOnRefusal answers a request whose ledger reported its allowance
// exhausted: it moves the channel to the other ledger and reports that the
// request should be sent again. The first answer is released here, because it
// is replaced rather than handled: the caller never reads its body on this path.
//
// It reports false for every other answer, and for a request the ledger does not
// govern. Only a request whose metadata the ledger writes can be answered
// differently the second time; a pass-through body, a key from another issuer
// and a channel saved with the older switch off would all be sent again byte for
// byte and refused the same way.
func switchLedgerOnRefusal(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) bool {
	if resp == nil || resp.StatusCode != http.StatusPaymentRequired {
		return false
	}
	if info == nil || info.GetChannelType() != constant.ChannelTypeMistral {
		return false
	}
	if !mistral.GovernsBillingLedger(info) {
		return false
	}
	failed := mistral.LedgerDrawnFrom(info)
	next, switched := mistral.FailOverLedger(info)
	if !switched {
		return false
	}
	service.CloseResponseBodyGracefully(resp)
	logger.LogInfo(c.Request.Context(), common.LogText(
		"mistral channel #%d exhausted the %s ledger, retrying on %s", info.GetChannelID(), failed, next))
	return true
}
