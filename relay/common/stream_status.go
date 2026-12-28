package common

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const maxStreamErrorEntries = 20

type StreamErrorEntry struct {
	Message   string
	Timestamp time.Time
}

type StreamStatus struct {
	endOnce sync.Once

	mu         sync.Mutex
	ErrorCount int

	endReason StreamEndReason
	endError  error
	Errors    []StreamErrorEntry

	response         ResponseOutcome
	errorCode        string
	errorType        string
	errorStatus      int
	incompleteReason string
	expectsTerminal  bool

	requiresProtocolTerminal bool
	terminalSeen             bool
	handlingFailed           bool
	outputDelivered          bool
	repairFramePending       bool
	repairFrameFlushed       bool
	observation              StreamObservation
}

func NewStreamStatus() *StreamStatus {
	return &StreamStatus{}
}

// SetEndReason records the first reason the stream ended. endOnce keeps the
// first writer, and the fields it sets live under mu so a reader on another
// goroutine, such as a stream handler asking whether the client left, sees
// either the zero value or the recorded one rather than a torn state.
func (s *StreamStatus) SetEndReason(reason StreamEndReason, err error) {
	if s == nil {
		return
	}
	s.endOnce.Do(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.endReason = reason
		s.endError = err
	})
}

// EndReason returns the recorded end reason, or StreamEndReasonNone while the
// stream is still running.
func (s *StreamStatus) EndReason() StreamEndReason {
	if s == nil {
		return StreamEndReasonNone
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.endReason
}

// EndError returns the error recorded with the end reason.
func (s *StreamStatus) EndError() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.endError
}

// ResolveClientCancelAsDone turns a client cancellation that raced the
// delivered completion into a normal end, so it neither logs nor bills as a
// failure. It only touches a cancellation still recorded after every stream
// goroutine joined, and only when the client actually read the frame that ends
// the answer: MarkCompleted is set before that frame is written, so a write
// that then failed leaves a completion the client never received, and charging
// it as done is what DeliveredTerminal exists to prevent. It reports whether it
// corrected the end.
func (s *StreamStatus) ResolveClientCancelAsDone() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.endReason != StreamEndReasonClientGone || !errors.Is(s.endError, context.Canceled) ||
		s.ErrorCount > 0 || !s.deliveredTerminal() {
		return false
	}
	s.endReason = StreamEndReasonDone
	s.endError = nil
	return true
}

func (s *StreamStatus) RecordError(msg string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ErrorCount++
	if len(s.Errors) < maxStreamErrorEntries {
		s.Errors = append(s.Errors, StreamErrorEntry{
			Message:   msg,
			Timestamp: time.Now(),
		})
	}
}

// RequireTerminal declares that the protocol always ends with an explicit
// terminal event, so a stream that ends without one was cut short. The legacy
// requirement treats the chat [DONE] marker as a satisfactory end; use
// RequireProtocolTerminal for protocols whose typed terminal frame must arrive.
func (s *StreamStatus) RequireTerminal() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expectsTerminal = true
}

// RequireProtocolTerminal declares that the protocol ends with a typed
// terminal event even on the paths that also write the chat [DONE] marker, so
// an end that only saw [DONE] was cut short.
func (s *StreamStatus) RequireProtocolTerminal() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requiresProtocolTerminal = true
	s.expectsTerminal = true
}

// MissingTerminal reports whether a protocol that promised a terminal event
// ended without recording one. It is false for streams that never declared
// the requirement.
func (s *StreamStatus) MissingTerminal() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requiresProtocolTerminal && !s.terminalSeen
}

func isNormalEndReason(reason StreamEndReason) bool {
	switch reason {
	case StreamEndReasonDone, StreamEndReasonEOF, StreamEndReasonHandlerStop:
		return true
	default:
		return false
	}
}

func (s *StreamStatus) HasErrors() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ErrorCount > 0
}

func (s *StreamStatus) TotalErrorCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ErrorCount
}

// IsNormalEnd reports whether the recorded end reason is one a delivered
// stream can end with.
func (s *StreamStatus) IsNormalEnd() bool {
	if s == nil {
		return true
	}
	return isNormalEndReason(s.EndReason())
}

func (s *StreamStatus) Summary() string {
	if s == nil {
		return "StreamStatus<nil>"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := &strings.Builder{}
	fmt.Fprintf(b, "reason=%s", s.endReason)
	if s.endError != nil {
		fmt.Fprintf(b, " end_error=%q", s.endError.Error())
	}
	if s.ErrorCount > 0 {
		fmt.Fprintf(b, " soft_errors=%d", s.ErrorCount)
	}
	return b.String()
}
