package internal

import (
	"context"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/contextmgmt"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// ApplyConvertedContextManagement runs the context_management edits a request
// carried before conversion, on the Claude history the converters built.
//
// Both Claude-bound converters (from Chat and from Responses) end with this
// step: the edits remove tool pairs as a unit, and the tool pairing that
// follows must see the history the upstream will read. The member is then
// dropped so the converted request does not carry an edit already applied here.
func ApplyConvertedContextManagement(ctx context.Context, request *dto.ClaudeRequest) error {
	if request == nil || len(request.ContextManagement) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := contextmgmt.Apply(ctx, request, estimateConvertedTokens, 0); err != nil {
		return err
	}
	request.ContextManagement = nil
	return nil
}

// estimateConvertedTokens is the rough input size the edit compares before and
// after: four characters per token over the marshalled messages.
func estimateConvertedTokens(request dto.ClaudeRequest) int {
	size := 0
	for _, message := range request.Messages {
		raw, err := kitutil.Marshal(message)
		if err != nil {
			continue
		}
		size += len(raw)
	}
	return size / 4
}
