package common

type StreamEndReason string

const (
	StreamEndReasonNone        StreamEndReason = ""
	StreamEndReasonDone        StreamEndReason = "done"
	StreamEndReasonTimeout     StreamEndReason = "timeout"
	StreamEndReasonClientGone  StreamEndReason = "client_gone"
	StreamEndReasonScannerErr  StreamEndReason = "scanner_error"
	StreamEndReasonHandlerStop StreamEndReason = "handler_stop"
	StreamEndReasonEOF         StreamEndReason = "eof"
	StreamEndReasonPanic       StreamEndReason = "panic"
	StreamEndReasonPingFail    StreamEndReason = "ping_fail"
	// StreamEndReasonResponseFailed is the upstream's own failure terminal, such
	// as a Responses response.failed frame. The stream ended exactly as the
	// protocol said it would, on an answer that failed, so it is neither a
	// normal end nor the short read eof and scanner_error describe.
	StreamEndReasonResponseFailed StreamEndReason = "response_failed"
	// StreamEndReasonResponseCancelled is the upstream's own cancellation
	// terminal, such as a Responses response.cancelled frame. The answer was
	// abandoned instead of completed, so it is not a normal end either; it is a
	// different fact from the client leaving, which records client_gone.
	StreamEndReasonResponseCancelled StreamEndReason = "response_cancelled"
)

// ResponseOutcome is the protocol-level result of one response, independent of
// how the transport ended. Adaptors mark it from the events they already parse.
type ResponseOutcome string

const (
	ResponseOutcomeUnknown    ResponseOutcome = ""
	ResponseOutcomeCompleted  ResponseOutcome = "completed"
	ResponseOutcomeFailed     ResponseOutcome = "failed"
	ResponseOutcomeIncomplete ResponseOutcome = "incomplete"
	ResponseOutcomeCancelled  ResponseOutcome = "cancelled"
)

// IncompleteReasonClass groups the reason an upstream gave for stopping an
// answer short. One list serves both readers: the consume log and the health
// sample must not disagree about the same frame.
type IncompleteReasonClass string

const (
	// IncompleteReasonOutputLimit is a truncation the caller asked for by
	// capping the answer, so the request is billed and the sample is healthy.
	IncompleteReasonOutputLimit IncompleteReasonClass = "output_limit"
	// IncompleteReasonPolicyFiltered is the upstream refusing content, which is
	// neither a healthy answer nor this relay's failure.
	IncompleteReasonPolicyFiltered IncompleteReasonClass = "policy_filtered"
	// IncompleteReasonUnrecognized covers a reason this tree does not know and
	// the empty reason: saying nothing is not an explanation.
	IncompleteReasonUnrecognized IncompleteReasonClass = "unrecognized"
)

// ClassifyIncompleteReason maps an upstream's incomplete reason onto the class
// both readers act on. An empty reason is unrecognized, not absent.
func ClassifyIncompleteReason(reason string) IncompleteReasonClass {
	switch reason {
	case "max_output_tokens", "max_tokens":
		return IncompleteReasonOutputLimit
	case "content_filter", "safety", "content_policy_violation":
		return IncompleteReasonPolicyFiltered
	default:
		return IncompleteReasonUnrecognized
	}
}

// StreamOutcome holds classification facts only; upstream messages never
// enter it because they may contain credentials or request content.
type StreamOutcome struct {
	EndReason        StreamEndReason
	HasErrors        bool
	ExpectsTerminal  bool
	Response         ResponseOutcome
	ErrorCode        string
	ErrorType        string
	ErrorStatus      int
	IncompleteReason string
	TerminalRequired bool
	TerminalSeen     bool
	HandlingFailed   bool
	// HandlingFailedAfterDelivery records a failure that happened after the
	// client already read the frame ending the answer. It is kept out of the
	// result (HandlingFailed stays false) precisely because the answer was
	// delivered, but the observation still names it, so a late failure of
	// either lane leaves a trace instead of disappearing.
	HandlingFailedAfterDelivery bool
}

// TerminalIncomplete reports whether a protocol that promises a typed
// terminal event ended without a terminal outcome. Callers classify that
// stream as failed.
func (o StreamOutcome) TerminalIncomplete() bool {
	return o.TerminalRequired && !o.TerminalSeen
}
