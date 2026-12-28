package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStreamEmptyFailureClassification(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		reason StreamEndReason
		change func(*StreamStatus)
		empty  bool
	}{
		{name: "no events", reason: StreamEndReasonEOF, empty: true},
		{name: "metadata only", reason: StreamEndReasonEOF, change: func(status *StreamStatus) { status.ObserveFrame(`{"type":"message_start"}`) }, empty: true},
		{name: "timeout", reason: StreamEndReasonTimeout, empty: true},
		{name: "disconnect", reason: StreamEndReasonClientGone},
		{name: "ping error", reason: StreamEndReasonPingFail},
		{name: "failed write", reason: StreamEndReasonHandlerStop, change: func(status *StreamStatus) { status.SetCancelSource(StreamCancelSourceWriteError) }},
		{name: "output", reason: StreamEndReasonEOF, change: (*StreamStatus).MarkOutputDelivered},
		{name: "delivered terminal", reason: StreamEndReasonScannerErr, change: func(status *StreamStatus) { status.MarkCompleted(); status.MarkDownstreamTerminalFlushed() }},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			status := NewStreamStatus()
			status.RequireProtocolTerminal()
			status.SetEndReason(scenario.reason, nil)
			if scenario.change != nil {
				scenario.change(status)
			}
			require.Equal(t, scenario.empty, status.EmptyFailure())
		})
	}
}
