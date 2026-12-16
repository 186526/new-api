package common

// Complete reports whether the stream delivered its deliverable answer: a
// normal end, no soft errors, no protocol failure or cancellation and, when
// the protocol promised one, its terminal event. A cancellation is never
// complete even when the upstream had already announced a protocol terminal,
// because the client did not receive the rest of the stream. Controllers and
// bridges use it instead of assembling the same checks themselves.
func (s *StreamStatus) Complete() bool {
	return !s.IncompleteEnd()
}

// IncompleteEnd reports whether the stream must not be counted as a clean end.
// It is the one predicate the consume log, the request policy and the
// performance metrics share: a stream that ends on a reason other than a
// normal one, recorded a soft error or a handling failure that preceded
// delivery, failed or was cancelled, or was promised a terminal frame it never
// saw was cut short. A protocol that expects a terminal frame and recorded no
// outcome ended before the frame that decides its result; [DONE] is the one end
// that says the chat lane finished on its own, which is the same rule
// ClassifyRelayOutcome applies.
//
// An incomplete outcome the upstream left unexplained is a failure too: it said
// the answer stopped short and named nothing a reader accepts as a truncation it
// can bill — an empty reason, or one this tree does not recognise such as
// `server_error` — so the log must not call it ok while the health sample calls
// it a failure.
func (s *StreamStatus) IncompleteEnd() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.incompleteEnd()
}

// incompleteEnd is IncompleteEnd for callers that hold mu.
func (s *StreamStatus) incompleteEnd() bool {
	if !isNormalEndReason(s.endReason) || s.ErrorCount > 0 || s.handlingFailedResult() ||
		s.response == ResponseOutcomeFailed || s.response == ResponseOutcomeCancelled ||
		s.unexplainableIncomplete() ||
		(s.requiresProtocolTerminal && !s.terminalSeen) {
		return true
	}
	return s.expectsTerminal && s.response == ResponseOutcomeUnknown && s.endReason != StreamEndReasonDone
}

// unexplainableIncomplete reports an incomplete outcome the upstream never
// explained: it stopped the answer short and named no reason this tree accepts
// as one. It is read by IncompleteEnd so the log agrees with the health sample,
// which counts that shape as a failure. Callers hold mu.
func (s *StreamStatus) unexplainableIncomplete() bool {
	return s.response == ResponseOutcomeIncomplete &&
		ClassifyIncompleteReason(s.incompleteReason) == IncompleteReasonUnrecognized
}

// DeliveredTerminal reports whether the client received the frame that ends
// the answer it asked for: a protocol completion was recorded and at least one
// terminal frame reached the client through a successful flush. It says
// nothing about how the stream ended afterwards, which is why MarkCompleted
// alone is not enough: the adaptors mark it before the frame is written, and a
// write that then fails leaves the client without the answer.
func (s *StreamStatus) DeliveredTerminal() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deliveredTerminal()
}

// deliveredTerminal is DeliveredTerminal for callers that hold mu.
func (s *StreamStatus) deliveredTerminal() bool {
	return s.terminalSeen && s.response == ResponseOutcomeCompleted &&
		s.observation.DownstreamTerminalFlushed
}

// handlingFailedResult is the handling failure without the failures that came
// after the client had already read the answer: a write into a connection the
// client closed, or a stop that follows the delivered frame, cannot change
// what the client received, so it is not part of the result either. Callers
// hold mu.
func (s *StreamStatus) handlingFailedResult() bool {
	return s.handlingFailed && !s.deliveredTerminal()
}

// MarkCompleted, MarkIncomplete and MarkCancelled keep the first terminal seen;
// MarkFailed always wins because an error after completion is still a failure,
// and MarkProtocolFailure does not overwrite a terminal already recorded because
// an error frame of a completed protocol changes nothing the client received.
// All of them record a protocol terminal: they are called from a typed protocol
// event, so a strict stream that delivered one was not cut short. A
// cancellation still never counts as Complete.
func (s *StreamStatus) MarkCompleted() {
	s.markProtocolTerminal(ResponseOutcomeCompleted, "")
}

func (s *StreamStatus) MarkIncomplete(reason string) {
	s.markProtocolTerminal(ResponseOutcomeIncomplete, reason)
}

func (s *StreamStatus) MarkCancelled() {
	s.markProtocolTerminal(ResponseOutcomeCancelled, "")
}

func (s *StreamStatus) markProtocolTerminal(outcome ResponseOutcome, incompleteReason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.terminalSeen = true
	if s.response != ResponseOutcomeUnknown {
		return
	}
	s.response = outcome
	s.incompleteReason = incompleteReason
}

// MarkLocalFailure records a failure the relay itself detected, such as a
// conversion error or a failed write, without pretending the upstream sent a
// protocol failure terminal. A stream that only saw local failures still has
// no terminal event. Once the client read the frame that ended the answer, that
// frame decides the stream's result: only the handling failure and its details
// are recorded, so a failure of a later write cannot turn a delivered answer
// into a failed request.
func (s *StreamStatus) MarkLocalFailure(code, errorType string, status int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlingFailed = true
	if !s.deliveredTerminal() {
		s.response = ResponseOutcomeFailed
	}
	s.setErrorDetails(code, errorType, status)
}

// MarkFailed records a protocol failure the upstream announced with its own
// terminal frame, such as response.failed. It counts as a terminal because the
// upstream said the stream was over. Empty details never erase details
// recorded earlier, so a bare error envelope keeps the structured error.
func (s *StreamStatus) MarkFailed(code, errorType string, status int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.terminalSeen = true
	s.response = ResponseOutcomeFailed
	s.setErrorDetails(code, errorType, status)
}

// MarkProtocolFailure records a failure the upstream announced in its own
// protocol, such as an Anthropic error event. It counts as a terminal, and it
// keeps an outcome an earlier terminal already recorded instead of overwriting
// it: the stream was complete when the error arrived, and the error is an
// observation of it rather than a different result. Only a stream that had no
// outcome yet becomes failed, which is the case of an error event the upstream
// sends in place of the rest of the stream. Unlike MarkLocalFailure it does not
// mark the relay's own handling failed: the failure is the upstream's.
func (s *StreamStatus) MarkProtocolFailure(code, errorType string, status int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.terminalSeen = true
	if s.response == ResponseOutcomeUnknown {
		s.response = ResponseOutcomeFailed
	}
	s.setErrorDetails(code, errorType, status)
}

// setErrorDetails keeps the first non-empty detail of each kind. Callers hold mu.
func (s *StreamStatus) setErrorDetails(code, errorType string, status int) {
	if code != "" {
		s.errorCode = code
	}
	if errorType != "" {
		s.errorType = errorType
	}
	if status != 0 {
		s.errorStatus = status
	}
}

// MarkHandlingFailed records that one of the stream's own goroutines failed,
// for example on a panic or a failed downstream write. It is sticky: a handler
// failure that happens after the stream already recorded [DONE] or EOF must
// still classify as a failure, so it cannot live in the first-wins end reason.
func (s *StreamStatus) MarkHandlingFailed() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlingFailed = true
}

// HandlingFailed reports whether a stream goroutine failed after or while the
// stream ran, independently of the end reason that happened to be recorded
// first. A failure recorded after the client had already read the frame that
// ends the answer is not part of the result: a failed write into a connection
// the client closed after reading the answer, or a stop that follows the
// delivered frame, cannot change what it received.
func (s *StreamStatus) HandlingFailed() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handlingFailedResult()
}

// HandlingFailedAfterDelivery reports whether the stream's own handler failed
// only after the client already read the frame ending the answer. One rule
// covers both lanes that meet this shape: the failure is recorded and logged,
// and it is not part of the result, because it cannot change what the client
// received.
func (s *StreamStatus) HandlingFailedAfterDelivery() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handlingFailed && s.deliveredTerminal()
}

func (s *StreamStatus) ResponseOutcome() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.response)
}

func (s *StreamStatus) ResponseFailed() bool {
	return s.ResponseOutcome() == string(ResponseOutcomeFailed)
}

func (s *StreamStatus) OutcomeSnapshot() StreamOutcome {
	if s == nil {
		return StreamOutcome{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return StreamOutcome{
		EndReason:        s.endReason,
		HasErrors:        s.ErrorCount > 0,
		ExpectsTerminal:  s.expectsTerminal,
		Response:         s.response,
		ErrorCode:        s.errorCode,
		ErrorType:        s.errorType,
		ErrorStatus:      s.errorStatus,
		IncompleteReason: s.incompleteReason,
		TerminalRequired: s.requiresProtocolTerminal,
		TerminalSeen:     s.terminalSeen,
		HandlingFailed:   s.handlingFailedResult(),

		HandlingFailedAfterDelivery: s.handlingFailed && s.deliveredTerminal(),
	}
}
