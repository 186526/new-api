// Package pipeline fixes the order in which request-side repairs run, so every
// converter applies them the same way and a later step never undoes an earlier
// one.
//
// The order is:
//
//  1. decode sidecar    — a gateway carrier from an earlier hop is unpacked
//  2. contextmgmt       — history edits such as tool-use clearing, in pairs
//  3. sanitize          — dangling tool_use / tool_result repair, order kept
//  4. cachebreak.Trim   — at most four prompt-cache breakpoints survive
//  5. outbound strip    — a newly written carrier that the target cannot read
//     is removed, together with fields the target does not accept
//
// Steps 1, 2 and 5 depend on the target and are wired by the host; this package
// records the order and runs the two steps that are pure functions of the
// history, sanitize and trim, so a converter that has nothing else to do calls
// Prepare and gets the fixed behaviour.
package pipeline

import (
	"context"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/cachebreak"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/sanitize"
)

// Steps names the stages in order. Tests pin the list; the host documents it in
// docs/prompt-caching.md and docs/round-trip-carry.md.
var Steps = []string{"decode_sidecar", "contextmgmt", "sanitize", "cachebreak_trim", "outbound_strip"}

// ClaudeMessages applies step 3 to a Claude Messages history, keeping the
// message order so an upstream prefix cache still matches.
func ClaudeMessages(ctx context.Context, messages []dto.ClaudeMessage) ([]dto.ClaudeMessage, error) {
	return sanitize.ClaudeMessages(ctx, messages)
}

// TrimRequest applies step 4 to a Claude request about to be sent to an
// Anthropic-dialect upstream.
func TrimRequest(request *dto.ClaudeRequest, limit int) []string {
	return cachebreak.Trim(request, limit)
}
