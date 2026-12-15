package mistral

import (
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
)

// encodeWebSearch omits hosted web search from the chat body this channel
// sends. Mistral does not declare web_search_options and rejects the whole
// request with 422 "Extra inputs are not permitted" on any member it does not
// know, which the relay appoints to a channel failure; the upstream has no
// hosted search of its own for a chat completion, so the tool is omitted and
// reported as hosted_web_search_omitted rather than written as a member the
// upstream refuses.
//
// The default encoding writes web_search_options even for an empty definition,
// which is what a Responses request carrying tools:[{"type":"web_search"}]
// reaches: the relay bridges it to chat and the member is written from the tool
// definition, not from the client's body. Answering nil for every other target
// keeps this channel's Claude entry on its own unchanged path.
func encodeWebSearch() convmeta.WebSearchEncoder {
	return func(call convmeta.WebSearchCall) (*convmeta.WebSearchEncoding, error) {
		if call.Chat == nil {
			return nil, nil
		}
		return &convmeta.WebSearchEncoding{Omitted: true}, nil
	}
}
