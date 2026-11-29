package relay

import "github.com/QuantumNous/new-api/constant"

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
