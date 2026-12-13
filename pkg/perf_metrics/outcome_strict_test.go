package perfmetrics

import (
	"context"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
)

// The strict protocol requirement is separate from the legacy RequireTerminal:
// a stream that ends on [DONE] without its protocol terminal frame fails,
// while a protocol completion, a legitimate output-limit stop or a client
// cancellation keep their existing classifications.
func TestStreamOutcomeClassification_StrictTerminal(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(*relaycommon.StreamStatus)
		end  relaycommon.StreamEndReason
		want Outcome
	}{
		{"strict completed", (*relaycommon.StreamStatus).MarkCompleted, relaycommon.StreamEndReasonDone, OutcomeSuccess},
		{"strict completed through EOF", (*relaycommon.StreamStatus).MarkCompleted, relaycommon.StreamEndReasonEOF, OutcomeSuccess},
		{"strict done marker without a terminal", nil, relaycommon.StreamEndReasonDone, OutcomeFailure},
		{"strict eof without a terminal", nil, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"strict output limit", func(s *relaycommon.StreamStatus) { s.MarkIncomplete("max_output_tokens") }, relaycommon.StreamEndReasonEOF, OutcomeSuccess},
		{"strict content filter", func(s *relaycommon.StreamStatus) { s.MarkIncomplete("content_filter") }, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"strict client cancel", (*relaycommon.StreamStatus).MarkCancelled, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"strict failure keeps its code", func(s *relaycommon.StreamStatus) { s.MarkFailed("server_error", "", 0) }, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		// A handler panic after the terminal frame already arrived still
		// classifies as a failure, because the stream's own goroutine failed.
		{"strict completed then handler panic", func(s *relaycommon.StreamStatus) {
			s.MarkCompleted()
			s.MarkHandlingFailed()
		}, relaycommon.StreamEndReasonDone, OutcomeFailure},
		// A write failure after a normal EOF is a failure of the stream itself.
		{"strict eof with a failed write", func(s *relaycommon.StreamStatus) {
			s.MarkCompleted()
			s.MarkHandlingFailed()
		}, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		// A client cancellation keeps its ignored classification: the relay did
		// nothing wrong and the sample says nothing about channel health.
		{"cancelled stream with a handler failure", func(s *relaycommon.StreamStatus) {
			s.MarkCancelled()
			s.MarkHandlingFailed()
		}, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := relaycommon.NewStreamStatus()
			stream.RequireProtocolTerminal()
			if tc.mark != nil {
				tc.mark(stream)
			}
			stream.SetEndReason(tc.end, nil)
			assert.Equal(t, tc.want, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{StreamStatus: stream}, nil))
		})
	}
}
