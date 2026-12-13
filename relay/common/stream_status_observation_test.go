package common

import (
	"context"
	"strings"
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
	s.ObserveFlushedTotal(80)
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
	for range 50 {
		wg.Add(4)
		go func() {
			defer wg.Done()
			s.ObserveReceivedBytes(2)
		}()
		go func() {
			defer wg.Done()
			s.ObserveEvent("response.created")
		}()
		go func() {
			defer wg.Done()
			_ = s.Observation()
		}()
		go func() {
			defer wg.Done()
			s.ObserveFlushedTotal(int64(s.Observation().ReceivedBytes))
		}()
	}
	wg.Wait()

	observation := s.Observation()
	assert.Equal(t, int64(100), observation.ReceivedBytes)
	assert.Greater(t, observation.FlushedBytes, int64(0))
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

// ---------- Review regressions ----------

func TestStreamStatus_CancellationIsNotComplete(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		setup func(*StreamStatus)
		end   StreamEndReason
		err   error
	}{
		{"cancelled outcome through EOF", func(s *StreamStatus) { s.MarkCancelled() }, StreamEndReasonEOF, nil},
		{"cancelled outcome through done", func(s *StreamStatus) { s.MarkCancelled() }, StreamEndReasonDone, nil},
		{"handler stop", func(s *StreamStatus) {}, StreamEndReasonHandlerStop, nil},
		{"client gone", func(s *StreamStatus) {}, StreamEndReasonClientGone, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := NewStreamStatus()
			s.RequireProtocolTerminal()
			tc.setup(s)
			s.SetEndReason(tc.end, tc.err)

			assert.False(t, s.Complete(),
				"a cancellation or a handler stop never delivered the whole answer")
		})
	}

	// A completed protocol outcome keeps working, and so does a legitimate
	// truncation the protocol announced with its own terminal frame.
	s := NewStreamStatus()
	s.RequireProtocolTerminal()
	s.MarkCompleted()
	s.SetEndReason(StreamEndReasonHandlerStop, nil)
	assert.True(t, s.Complete())

	incomplete := NewStreamStatus()
	incomplete.RequireProtocolTerminal()
	incomplete.MarkIncomplete("max_tokens")
	incomplete.SetEndReason(StreamEndReasonEOF, nil)
	assert.True(t, incomplete.Complete())
}

func TestStreamStatus_LocalFailureIsNotAProtocolTerminal(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.RequireProtocolTerminal()
	s.MarkLocalFailure("local_conversion", "new_api_error", 502)
	s.SetEndReason(StreamEndReasonHandlerStop, nil)

	assert.False(t, s.OutcomeSnapshot().TerminalSeen,
		"a failure the relay detected itself is not a frame the upstream sent")
	assert.True(t, s.MissingTerminal())
	assert.False(t, s.Complete())
	assert.Equal(t, "local_conversion", s.OutcomeSnapshot().ErrorCode)

	// A real protocol failure frame is a terminal and keeps its classification.
	protocol := NewStreamStatus()
	protocol.RequireProtocolTerminal()
	protocol.MarkFailed("server_error", "server_error", 500)
	protocol.SetEndReason(StreamEndReasonEOF, nil)

	assert.True(t, protocol.OutcomeSnapshot().TerminalSeen)
	assert.False(t, protocol.MissingTerminal())
	assert.Equal(t, "server_error", protocol.OutcomeSnapshot().ErrorCode)
	assert.Equal(t, 500, protocol.OutcomeSnapshot().ErrorStatus)
}

// TestStreamStatus_LocalFailureKeepsADeliveredTerminal covers a failure the
// relay detects after the client read the frame ending the answer. The handling
// failure and its details are still recorded, but the outcome stays the
// completed one that delivered frame decided, so a later write failure cannot
// turn a delivered answer into a failed request.
func TestStreamStatus_LocalFailureKeepsADeliveredTerminal(t *testing.T) {
	t.Parallel()

	delivered := NewStreamStatus()
	delivered.MarkCompleted()
	delivered.MarkDownstreamTerminalFlushed()
	delivered.SetEndReason(StreamEndReasonDone, nil)
	delivered.MarkLocalFailure("bad_response", "new_api_error", 502)

	assert.True(t, delivered.DeliveredTerminal())
	assert.False(t, delivered.HandlingFailed(), "a write after the delivered answer is not part of its result")
	assert.True(t, delivered.Complete())
	assert.Equal(t, string(ResponseOutcomeCompleted), delivered.ResponseOutcome())
	assert.Equal(t, "bad_response", delivered.OutcomeSnapshot().ErrorCode, "the failure and its details stay recorded")

	// The counter-case: nothing was delivered, so the local failure decides.
	undelivered := NewStreamStatus()
	undelivered.MarkCompleted()
	undelivered.SetEndReason(StreamEndReasonHandlerStop, nil)
	undelivered.MarkLocalFailure("bad_response", "new_api_error", 502)

	assert.False(t, undelivered.DeliveredTerminal())
	assert.True(t, undelivered.HandlingFailed())
	assert.True(t, undelivered.ResponseFailed())
	assert.False(t, undelivered.Complete())
}

func TestStreamStatus_HandlingFailureIsSticky(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.MarkCompleted()
	s.SetEndReason(StreamEndReasonDone, nil)
	s.MarkHandlingFailed()

	assert.Equal(t, StreamEndReasonDone, s.EndReason(), "the first end reason is kept")
	assert.True(t, s.HandlingFailed())
	assert.False(t, s.Complete(), "a failed handler goroutine still failed")

	// Recording another end reason later does not erase it either.
	s.SetEndReason(StreamEndReasonEOF, nil)
	assert.Equal(t, StreamEndReasonDone, s.EndReason())
	assert.True(t, s.HandlingFailed())
}

// The snapshot is what settlement logging and outcome metrics read, so the flag
// has to survive that copy as well as the direct accessor.
func TestStreamStatus_SnapshotCarriesHandlingFailure(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.MarkCompleted()
	s.SetEndReason(StreamEndReasonDone, nil)
	assert.False(t, s.OutcomeSnapshot().HandlingFailed)

	s.MarkHandlingFailed()
	assert.True(t, s.OutcomeSnapshot().HandlingFailed,
		"OutcomeSnapshot must carry handling failure to logging and metrics")
}

func TestInspectStreamFrame_ReadsNestedUsageAndDoesNotKeepTheFrame(t *testing.T) {
	t.Parallel()

	for _, data := range []string{
		`{"type":"message_start","message":{"usage":{"input_tokens":12}}}`,
		`{"type":"response.created","response":{"usage":{"input_tokens":3}}}`,
		`{"type":"message_delta","usage":{"output_tokens":4}}`,
		`{"candidates":[],"usageMetadata":{"promptTokenCount":7}}`,
	} {
		assert.True(t, InspectStreamFrame(data).CarriesUsage, data)
	}
	for _, data := range []string{
		`{"type":"message_start","message":{"usage":{}}}`,
		`{"type":"message_delta","usage":{"output_tokens":0}}`,
		`{"type":"message_start"}`,
		`[DONE]`,
	} {
		assert.False(t, InspectStreamFrame(data).CarriesUsage, data)
	}

	assert.Equal(t, StreamFrameFacts{Event: "message_stop", EventKnown: true},
		InspectStreamFrame(`{"type":"message_stop"}`))
	assert.Equal(t, StreamFrameFacts{Event: StreamEventDone, EventKnown: true},
		InspectStreamFrame(StreamEventDone))
}

func TestStreamStatus_StoresInternedEventConstants(t *testing.T) {
	t.Parallel()

	// A name read from a frame is a slice of it. The observation must store the
	// whitelist constant instead, or it would keep the whole frame alive.
	frame := `{"type":"message_stop","padding":"` + strings.Repeat("x", 1<<16) + `"}`
	facts := InspectStreamFrame(frame)
	require.True(t, facts.EventKnown)

	s := NewStreamStatus()
	s.ObserveEvent(facts.Event)
	s.MarkUpstreamTerminal(facts.Event)

	assert.Equal(t, "message_stop", s.Observation().LastEvent)
	assert.Equal(t, "message_stop", s.Observation().UpstreamTerminal)
	// Zeroing the frame proves nothing in the observation aliased it.
	zeroed := []byte(frame)
	for i := range zeroed {
		zeroed[i] = 0
	}
	assert.Equal(t, "message_stop", s.Observation().LastEvent)
	assert.Equal(t, "message_stop", s.Observation().UpstreamTerminal)
}

func BenchmarkInspectStreamFrameLargeFrame(b *testing.B) {
	// A frame like an image or audio delta: megabytes of unrelated content, the
	// event type at the end. Only the top-level members are read.
	payload := `{"type":"response.output_text.delta","delta":"` + strings.Repeat("x", 8<<20) + `"}`

	b.Run("inspect", func(b *testing.B) {
		b.SetBytes(int64(len(payload)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			InspectStreamFrame(payload)
		}
	})
	b.Run("inspect stops once both facts are known", func(b *testing.B) {
		withUsage := `{"type":"message_delta","usage":{"output_tokens":4},"delta":"` + strings.Repeat("x", 8<<20) + `"}`
		b.SetBytes(int64(len(withUsage)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			InspectStreamFrame(withUsage)
		}
	})
	b.Run("inspect usage after a large member", func(b *testing.B) {
		withTrailingUsage := `{"type":"message_delta","delta":"` + strings.Repeat("x", 8<<20) + `","usage":{"output_tokens":4}}`
		b.SetBytes(int64(len(withTrailingUsage)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			InspectStreamFrame(withTrailingUsage)
		}
	})
}

func BenchmarkStreamEventNameLargeFrame(b *testing.B) {
	payload := `{"type":"response.output_text.delta","delta":"` + strings.Repeat("x", 8<<20) + `"}`

	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		StreamEventName(payload)
	}
}

// TestStreamStatus_ObserveFrame records the facts both lanes that read a stream
// need from one frame: the trusted event name, the protocol terminal and
// whether the frame reported usage. It is the shared path the scanner and the
// Bedrock lane call, so the two lanes observe the same facts.
func TestStreamStatus_ObserveFrame(t *testing.T) {
	t.Parallel()

	s := NewStreamStatus()
	s.ObserveFrame(`{"type":"message_start","message":{"usage":{"input_tokens":9}}}`)
	s.ObserveFrame(`{"type":"message_delta","usage":{"output_tokens":4}}`)
	s.ObserveFrame(`{"type":"message_stop"}`)
	s.ObserveFrame(`{"type":"not_a_whitelisted_event"}`)
	s.ObserveFrame(StreamEventDone)

	observation := s.Observation()
	assert.Equal(t, StreamEventDone, observation.LastEvent,
		"the chat end marker is a trusted event name")
	assert.Equal(t, "message_stop", observation.UpstreamTerminal)
	assert.True(t, observation.UpstreamUsage)

	// The chat end marker is not a protocol terminal, so it is not recorded as
	// the upstream's typed terminal even though it ends the stream.
	assert.False(t, IsProtocolTerminalEvent(StreamEventDone))

	var nilStatus *StreamStatus
	nilStatus.ObserveFrame(`{"type":"message_stop"}`)
}
