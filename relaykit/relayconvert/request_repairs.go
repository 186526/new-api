package relayconvert

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/cachebreak"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/carry"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/contextmgmt"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/sanitize"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// ApplyPromptCacheBreakpoints marks prompt-cache breakpoints on a Claude
// request headed for an Anthropic-dialect upstream and keeps the total within
// the upstream's limit. It returns the labels it marked.
func ApplyPromptCacheBreakpoints(request *dto.ClaudeRequest, estimatedTokens int) []string {
	return ApplyPromptCacheBreakpointsWith(request, cachebreak.AllowAllPositions, estimatedTokens, cachebreak.DefaultMinimumTokens, cachebreak.DefaultLimit)
}

// ApplyPromptCacheBreakpointsWith is ApplyPromptCacheBreakpoints under the
// gateway's cache policy: the allowed positions, the smallest prefix worth
// marking, and the upstream's breakpoint limit. A request already carrying a
// breakpoint keeps only its own positions; injection adds to a request that
// has none, or to the free slots of one within the limit.
func ApplyPromptCacheBreakpointsWith(request *dto.ClaudeRequest, positions cachebreak.Positions, estimatedTokens int, minimumTokens int, limit int) []string {
	if request == nil {
		return nil
	}
	injected := cachebreak.InjectWithPositions(request, positions, estimatedTokens, minimumTokens, limit)
	cachebreak.Trim(request, limit)
	return injected
}

// CountPromptCacheBreakpoints answers the number of breakpoints a request
// carries, for diagnostics and tests.
func CountPromptCacheBreakpoints(request *dto.ClaudeRequest) int {
	return cachebreak.Count(request)
}

// CachePolicy is the gateway's prompt-cache policy expressed in the values the
// converter uses: which positions may be marked, the smallest prefix worth
// marking, and the number of breakpoints the upstream accepts.
type CachePolicy struct {
	Inject       bool
	System       bool
	Tools        bool
	Turn         bool
	MinimumToken int
	Limit        int
}

// ApplyPromptCachePolicy is the relay's entry point: it marks the allowed
// positions of a request that carries no breakpoint of its own, and trims a
// request over the upstream's limit. It answers the labels it changed, trimmed
// before marked.
func ApplyPromptCachePolicy(request *dto.ClaudeRequest, policy CachePolicy, estimatedTokens int) []string {
	if request == nil {
		return nil
	}
	limit := policy.Limit
	if limit <= 0 {
		limit = cachebreak.DefaultLimit
	}
	removed := cachebreak.Trim(request, limit)
	if !policy.Inject {
		return removed
	}
	injected := ApplyPromptCacheBreakpointsWith(request,
		cachebreak.Positions{System: policy.System, Tools: policy.Tools, Turn: policy.Turn},
		estimatedTokens, policy.MinimumToken, limit)
	if len(injected) == 0 {
		return removed
	}
	return append(removed, injected...)
}

// TrimPromptCacheBreakpoints keeps a client request with too many breakpoints
// inside the upstream limit and reports the labels it removed.
func TrimPromptCacheBreakpoints(request *dto.ClaudeRequest) []string {
	if request == nil {
		return nil
	}
	return cachebreak.Trim(request, cachebreak.DefaultLimit)
}

// SanitizeClaudeHistory repairs the tool pairing of a Claude history in place,
// as a Claude-bound converter does before the request leaves the gateway. The
// token count endpoint runs it so its figure sizes what would be sent.
func SanitizeClaudeHistory(ctx context.Context, request *dto.ClaudeRequest) {
	if request == nil {
		return
	}
	sanitized, err := sanitize.ClaudeMessages(ctx, request.Messages)
	if err != nil {
		return
	}
	request.Messages = sanitized
}

// ApplyNativeContextManagement runs a Claude client's own context_management
// edits on a request already in the Anthropic dialect, before it reaches a
// native upstream. A request with no edits is left byte-for-byte unchanged.
func ApplyNativeContextManagement(ctx context.Context, request *dto.ClaudeRequest) error {
	if request == nil {
		return nil
	}
	_, err := ApplyContextManagement(ctx, request, 0)
	return err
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

// EstimateTokens is the rough input size context edits are measured with:
// four characters per token over the marshalled messages. It only has to be
// monotonic and roughly proportional, because an edit compares two
// measurements of the same request.
func EstimateTokens(request dto.ClaudeRequest) int {
	var buffer bytes.Buffer
	for _, message := range request.Messages {
		raw, err := kitutil.Marshal(message)
		if err != nil {
			continue
		}
		buffer.Write(raw)
	}
	return buffer.Len() / 4
}

// ContextCompactionRequested reports whether a Claude request asks for the
// compact_20260112 edit. The host answers that edit with its own summarization
// round; the edit's presence is all the converter needs to read.
func ContextCompactionRequested(request *dto.ClaudeRequest) bool {
	return request != nil && contextmgmt.ParseCompaction(request.ContextManagement)
}

// ApplyContextManagement runs a Claude request's context_management edits on
// the history. Conversion targets other than Anthropic ignore the member, so
// the edits are applied here before the request is converted.
func ApplyContextManagement(ctx context.Context, request *dto.ClaudeRequest, minimumTokens int) (contextmgmt.ClearedResult, error) {
	if request == nil || len(request.ContextManagement) == 0 {
		return contextmgmt.ClearedResult{}, nil
	}
	return contextmgmt.Apply(ctx, request, EstimateTokens, minimumTokens)
}

// ClearContextManagementMember sets context_management to null so a converted
// request does not carry an edit its upstream already had applied here.
func ClearContextManagementMember(request *dto.ClaudeRequest) {
	if request == nil || len(request.ContextManagement) == 0 {
		return
	}
	request.ContextManagement = json.RawMessage("null")
}

// EstimateClaudeRequestTokens is the rough input size the context edits are
// measured with: four characters per token over the message text and tool
// results. It only has to be monotonic and roughly proportional, because the
// edit compares two measurements of the same request.
func EstimateClaudeRequestTokens(request *dto.ClaudeRequest) int {
	if request == nil {
		return 0
	}
	var buffer bytes.Buffer
	for _, message := range request.Messages {
		raw, err := kitutil.Marshal(message)
		if err != nil {
			continue
		}
		buffer.Write(raw)
	}
	return buffer.Len() / 4
}
