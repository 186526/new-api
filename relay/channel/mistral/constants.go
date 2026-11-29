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
	// mistralVibeUserAgent is the User-Agent the Vibe CLI sends for model
	// calls. Relayed plan-key traffic uses it so it looks like Vibe CLI traffic
	// to the upstream.
	mistralVibeUserAgent = "mistral-client-python/Mistral-Vibe/3.0.4"
)

// ApplyUpstreamUserAgent makes a Vibe plan key's upstream requests look like
// Vibe CLI traffic. Other keys keep the User-Agent the caller already set.
func ApplyUpstreamUserAgent(apiKey string, headers http.Header) {
	if strings.HasPrefix(strings.TrimSpace(apiKey), mistralVibeAPIKeyPrefix) {
		headers.Set("User-Agent", mistralVibeUserAgent)
	}
}
