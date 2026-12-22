package relayconvert

import (
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/cachebreak"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/carry"
)

// ApplyPromptCacheBreakpoints marks prompt-cache breakpoints on a Claude
// request headed for an Anthropic-dialect upstream and keeps the total within
// the upstream's limit. It returns the labels it marked.
func ApplyPromptCacheBreakpoints(request *dto.ClaudeRequest, estimatedTokens int) []string {
	if request == nil {
		return nil
	}
	injected := cachebreak.Inject(request, estimatedTokens, cachebreak.DefaultMinimumTokens, cachebreak.DefaultLimit)
	cachebreak.Trim(request, cachebreak.DefaultLimit)
	return injected
}

// TrimPromptCacheBreakpoints keeps a client request with too many breakpoints
// inside the upstream limit and reports the labels it removed.
func TrimPromptCacheBreakpoints(request *dto.ClaudeRequest) []string {
	if request == nil {
		return nil
	}
	return cachebreak.Trim(request, cachebreak.DefaultLimit)
}

// StripGatewayCarriers removes the gateway's own reasoning carriers from a
// Claude history before it reaches a native upstream. Such an upstream would
// reject a carrier or read it as a real redacted_thinking block.
func StripGatewayCarriers(request *dto.ClaudeRequest) {
	if request == nil {
		return
	}
	request.Messages = carry.StripClaude(request.Messages)
}

// HasGatewayCarrier reports whether a Claude history contains a gateway
// reasoning carrier.
func HasGatewayCarrier(messages []dto.ClaudeMessage) bool {
	for _, message := range messages {
		if _, found := carry.CarrierOfClaudeRedacted([]dto.ClaudeMessage{message}); found {
			return true
		}
	}
	return false
}
