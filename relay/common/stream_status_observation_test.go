package common

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStreamStatus_RequireProtocolTerminal(t *testing.T) {
	t.Parallel()

	t.Run("strict requirement without a terminal is missing", func(t *testing.T) {
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.SetEndReason(StreamEndReasonDone, nil)

		assert.True(t, s.MissingTerminal())
		assert.False(t, s.Complete())
		assert.Equal(t, StreamEndReasonDone, s.EndReason())
	})

	t.Run("done marker alone does not satisfy the strict requirement", func(t *testing.T) {
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkCompleted()
		s.SetEndReason(StreamEndReasonDone, nil)

		assert.False(t, s.MissingTerminal())
		assert.True(t, s.Complete())
	})

	t.Run("a completed outcome seen through EOF is complete", func(t *testing.T) {
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkCompleted()
		s.SetEndReason(StreamEndReasonEOF, nil)

		assert.False(t, s.MissingTerminal())
		assert.True(t, s.Complete())
	})

	t.Run("a protocol failure counts as a terminal", func(t *testing.T) {
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkFailed("server_error", "", 0)
		s.SetEndReason(StreamEndReasonEOF, nil)

		assert.False(t, s.MissingTerminal())
		assert.False(t, s.Complete())
	})

	t.Run("an incomplete outcome counts as a terminal", func(t *testing.T) {
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkIncomplete("max_output_tokens")
		s.SetEndReason(StreamEndReasonEOF, nil)

		assert.False(t, s.MissingTerminal())
		// A truncation the protocol announced with its own terminal frame is a
		// well-formed end; only ResponseFailed makes the answer incomplete.
		assert.True(t, s.Complete())
	})

	t.Run("a protocol failure is a terminal but not complete", func(t *testing.T) {
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkFailed("server_error", "", 0)
		s.SetEndReason(StreamEndReasonEOF, nil)

		assert.False(t, s.MissingTerminal())
		assert.False(t, s.Complete())
	})

	t.Run("the loose requirement keeps permitting the done marker", func(t *testing.T) {
		s := NewStreamStatus()
		s.RequireTerminal()
		s.SetEndReason(StreamEndReasonDone, nil)

		assert.False(t, s.MissingTerminal())
		assert.True(t, s.Complete())
		assert.False(t, s.OutcomeSnapshot().TerminalRequired)
	})

	t.Run("soft errors make the stream incomplete", func(t *testing.T) {
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkCompleted()
		s.SetEndReason(StreamEndReasonDone, nil)
		s.RecordError("bad frame")

		assert.False(t, s.MissingTerminal())
		assert.False(t, s.Complete())
	})

	t.Run("an abnormal end makes the stream incomplete", func(t *testing.T) {
		s := NewStreamStatus()
		s.RequireProtocolTerminal()
		s.MarkCompleted()
		s.SetEndReason(StreamEndReasonClientGone, context.Canceled)

		assert.False(t, s.MissingTerminal())
		assert.False(t, s.Complete())
	})
}

func TestStreamStatus_StrictRequirement_NilSafe(t *testing.T) {
	t.Parallel()
	var s *StreamStatus
	s.RequireProtocolTerminal()
	assert.False(t, s.MissingTerminal())
	assert.True(t, s.Complete())
}

func TestStreamOutcome_TerminalIncomplete(t *testing.T) {
	t.Parallel()

	strictMissing := StreamOutcome{EndReason: StreamEndReasonDone, TerminalRequired: true}
	assert.True(t, strictMissing.TerminalIncomplete())

	looseMissing := StreamOutcome{EndReason: StreamEndReasonDone}
	assert.False(t, looseMissing.TerminalIncomplete())

	strictSeen := StreamOutcome{EndReason: StreamEndReasonDone, TerminalRequired: true, TerminalSeen: true}
	assert.False(t, strictSeen.TerminalIncomplete())

	strictSeenWithErrors := StreamOutcome{EndReason: StreamEndReasonDone, TerminalRequired: true, TerminalSeen: true, HasErrors: true}
	assert.False(t, strictSeenWithErrors.TerminalIncomplete(), "soft errors are reported by HasErrors, not by the terminal judgement")
}

func TestStreamStatus_Observation(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.ObserveReceivedBytes(120)
	s.ObserveReceivedBytes(30)
	s.ObserveFlushedBytes(64)
	s.ObserveFlushedBytes(16)
	s.ObserveEvent("message_start")
	s.MarkUpstreamTerminal("message_stop")
	s.MarkDownstreamTerminalFlushed()
	s.SetCancelSource(StreamCancelSourceClientContext)
	s.SetUsageSource(StreamUsageSourceLocal)

	observation := s.Observation()
	assert.Equal(t, int64(150), observation.ReceivedBytes)
	assert.Equal(t, int64(80), observation.FlushedBytes)
	assert.Equal(t, "message_start", observation.LastEvent)
	assert.Equal(t, "message_stop", observation.UpstreamTerminal)
	assert.True(t, observation.DownstreamTerminalFlushed)
	assert.Equal(t, StreamCancelSourceClientContext, observation.CancelSource)
	assert.Equal(t, StreamUsageSourceLocal, observation.UsageSource)
}

func TestStreamStatus_Observation_RejectsUnknownEventNames(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.ObserveEvent("message_start")
	s.ObserveEvent("data: {\"secret\":\"sk-abc\"}")
	s.ObserveEvent("")
	s.ObserveEvent("SomethingElse")

	assert.Equal(t, "message_start", s.Observation().LastEvent)
}

func TestStreamStatus_Observation_RejectsUnknownCancelAndUsageSources(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.SetCancelSource("made_up")
	s.SetUsageSource("made_up")

	observation := s.Observation()
	assert.Equal(t, StreamCancelSourceNone, observation.CancelSource)
	assert.Equal(t, StreamUsageSourceNone, observation.UsageSource)
}

func TestStreamStatus_Observation_NegativeBytesAreIgnored(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.ObserveReceivedBytes(-1)
	s.ObserveFlushedBytes(-1)
	s.ObserveFlushedTotal(-1)

	observation := s.Observation()
	assert.Equal(t, int64(0), observation.ReceivedBytes)
	assert.Equal(t, int64(0), observation.FlushedBytes)
}

func TestStreamStatus_Observation_FlushedTotalIsTheLatestTotal(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.ObserveFlushedTotal(120)
	s.ObserveFlushedTotal(200)
	s.ObserveFlushedTotal(180)

	assert.Equal(t, int64(180), s.Observation().FlushedBytes)
}

func TestStreamStatus_Observation_NilSafe(t *testing.T) {
	t.Parallel()
	var s *StreamStatus
	s.ObserveReceivedBytes(10)
	s.ObserveFlushedBytes(10)
	s.ObserveEvent("message_start")
	s.MarkUpstreamTerminal("message_stop")
	s.MarkDownstreamTerminalFlushed()
	s.SetCancelSource(StreamCancelSourceClientContext)
	s.SetUsageSource(StreamUsageSourceUpstream)
	assert.Equal(t, StreamObservation{}, s.Observation())
}

func TestStreamStatus_Observation_Concurrent(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(4)
		go func() {
			defer wg.Done()
			s.ObserveReceivedBytes(2)
		}()
		go func() {
			defer wg.Done()
			s.ObserveFlushedBytes(1)
		}()
		go func() {
			defer wg.Done()
			s.ObserveEvent("response.created")
		}()
		go func() {
			defer wg.Done()
			_ = s.Observation()
		}()
		_ = i
	}
	wg.Wait()

	observation := s.Observation()
	assert.Equal(t, int64(100), observation.ReceivedBytes)
	assert.Equal(t, int64(50), observation.FlushedBytes)
	assert.Equal(t, "response.created", observation.LastEvent)
}

func TestStreamEventName(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		data string
		name string
		ok   bool
	}{
		{"[DONE]", StreamEventDone, true},
		{`{"type":"message_start","message":{"id":"x"}}`, "message_start", true},
		{`{"type": "response.completed", "response": {}}`, "response.completed", true},
		{`{"type":"response.created"}`, "response.created", true},
		{`{"type":"made_up.event"}`, "", false},
		{`{"type":"sk-abc"}`, "", false},
		{`data: {"type":"message_start"}`, "", false},
		{`not json`, "", false},
		{"", "", false},
	} {
		name, ok := StreamEventName(tc.data)
		assert.Equal(t, tc.ok, ok, tc.data)
		assert.Equal(t, tc.name, name, tc.data)
	}

	assert.True(t, IsProtocolTerminalEvent("message_stop"))
	assert.True(t, IsProtocolTerminalEvent("response.completed"))
	assert.False(t, IsProtocolTerminalEvent(StreamEventDone), "[DONE] is not a protocol terminal")
	assert.False(t, IsProtocolTerminalEvent("response.created"))
	assert.True(t, IsDownstreamTerminalEvent(StreamEventDone))
	assert.True(t, IsDownstreamTerminalEvent("response.failed"))
	assert.False(t, IsDownstreamTerminalEvent("response.output_text.delta"))
}

func TestStreamOutcomeSnapshot_ExposesTerminalFacts(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.RequireProtocolTerminal()
	s.MarkCompleted()
	s.SetEndReason(StreamEndReasonDone, nil)

	outcome := s.OutcomeSnapshot()
	assert.True(t, outcome.TerminalRequired)
	assert.True(t, outcome.TerminalSeen)
	assert.False(t, outcome.TerminalIncomplete())

	strict := NewStreamStatus()
	strict.RequireProtocolTerminal()
	strict.SetEndReason(StreamEndReasonEOF, nil)

	outcome = strict.OutcomeSnapshot()
	require.True(t, outcome.TerminalRequired)
	assert.False(t, outcome.TerminalSeen)
	assert.True(t, outcome.TerminalIncomplete())
}
