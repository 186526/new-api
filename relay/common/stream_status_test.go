package common

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStreamStatus_SetEndReason_FirstWins(t *testing.T) {
	t.Parallel()
	s := NewStreamStatus()

	s.SetEndReason(StreamEndReasonDone, nil)
	s.SetEndReason(StreamEndReasonTimeout, nil)
	s.SetEndReason(StreamEndReasonClientGone, fmt.Errorf("context canceled"))

	assert.Equal(t, StreamEndReasonDone, s.EndReason())
	assert.Nil(t, s.EndError())
}

func TestStreamStatus_SetEndReason_WithError(t *testing.T) {
	t.Parallel()
	s := NewStreamStatus()

	expectedErr := fmt.Errorf("read: connection reset")
	s.SetEndReason(StreamEndReasonScannerErr, expectedErr)

	assert.Equal(t, StreamEndReasonScannerErr, s.EndReason())
	assert.Equal(t, expectedErr, s.EndError())
}

func TestStreamStatus_SetEndReason_NilSafe(t *testing.T) {
	t.Parallel()
	var s *StreamStatus
	s.SetEndReason(StreamEndReasonDone, nil)
}

func TestStreamStatus_SetEndReason_Concurrent(t *testing.T) {
	t.Parallel()
	s := NewStreamStatus()

	reasons := []StreamEndReason{
		StreamEndReasonDone,
		StreamEndReasonTimeout,
		StreamEndReasonClientGone,
		StreamEndReasonScannerErr,
		StreamEndReasonHandlerStop,
		StreamEndReasonEOF,
		StreamEndReasonPanic,
		StreamEndReasonPingFail,
	}

	var wg sync.WaitGroup
	for _, r := range reasons {
		wg.Add(1)
		go func(reason StreamEndReason) {
			defer wg.Done()
			s.SetEndReason(reason, nil)
		}(r)
	}
	wg.Wait()

	assert.NotEqual(t, StreamEndReasonNone, s.EndReason())
}

func TestStreamStatus_RecordError_Basic(t *testing.T) {
	t.Parallel()
	s := NewStreamStatus()

	s.RecordError("bad json")
	s.RecordError("another bad json")
	s.RecordError("client gone")

	assert.True(t, s.HasErrors())
	assert.Equal(t, 3, s.TotalErrorCount())
	assert.Len(t, s.Errors, 3)
}

func TestStreamStatus_RecordError_CapAtMax(t *testing.T) {
	t.Parallel()
	s := NewStreamStatus()

	for i := range 30 {
		s.RecordError(fmt.Sprintf("error_%d", i))
	}

	assert.Equal(t, maxStreamErrorEntries, len(s.Errors))
	assert.Equal(t, 30, s.TotalErrorCount())
}

func TestStreamStatus_RecordError_NilSafe(t *testing.T) {
	t.Parallel()
	var s *StreamStatus
	s.RecordError("should not panic")
}

func TestStreamStatus_RecordError_Concurrent(t *testing.T) {
	t.Parallel()
	s := NewStreamStatus()

	var wg sync.WaitGroup
	for i := range 100 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			s.RecordError(fmt.Sprintf("error_%d", idx))
		}(i)
	}
	wg.Wait()

	assert.Equal(t, 100, s.TotalErrorCount())
	assert.LessOrEqual(t, len(s.Errors), maxStreamErrorEntries)
}

func TestStreamStatus_HasErrors_Empty(t *testing.T) {
	t.Parallel()
	s := NewStreamStatus()
	assert.False(t, s.HasErrors())
	assert.Equal(t, 0, s.TotalErrorCount())
}

func TestStreamStatus_HasErrors_NilSafe(t *testing.T) {
	t.Parallel()
	var s *StreamStatus
	assert.False(t, s.HasErrors())
	assert.Equal(t, 0, s.TotalErrorCount())
}

func TestStreamStatus_IsNormalEnd(t *testing.T) {
	t.Parallel()
	tests := []struct {
		reason StreamEndReason
		normal bool
	}{
		{StreamEndReasonDone, true},
		{StreamEndReasonEOF, true},
		{StreamEndReasonHandlerStop, true},
		{StreamEndReasonTimeout, false},
		{StreamEndReasonClientGone, false},
		{StreamEndReasonScannerErr, false},
		{StreamEndReasonPanic, false},
		{StreamEndReasonPingFail, false},
		{StreamEndReasonNone, false},
	}
	for _, tt := range tests {
		s := NewStreamStatus()
		s.SetEndReason(tt.reason, nil)
		assert.Equal(t, tt.normal, s.IsNormalEnd(), "reason=%s", tt.reason)
	}
}

func TestStreamStatus_IsNormalEnd_NilSafe(t *testing.T) {
	t.Parallel()
	var s *StreamStatus
	assert.True(t, s.IsNormalEnd())
}

func TestStreamStatus_Summary(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.SetEndReason(StreamEndReasonDone, nil)
	summary := s.Summary()
	assert.Contains(t, summary, "reason=done")
	assert.NotContains(t, summary, "soft_errors")

	s2 := NewStreamStatus()
	s2.SetEndReason(StreamEndReasonTimeout, nil)
	s2.RecordError("bad json")
	s2.RecordError("write failed")
	summary2 := s2.Summary()
	assert.Contains(t, summary2, "reason=timeout")
	assert.Contains(t, summary2, "soft_errors=2")
}

func TestStreamStatus_Summary_NilSafe(t *testing.T) {
	t.Parallel()
	var s *StreamStatus
	assert.Equal(t, "StreamStatus<nil>", s.Summary())
}

// The writer runs on its own goroutine after the reader has started, so the
// two overlap: a write on the test goroutine would happen before the reader
// exists, and the race detector would see no concurrency to report.
//
// This is a secondary check that puts one write next to every accessor at
// once. It catches a missing lock on most runs but not on every run, because
// a report needs the two goroutines to overlap on the same iteration. The
// per-path guarantee lives in
// TestStreamStatus_EachAccessorReadsWhileAnotherGoroutineSetsTheEndReason,
// whose subtests each overlap a write with a single accessor.
func TestStreamStatus_EndReason_ReadableWhileAnotherGoroutineSetsIt(t *testing.T) {
	t.Parallel()
	s := NewStreamStatus()

	started := make(chan struct{})
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		close(started)
		for i := 0; i < 100000; i++ {
			_ = s.EndReason()
			_ = s.IsNormalEnd()
			_ = s.Summary()
			_ = s.OutcomeSnapshot()
			_ = s.EndError()
		}
	}()

	<-started
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		s.SetEndReason(StreamEndReasonClientGone, fmt.Errorf("context canceled"))
	}()

	<-readerDone
	<-writerDone

	assert.Equal(t, StreamEndReasonClientGone, s.EndReason())
	assert.EqualError(t, s.EndError(), "context canceled")
}

// Overlaps one SetEndReason write with the reads of each accessor, so every
// read path has a test that reports a missing lock on its own.
func TestStreamStatus_EachAccessorReadsWhileAnotherGoroutineSetsTheEndReason(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*StreamStatus){
		"EndReason":       func(s *StreamStatus) { _ = s.EndReason() },
		"EndError":        func(s *StreamStatus) { _ = s.EndError() },
		"IsNormalEnd":     func(s *StreamStatus) { _ = s.IsNormalEnd() },
		"Summary":         func(s *StreamStatus) { _ = s.Summary() },
		"OutcomeSnapshot": func(s *StreamStatus) { _ = s.OutcomeSnapshot() },
	}
	for name, read := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := NewStreamStatus()

			started := make(chan struct{})
			readerDone := make(chan struct{})
			go func() {
				defer close(readerDone)
				close(started)
				for i := 0; i < 100000; i++ {
					read(s)
				}
			}()

			<-started
			writerDone := make(chan struct{})
			go func() {
				defer close(writerDone)
				s.SetEndReason(StreamEndReasonClientGone, fmt.Errorf("context canceled"))
			}()

			<-readerDone
			<-writerDone

			assert.Equal(t, StreamEndReasonClientGone, s.EndReason())
		})
	}
}

func TestStreamStatus_Accessors_NilSafe(t *testing.T) {
	t.Parallel()
	var s *StreamStatus
	assert.Equal(t, StreamEndReasonNone, s.EndReason())
	assert.NoError(t, s.EndError())
	assert.False(t, s.ResolveClientCancelAsDone())
}

func TestStreamStatus_ResolveClientCancelAsDone(t *testing.T) {
	t.Parallel()

	t.Run("client cancellation becomes done once the terminal was delivered", func(t *testing.T) {
		t.Parallel()
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkCompleted()
		s.MarkDownstreamTerminalFlushed()
		s.SetEndReason(StreamEndReasonClientGone, context.Canceled)

		assert.True(t, s.ResolveClientCancelAsDone())
		assert.Equal(t, StreamEndReasonDone, s.EndReason())
		assert.NoError(t, s.EndError())
		assert.True(t, s.IsNormalEnd())
	})

	// MarkCompleted is recorded before the frame is written, so a completion
	// whose write failed is a completion the client never read. Upgrading the
	// cancellation to done would charge an answer nobody received.
	t.Run("a completion the client never received keeps the cancellation", func(t *testing.T) {
		t.Parallel()
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkCompleted()
		s.SetEndReason(StreamEndReasonClientGone, context.Canceled)

		assert.False(t, s.ResolveClientCancelAsDone())
		assert.Equal(t, StreamEndReasonClientGone, s.EndReason())
		assert.False(t, s.Complete())
	})

	t.Run("a soft error keeps the cancellation", func(t *testing.T) {
		t.Parallel()
		s := NewStreamStatus()
		s.SetEndReason(StreamEndReasonClientGone, context.Canceled)
		s.RecordError("write failed")

		assert.False(t, s.ResolveClientCancelAsDone())
		assert.Equal(t, StreamEndReasonClientGone, s.EndReason())
	})

	t.Run("another cancellation error keeps the reason", func(t *testing.T) {
		t.Parallel()
		s := NewStreamStatus()
		s.SetEndReason(StreamEndReasonClientGone, context.DeadlineExceeded)

		assert.False(t, s.ResolveClientCancelAsDone())
		assert.Equal(t, StreamEndReasonClientGone, s.EndReason())
	})

	t.Run("a normal end is left alone", func(t *testing.T) {
		t.Parallel()
		s := NewStreamStatus()
		s.SetEndReason(StreamEndReasonDone, nil)

		assert.False(t, s.ResolveClientCancelAsDone())
		assert.Equal(t, StreamEndReasonDone, s.EndReason())
	})
}

// TestStreamStatus_MarkProtocolFailureKeepsAnEarlierOutcome covers the entry
// the Claude adaptor records an Anthropic error event with. The event is a
// protocol terminal, so it satisfies a strict requirement, but it does not turn
// an outcome an earlier terminal already recorded: the client received a
// completed answer and the error came after it.
func TestStreamStatus_MarkProtocolFailureKeepsAnEarlierOutcome(t *testing.T) {
	t.Run("no earlier outcome becomes failed", func(t *testing.T) {
		t.Parallel()
		s := NewStreamStatus()
		s.RequireProtocolTerminal()

		s.MarkProtocolFailure("api_error", "claude_error", 500)

		assert.False(t, s.MissingTerminal(), "the error event is a terminal")
		assert.Equal(t, string(ResponseOutcomeFailed), s.ResponseOutcome())
		assert.False(t, s.HandlingFailed(), "the failure is the upstream's, not the relay's")
		assert.Equal(t, "api_error", s.OutcomeSnapshot().ErrorCode)
	})

	t.Run("a completed outcome is kept", func(t *testing.T) {
		t.Parallel()
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkCompleted()

		s.MarkProtocolFailure("api_error", "claude_error", 500)

		assert.False(t, s.MissingTerminal())
		assert.Equal(t, string(ResponseOutcomeCompleted), s.ResponseOutcome())
		assert.Equal(t, "api_error", s.OutcomeSnapshot().ErrorCode)
	})

	t.Run("nil status is safe", func(t *testing.T) {
		t.Parallel()
		var s *StreamStatus
		s.MarkProtocolFailure("api_error", "claude_error", 500)
	})
}

func TestStreamStatus_DeliveredTerminal(t *testing.T) {
	t.Parallel()

	var nilStatus *StreamStatus
	assert.False(t, nilStatus.DeliveredTerminal(), "a nil status never delivered a terminal")

	delivered := NewStreamStatus()
	delivered.MarkCompleted()
	delivered.MarkDownstreamTerminalFlushed()
	assert.True(t, delivered.DeliveredTerminal())

	// MarkCompleted is set before the frame is written, so a completed stream
	// whose terminal never reached the client must not report a delivery.
	notFlushed := NewStreamStatus()
	notFlushed.MarkCompleted()
	assert.False(t, notFlushed.DeliveredTerminal(), "a terminal recorded before the write is not a delivery")

	// A client that left before the terminal frame keeps the completion it
	// raced, but nothing was delivered.
	canceled := NewStreamStatus()
	canceled.MarkCompleted()
	canceled.SetEndReason(StreamEndReasonClientGone, context.Canceled)
	canceled.MarkHandlingFailed()
	assert.False(t, canceled.DeliveredTerminal())

	failed := NewStreamStatus()
	failed.MarkDownstreamTerminalFlushed()
	failed.MarkFailed("bad_response", "new_api_error", 500)
	assert.False(t, failed.DeliveredTerminal(), "a failed stream delivered no answer")
}

// TestStreamStatus_DeliveredTerminalAbsorbsLaterFailures covers a write that
// fails after the client read the frame ending the answer. The failure is
// recorded on the stream, but it happened after the answer was delivered, so it
// must not turn the result into a failure.
func TestStreamStatus_DeliveredTerminalAbsorbsLaterFailures(t *testing.T) {
	t.Parallel()

	delivered := NewStreamStatus()
	delivered.RequireTerminal()
	delivered.MarkCompleted()
	delivered.MarkDownstreamTerminalFlushed()
	delivered.MarkHandlingFailed()
	delivered.SetEndReason(StreamEndReasonHandlerStop, errors.New("write failed"))

	assert.True(t, delivered.DeliveredTerminal())
	assert.False(t, delivered.HandlingFailed(), "a write failure after the delivered answer is not part of the result")
	assert.False(t, delivered.OutcomeSnapshot().HandlingFailed)
	assert.True(t, delivered.Complete())

	// The failure recorded before any terminal frame reached the client keeps
	// its meaning.
	failedWrite := NewStreamStatus()
	failedWrite.RequireTerminal()
	failedWrite.MarkCompleted()
	failedWrite.MarkHandlingFailed()
	assert.False(t, failedWrite.DeliveredTerminal())
	assert.True(t, failedWrite.HandlingFailed(), "a write failure before delivery is the result")
	assert.False(t, failedWrite.Complete())
}

// TestStreamStatus_CompleteMatchesOutcomeClassifier pins the rule Complete
// shares with ClassifyRelayOutcome: a protocol that expects a terminal frame,
// recorded no outcome, and did not end on the chat marker was cut short.
func TestStreamStatus_CompleteMatchesOutcomeClassifier(t *testing.T) {
	t.Parallel()

	bareEOF := NewStreamStatus()
	bareEOF.RequireTerminal()
	bareEOF.SetEndReason(StreamEndReasonEOF, nil)
	assert.False(t, bareEOF.Complete(), "an EOF without an outcome on a strict lane is not a success")

	chatDone := NewStreamStatus()
	chatDone.RequireTerminal()
	chatDone.SetEndReason(StreamEndReasonDone, nil)
	assert.True(t, chatDone.Complete(), "the chat [DONE] marker is the one end that completes a lane without an outcome")

	completed := NewStreamStatus()
	completed.RequireTerminal()
	completed.MarkCompleted()
	completed.SetEndReason(StreamEndReasonEOF, nil)
	assert.True(t, completed.Complete(), "a protocol completion ends the stream whatever the transport did")
}

// TestStreamStatus_ClosingFrameDeliveredSeparatesRepairFromCompletion pins the
// one difference between the two predicates: a repair chunk the client read
// ends the answer without completing it, so only the refund decision sees it.
func TestStreamStatus_ClosingFrameDeliveredSeparatesRepairFromCompletion(t *testing.T) {
	t.Parallel()

	var nilStatus *StreamStatus
	assert.False(t, nilStatus.ClosingFrameDelivered(), "a nil status delivered no frame")
	assert.False(t, nilStatus.RepairFrameDelivered())

	// An upstream that closed without a finish_reason: the handler wrote one
	// repair chunk and the client read it.
	repaired := NewStreamStatus()
	repaired.RequireTerminal()
	repaired.SetEndReason(StreamEndReasonEOF, nil)
	repaired.MarkRepairFrameFlushed()
	assert.True(t, repaired.ClosingFrameDelivered(), "the client read the frame that ended the answer")
	assert.True(t, repaired.RepairFrameDelivered())
	assert.False(t, repaired.DeliveredTerminal(), "a repair chunk is not a protocol completion")
	assert.False(t, repaired.Complete(), "the upstream never said it finished")
	assert.Equal(t, "", repaired.ResponseOutcome(), "repair never sets an outcome")
	assert.True(t, repaired.IncompleteEnd(), "a repaired bare EOF is still the cut")

	// The delivery mark alone is not repair: a protocol completion records its
	// own fact, and that one is DeliveredTerminal's.
	completed := NewStreamStatus()
	completed.MarkCompleted()
	completed.MarkDownstreamTerminalFlushed()
	assert.True(t, completed.ClosingFrameDelivered())
	assert.False(t, completed.RepairFrameDelivered())

	// A repair record alone never reaches DeliveredTerminal's requirement of a
	// recorded protocol terminal.
	flushOnly := NewStreamStatus()
	flushOnly.MarkRepairFrameFlushed()
	assert.False(t, flushOnly.DeliveredTerminal())
}
