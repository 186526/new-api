package relay

import (
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// requestDoer is the one adaptor method a text request is sent with, so a test
// can count the requests a handler sends without standing up an upstream.
type requestDoer interface {
	DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error)
}

// sendUpstream builds one request body, sends it, and reads the stream flag the
// answer's media type decides. A channel that answers with an event stream to a
// request that asked for JSON is read as a stream.
func sendUpstream(c *gin.Context, info *relaycommon.RelayInfo, doer requestDoer, buildBody func() (io.Reader, io.Closer, *types.NewAPIError)) (*http.Response, *types.NewAPIError) {
	requestBody, closer, apiErr := buildBody()
	if apiErr != nil {
		return nil, apiErr
	}
	if closer != nil {
		defer closer.Close()
	}
	resp, err := doer.DoRequest(c, info, requestBody)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	if resp == nil {
		return nil, nil
	}
	httpResp := resp.(*http.Response)
	if !aggregatesUpstreamStream(info.GetChannelType()) && isResponsesEventStreamContentType(httpResp.Header.Get("Content-Type")) {
		info.IsStream = true
	}
	return httpResp, nil
}

// aggregatesUpstreamStream reports whether every upstream request of the
// channel is answered as an event stream that the channel adaptor aggregates
// itself before it reaches a non-streaming client.
//
// Such a channel's media type must not raise RelayInfo.IsStream: the client
// asked for one JSON body, and the adaptor's DoResponse builds exactly that
// from the frames. The Antigravity channel is the only such channel. Its
// GetRequestURL always returns streamPath with alt=sse, because the upstream
// refuses a one-shot answer for models such as Claude, so its DoResponse
// aggregates a non-streaming request on its own.
func aggregatesUpstreamStream(channelType int) bool {
	return channelType == constant.ChannelTypeAntigravity
}
