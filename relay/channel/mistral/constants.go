package mistral

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/constant"
)

// ModelList is the chat catalogue the channel offers when an administrator adds
// it. Every entry follows the Mistral model catalogue
// (https://docs.mistral.ai/models) and the alias forms its lifecycle policy
// documents (https://docs.mistral.ai/inference/model-lifecycle):
//
//   - mistral-small-latest and mistral-large-latest are the documented
//     model-name-latest aliases of Mistral Small 4 and Mistral Large 4.
//   - mistral-large-4-0 is Mistral Large 4's own identifier and the model Vibe
//     3.2.3 starts on (vibe/core/config/vibe_schema.py, DEFAULT_ACTIVE_MODEL_CONFIG).
//   - mistral-medium-latest is deprecated and retires 2027-04-30, and Mistral
//     refuses it to Vibe Free and Pro keys today (vibe/core/config/_retired_medium_3_5.py).
//     It stays listed for API-console keys on higher tiers, which still call it
//     until then.
//   - mistral-embed is the embedding model, kept for the embedding endpoint.
//
// open-mistral-7b and open-mixtral-8x7b were retired on 2025-03-30 and are no
// longer listed.
var ModelList = []string{
	"mistral-small-latest",
	"mistral-medium-latest",
	"mistral-large-latest",
	"mistral-large-4-0",
	"mistral-embed",
}

var ChannelName = "mistral"

const (
	// mistralVibeAPIKeyPrefix is the prefix every key of a Mistral plan carries,
	// whether it was issued on chat.mistral.ai or in the API console. Both kinds
	// draw from the same two allowances, so the prefix says nothing about which
	// ledger a key belongs to; it only selects the Vibe CLI User-Agent below.
	mistralVibeAPIKeyPrefix = "mstrl_"
	// mistralVibeVersion is the Vibe CLI release the request picture copies.
	// Every plan-key request is written with its User-Agent, whatever the
	// client says, so all harnesses reach the upstream with the same request
	// picture. The upstream probe sends the same value.
	mistralVibeVersion   = constant.MistralVibeVersion
	mistralVibeUserAgent = constant.MistralVibeUserAgent
)

// ApplyUpstreamUserAgent makes a Vibe plan key's upstream requests look like
// Vibe CLI traffic. Other keys keep the User-Agent the caller already set.
func ApplyUpstreamUserAgent(apiKey string, headers http.Header) {
	if strings.HasPrefix(strings.TrimSpace(apiKey), mistralVibeAPIKeyPrefix) {
		headers.Set("User-Agent", mistralVibeUserAgent)
	}
}
