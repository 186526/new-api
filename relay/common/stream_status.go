package common

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
)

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

const maxStreamErrorEntries = 20

// StreamObservation is a bounded, content-free record of one stream. Event
// names and sources only ever hold the constants below, so a frame, an error
// message, a URL or a credential cannot reach it.
type StreamObservation struct {
	ReceivedBytes             int64
	FlushedBytes              int64
	LastEvent                 string
	UpstreamTerminal          string
	DownstreamTerminalFlushed bool
	CancelSource              StreamCancelSource
	// UpstreamUsage records that the upstream reported token counts. It is an
	// observation, not a billing decision: settlement may still use a local
	// count, which UsageSource records when an adapter declares it.
	UpstreamUsage bool
	UsageSource   StreamUsageSource
}

// StreamCancelSource names what ended the stream before its protocol terminal.
type StreamCancelSource string

const (
	StreamCancelSourceNone          StreamCancelSource = ""
	StreamCancelSourceClientContext StreamCancelSource = "client_context"
	StreamCancelSourceServerTimeout StreamCancelSource = "server_timeout"
	StreamCancelSourcePingFailure   StreamCancelSource = "ping_failure"
	StreamCancelSourceWriteError    StreamCancelSource = "write_error"
)

// StreamUsageSource names where the billed usage came from.
type StreamUsageSource string

const (
	StreamUsageSourceNone     StreamUsageSource = ""
	StreamUsageSourceUpstream StreamUsageSource = "upstream"
	StreamUsageSourceLocal    StreamUsageSource = "local"
)

// StreamEventDone is the chat-completions end marker. It is recorded as an
// event, but it is not a protocol terminal event: a protocol with typed
// terminals must still deliver one.
const StreamEventDone = "[DONE]"

// streamObservedEvents is the only set of event names the observation may
// keep. It maps each accepted name to the interned constant that is stored:
// a name read out of a frame is a slice of that frame, so storing the lookup
// key would keep the whole frame alive through the observation.
var streamObservedEvents = map[string]string{
	StreamEventDone:                                StreamEventDone,
	"error":                                        "error",
	"ping":                                         "ping",
	"message_start":                                "message_start",
	"message_delta":                                "message_delta",
	"message_stop":                                 "message_stop",
	"content_block_start":                          "content_block_start",
	"content_block_delta":                          "content_block_delta",
	"content_block_stop":                           "content_block_stop",
	"response.created":                             "response.created",
	"response.in_progress":                         "response.in_progress",
	"response.completed":                           "response.completed",
	"response.done":                                "response.done",
	"response.failed":                              "response.failed",
	"response.incomplete":                          "response.incomplete",
	"response.cancelled":                           "response.cancelled",
	"response.canceled":                            "response.canceled",
	"response.output_item.added":                   "response.output_item.added",
	"response.output_item.done":                    "response.output_item.done",
	"response.content_part.added":                  "response.content_part.added",
	"response.content_part.done":                   "response.content_part.done",
	"response.output_text.delta":                   "response.output_text.delta",
	"response.output_text.done":                    "response.output_text.done",
	"response.output_text.annotation.added":        "response.output_text.annotation.added",
	"response.reasoning_text.delta":                "response.reasoning_text.delta",
	"response.reasoning_text.done":                 "response.reasoning_text.done",
	"response.reasoning_summary_part.added":        "response.reasoning_summary_part.added",
	"response.reasoning_summary_part.done":         "response.reasoning_summary_part.done",
	"response.reasoning_summary_text.delta":        "response.reasoning_summary_text.delta",
	"response.reasoning_summary_text.done":         "response.reasoning_summary_text.done",
	"response.function_call_arguments.delta":       "response.function_call_arguments.delta",
	"response.function_call_arguments.done":        "response.function_call_arguments.done",
	"response.custom_tool_call_input.delta":        "response.custom_tool_call_input.delta",
	"response.custom_tool_call_input.done":         "response.custom_tool_call_input.done",
	"response.audio.delta":                         "response.audio.delta",
	"response.audio_transcript.delta":              "response.audio_transcript.delta",
	"response.image_generation_call.partial_image": "response.image_generation_call.partial_image",
	"response.refusal.delta":                       "response.refusal.delta",
	"response.mcp_call":                            "response.mcp_call",
	"response.mcp_call_arguments.delta":            "response.mcp_call_arguments.delta",
	"response.mcp_call_arguments.done":             "response.mcp_call_arguments.done",
	"response.web_search_call":                     "response.web_search_call",
	"response.compaction":                          "response.compaction",
}

// streamProtocolTerminalEvents are the protocol-level terminal events. The
// chat [DONE] marker is deliberately absent. Like streamObservedEvents, it
// maps each name to the interned constant stored in the observation.
var streamProtocolTerminalEvents = map[string]string{
	"message_stop":        "message_stop",
	"response.completed":  "response.completed",
	"response.done":       "response.done",
	"response.failed":     "response.failed",
	"response.incomplete": "response.incomplete",
	"response.cancelled":  "response.cancelled",
	"response.canceled":   "response.canceled",
}

// IsProtocolTerminalEvent reports whether name is a typed protocol terminal.
func IsProtocolTerminalEvent(name string) bool {
	_, ok := streamProtocolTerminalEvents[name]
	return ok
}

// IsDownstreamTerminalEvent reports whether name ends the stream a client
// reads, including the chat [DONE] marker.
func IsDownstreamTerminalEvent(name string) bool {
	return name == StreamEventDone || IsProtocolTerminalEvent(name)
}

// StreamFrameFacts is what one upstream frame tells the observation. It holds
// only trusted constants and a boolean, so no frame content is retained.
type StreamFrameFacts struct {
	Event        string
	EventKnown   bool
	CarriesUsage bool
}

// streamUsageTokenFields are the usage members that make a usage object the
// upstream's own billing report. An empty object, or one holding only flags,
// says nothing about how the request was billed.
var streamUsageTokenFields = map[string]struct{}{
	"input_tokens":                {},
	"output_tokens":               {},
	"prompt_tokens":               {},
	"completion_tokens":           {},
	"total_tokens":                {},
	"promptTokenCount":            {},
	"candidatesTokenCount":        {},
	"totalTokenCount":             {},
	"cache_read_input_tokens":     {},
	"cache_creation_input_tokens": {},
	"cached_tokens":               {},
	"thoughtsTokenCount":          {},
	"toolUsePromptTokenCount":     {},
	"cachedContentTokenCount":     {},
}

// InspectStreamFrame reads everything the observation needs from one frame in
// a single pass over its top-level members: the event name and whether a usage
// object carries actual token counts. Nested protocol members (Anthropic's
// message.usage, the Responses response.usage) are read from their own values
// only, so unrelated large members never cost a second scan of the frame.
func InspectStreamFrame(data string) StreamFrameFacts {
	if data == StreamEventDone {
		return StreamFrameFacts{Event: StreamEventDone, EventKnown: true}
	}
	if len(data) < 2 || data[0] != '{' {
		return StreamFrameFacts{}
	}
	frame := gjson.Parse(data)
	if !frame.IsObject() {
		return StreamFrameFacts{}
	}
	var facts StreamFrameFacts
	frame.ForEach(func(key, value gjson.Result) bool {
		switch key.String() {
		case "type":
			if canonical, ok := streamObservedEvents[value.String()]; ok {
				facts.Event, facts.EventKnown = canonical, true
			}
		case "usage", "usageMetadata":
			if usageObjectCarriesTokens(value) {
				facts.CarriesUsage = true
			}
		case "message", "response":
			if usageObjectCarriesTokens(value.Get("usage")) {
				facts.CarriesUsage = true
			}
		}
		return !facts.EventKnown || !facts.CarriesUsage
	})
	return facts
}

func usageObjectCarriesTokens(usage gjson.Result) bool {
	if !usage.IsObject() {
		return false
	}
	carries := false
	usage.ForEach(func(key, value gjson.Result) bool {
		if _, ok := streamUsageTokenFields[key.String()]; !ok {
			return true
		}
		if value.Type == gjson.Number && value.Num > 0 {
			carries = true
			return false
		}
		return true
	})
	return carries
}

// EndsTheAnswer reports whether a frame the client reads is the tail of the
// answer: it carries the answer's conclusion (a chat choice's finish_reason, a
// Gemini candidate's finishReason, a Claude stop_reason) or the usage report of
// a stream that already flushed its content, and it carries no answer content
// of its own. A frame that carries content is not a tail frame, because a
// refusal of it loses output the client never read.
//
// Content is any member of a choice's delta other than the bookkeeping role,
// the text of a legacy completions choice, and any member of a Gemini content
// part, whatever its shape: a tool call, an executable code block or an inline
// image is as much output as text is. Only a member that states nothing — null,
// an empty string, an empty object or an empty array — is read as absence.
//
// The conclusion alone is not the test, because the final usage chunk of the
// chat lane states no conclusion: it is the answer's billing tail, written
// after every content frame. An empty reason and Gemini's
// FINISH_REASON_UNSPECIFIED mean the upstream gave no conclusion and are not
// counted.
func EndsTheAnswer(data string) bool {
	if len(data) < 2 || data[0] != '{' {
		return false
	}
	frame := gjson.Parse(data)
	if !frame.IsObject() {
		return false
	}
	var carriesContent, concludes, reportsUsage bool
	if choices := frame.Get("choices"); choices.IsArray() {
		for _, choice := range choices.Array() {
			if choice.Get("finish_reason").String() != "" {
				concludes = true
			}
			// The legacy /v1/completions lane writes choices[].text and no
			// delta: the text is the answer the client reads, so a frame
			// carrying it is a content frame like any other.
			if text := choice.Get("text"); text.Type == gjson.String && text.String() != "" {
				carriesContent = true
			}
			if delta := choice.Get("delta"); delta.IsObject() {
				delta.ForEach(func(key, member gjson.Result) bool {
					if key.String() == "role" {
						return true
					}
					if frameMemberCarriesValue(member) {
						carriesContent = true
					}
					return !carriesContent
				})
			}
		}
	}
	if candidates := frame.Get("candidates"); candidates.IsArray() {
		for _, candidate := range candidates.Array() {
			reason := candidate.Get("finishReason").String()
			if reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
				concludes = true
			}
			for _, part := range candidate.Get("content.parts").Array() {
				if frameMemberCarriesValue(part) {
					carriesContent = true
				}
			}
		}
	}
	if frame.Get("delta.stop_reason").String() != "" {
		concludes = true
	}
	if usageObjectCarriesTokens(frame.Get("usage")) || usageObjectCarriesTokens(frame.Get("usageMetadata")) {
		reportsUsage = true
	}
	return !carriesContent && (concludes || reportsUsage)
}

// frameMemberCarriesValue reports whether one member of a delta or of a content
// part states something the client would read. Only absence is false: null, an
// empty string, an empty object and an empty array name nothing, while every
// other value does, whatever its shape. A tool call and an inline image are
// output as much as text is, so the member is judged whole rather than by a
// member name this file would have to enumerate.
func frameMemberCarriesValue(member gjson.Result) bool {
	switch member.Type {
	case gjson.Null:
		return false
	case gjson.String:
		return member.String() != ""
	case gjson.Number, gjson.True, gjson.False:
		return true
	case gjson.JSON:
		carries := false
		member.ForEach(func(_, child gjson.Result) bool {
			if frameMemberCarriesValue(child) {
				carries = true
			}
			return !carries
		})
		return carries
	}
	return false
}

// StreamEventName reads the event name a JSON frame carries, or the chat end
// marker, and reports whether the name is trusted. The returned name is always
// one of the interned constants, never a slice of the frame.
func StreamEventName(data string) (string, bool) {
	facts := InspectStreamFrame(data)
	return facts.Event, facts.EventKnown
}

// ObserveFrame records what one upstream frame tells the observation: the
// trusted event name, the protocol terminal it carried and whether it reported
// token counts. It is the one place both lanes that read a stream call, so a
// frame is parsed once and the two lanes observe the same facts. Names outside
// the whitelist are dropped, so no frame content is retained.
func (s *StreamStatus) ObserveFrame(data string) {
	if s == nil {
		return
	}
	facts := InspectStreamFrame(data)
	if facts.EventKnown {
		s.ObserveEvent(facts.Event)
		if IsProtocolTerminalEvent(facts.Event) {
			s.MarkUpstreamTerminal(facts.Event)
		}
	}
	if facts.CarriesUsage {
		s.MarkUpstreamUsage()
	}
}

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
	repairFramePending       bool
	repairFrameFlushed       bool
	observation              StreamObservation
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

func isNormalEndReason(reason StreamEndReason) bool {
	switch reason {
	case StreamEndReasonDone, StreamEndReasonEOF, StreamEndReasonHandlerStop:
		return true
	default:
		return false
	}
}

// ObserveReceivedBytes counts bytes read from the upstream stream.
func (s *StreamStatus) ObserveReceivedBytes(n int64) {
	if s == nil || n <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observation.ReceivedBytes += n
}

// ObserveFlushedTotal records the total body size the response writer reports
// after a successful flush. The writer's size is monotonic, so the latest total
// is the flushed byte count and no cross-call state is needed.
func (s *StreamStatus) ObserveFlushedTotal(total int64) {
	if s == nil || total < 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observation.FlushedBytes = total
}

// ObserveEvent records the last trusted event name. Names outside the
// whitelist are dropped so no frame content can be stored, and accepted names
// are stored as the interned constant rather than as a slice of the frame.
func (s *StreamStatus) ObserveEvent(name string) {
	if s == nil {
		return
	}
	canonical, ok := streamObservedEvents[name]
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observation.LastEvent = canonical
}

// MarkUpstreamTerminal records the protocol terminal event the upstream sent.
func (s *StreamStatus) MarkUpstreamTerminal(name string) {
	if s == nil {
		return
	}
	canonical, ok := streamProtocolTerminalEvents[name]
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observation.UpstreamTerminal == "" {
		s.observation.UpstreamTerminal = canonical
	}
}

// MarkDownstreamTerminalFlushed records that a terminal frame reached the
// client through a successful flush.
func (s *StreamStatus) MarkDownstreamTerminalFlushed() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observation.DownstreamTerminalFlushed = true
}

// MarkRepairFramePending records that the relay is about to write the chunk it
// builds in place of a terminal the upstream never sent. A converter that runs
// inside that write reads it through RepairFramePending: the repair chunk
// carries a finish_reason the upstream never sent, so converting it as written
// would close the answer in the client's protocol before the bridge could tell
// the client the answer stopped short.
func (s *StreamStatus) MarkRepairFramePending() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repairFramePending = true
}

// RepairFramePending reports whether the repair chunk is the frame being written
// right now.
func (s *StreamStatus) RepairFramePending() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repairFramePending
}

// ClearRepairFramePending drops a pending mark whose frame was never written, so
// the next frame of the attempt is not read as the relay's repair chunk.
func (s *StreamStatus) ClearRepairFramePending() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repairFramePending = false
}

// MarkRepairFrameFlushed records that the chunk this relay wrote in place of a
// missing terminal reached the client. It is not a protocol completion: the
// upstream never said it finished, so terminalSeen and the outcome stay as they
// were and a bare EOF still reads as the cut through IncompleteEnd. It records
// one fact only, that the client read a frame ending the answer, which is what
// ClosingFrameDelivered reports.
func (s *StreamStatus) MarkRepairFrameFlushed() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repairFrameFlushed = true
	s.repairFramePending = false
}

// ClosingFrameDelivered reports whether the client read a frame that ends the
// answer: the delivered protocol completion DeliveredTerminal reports, or the
// repair chunk this relay wrote in its place. Only the decision about a failed
// write of a closing frame reads the repair half (finalFrameFailure in
// relay/channel/openai/helper.go), because such a frame carried nothing the
// client still needed and must not refund the request. The outcome predicates
// keep to DeliveredTerminal, so a repaired bare EOF is still a truncation.
func (s *StreamStatus) ClosingFrameDelivered() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deliveredTerminal() || s.repairFrameFlushed
}

// RepairFrameDelivered reports whether the frame the client read was the repair
// chunk this relay wrote, not a protocol completion. It says nothing about the
// outcome: the upstream never finished, so Complete() stays false.
func (s *StreamStatus) RepairFrameDelivered() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repairFrameFlushed
}

// SetCancelSource records why the stream ended before its protocol terminal.
func (s *StreamStatus) SetCancelSource(source StreamCancelSource) {
	if s == nil || !isKnownCancelSource(source) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observation.CancelSource == StreamCancelSourceNone {
		s.observation.CancelSource = source
	}
}

func isKnownCancelSource(source StreamCancelSource) bool {
	switch source {
	case StreamCancelSourceNone, StreamCancelSourceClientContext, StreamCancelSourceServerTimeout,
		StreamCancelSourcePingFailure, StreamCancelSourceWriteError:
		return true
	default:
		return false
	}
}

// MarkUpstreamUsage records that an upstream frame carried usage token counts.
// It is an observation only: it never decides the billing source, which stays
// whichever adapter or settlement path declares through SetUsageSource.
func (s *StreamStatus) MarkUpstreamUsage() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observation.UpstreamUsage = true
}

// SetUsageSource records where the billed usage came from.
func (s *StreamStatus) SetUsageSource(source StreamUsageSource) {
	if s == nil {
		return
	}
	switch source {
	case StreamUsageSourceNone, StreamUsageSourceUpstream, StreamUsageSourceLocal:
	default:
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observation.UsageSource = source
}

// Observation returns a copy of the bounded stream record.
func (s *StreamStatus) Observation() StreamObservation {
	if s == nil {
		return StreamObservation{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.observation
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
