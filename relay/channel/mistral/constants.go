package mistral

import (
	"net/http"
	"strings"
)

var ModelList = []string{
	"open-mistral-7b",
	"open-mixtral-8x7b",
	"mistral-small-latest",
	"mistral-medium-latest",
	"mistral-large-latest",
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
	mistralVibeVersion = "3.2.0"
	// mistralVibeUserAgent is the User-Agent the Vibe CLI sends for model
	// calls. Every plan-key request is written with it, whatever the client
	// says, so all harnesses reach the upstream with the same request picture.
	mistralVibeUserAgent = "mistral-client-python/Mistral-Vibe/" + mistralVibeVersion
)

// ApplyUpstreamUserAgent makes a Vibe plan key's upstream requests look like
// Vibe CLI traffic. Other keys keep the User-Agent the caller already set.
func ApplyUpstreamUserAgent(apiKey string, headers http.Header) {
	if strings.HasPrefix(strings.TrimSpace(apiKey), mistralVibeAPIKeyPrefix) {
		headers.Set("User-Agent", mistralVibeUserAgent)
	}
}
