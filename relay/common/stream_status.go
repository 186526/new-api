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
	UsageSource               StreamUsageSource
}

// StreamCancelSource names what ended the stream before its protocol terminal.
type StreamCancelSource string

const (
	StreamCancelSourceNone          StreamCancelSource = ""
	StreamCancelSourceClientContext StreamCancelSource = "client_context"
	StreamCancelSourceServerTimeout StreamCancelSource = "server_timeout"
	StreamCancelSourcePingFailure   StreamCancelSource = "ping_failure"
	StreamCancelSourceWriteError    StreamCancelSource = "write_error"
	StreamCancelSourceUpstreamEOF   StreamCancelSource = "upstream_eof"
)

// StreamUsageSource names where the billed usage came from.
type StreamUsageSource string

const (
	StreamUsageSourceNone      StreamUsageSource = ""
	StreamUsageSourceUpstream  StreamUsageSource = "upstream"
	StreamUsageSourceEstimated StreamUsageSource = "estimated"
	StreamUsageSourceLocal     StreamUsageSource = "local"
)

// StreamEventDone is the chat-completions end marker. It is recorded as an
// event, but it is not a protocol terminal event: a protocol with typed
// terminals must still deliver one.
const StreamEventDone = "[DONE]"

const (
	streamTerminalHandlerDone = "handler_done"
	streamTerminalHandlerStop = "handler_stop"
)

// streamObservedEvents is the only set of event names the observation may
// keep. Unknown names are dropped instead of stored.
var streamObservedEvents = map[string]struct{}{
	StreamEventDone:                                {},
	"error":                                        {},
	"ping":                                         {},
	"message_start":                                {},
	"message_delta":                                {},
	"message_stop":                                 {},
	"content_block_start":                          {},
	"content_block_delta":                          {},
	"content_block_stop":                           {},
	"response.created":                             {},
	"response.in_progress":                         {},
	"response.completed":                           {},
	"response.done":                                {},
	"response.failed":                              {},
	"response.incomplete":                          {},
	"response.cancelled":                           {},
	"response.canceled":                            {},
	"response.output_item.added":                   {},
	"response.output_item.done":                    {},
	"response.content_part.added":                  {},
	"response.content_part.done":                   {},
	"response.output_text.delta":                   {},
	"response.output_text.done":                    {},
	"response.output_text.annotation.added":        {},
	"response.reasoning_text.delta":                {},
	"response.reasoning_text.done":                 {},
	"response.reasoning_summary_part.added":        {},
	"response.reasoning_summary_part.done":         {},
	"response.reasoning_summary_text.delta":        {},
	"response.reasoning_summary_text.done":         {},
	"response.function_call_arguments.delta":       {},
	"response.function_call_arguments.done":        {},
	"response.custom_tool_call_input.delta":        {},
	"response.custom_tool_call_input.done":         {},
	"response.audio.delta":                         {},
	"response.audio_transcript.delta":              {},
	"response.image_generation_call.partial_image": {},
	"response.refusal.delta":                       {},
	"response.mcp_call":                            {},
	"response.mcp_call_arguments.delta":            {},
	"response.mcp_call_arguments.done":             {},
	"response.web_search_call":                     {},
	"response.compaction":                          {},
}

// streamProtocolTerminalEvents are the protocol-level terminal events. The
// chat [DONE] marker is deliberately absent.
var streamProtocolTerminalEvents = map[string]struct{}{
	"message_stop":        {},
	"response.completed":  {},
	"response.done":       {},
	"response.failed":     {},
	"response.incomplete": {},
	"response.cancelled":  {},
	"response.canceled":   {},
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

// StreamEventName reads the event name a JSON frame carries in its top-level
// "type" member, or the chat end marker, and reports whether the name is
// trusted. It never returns frame content.
func StreamEventName(data string) (string, bool) {
	if data == StreamEventDone {
		return StreamEventDone, true
	}
	if len(data) < 2 || data[0] != '{' {
		return "", false
	}
	name := gjson.Get(data, "type").String()
	if _, ok := streamObservedEvents[name]; !ok {
		return "", false
	}
	return name, true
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
// goroutine joined, and reports whether it did.
func (s *StreamStatus) ResolveClientCancelAsDone() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.endReason != StreamEndReasonClientGone || !errors.Is(s.endError, context.Canceled) || s.ErrorCount > 0 {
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
// normal end, no soft errors, no protocol failure and, when the protocol
// promised one, its terminal event. Controllers and bridges use it instead of
// assembling the same checks themselves.
func (s *StreamStatus) Complete() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return isNormalEndReason(s.endReason) && s.ErrorCount == 0 && s.response != ResponseOutcomeFailed &&
		!(s.requiresProtocolTerminal && !s.terminalSeen)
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

// ObserveFlushedBytes counts bytes a successful flush sent to the client.
func (s *StreamStatus) ObserveFlushedBytes(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observation.FlushedBytes += int64(n)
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
// whitelist are dropped so no frame content can be stored.
func (s *StreamStatus) ObserveEvent(name string) {
	if s == nil {
		return
	}
	if _, ok := streamObservedEvents[name]; !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observation.LastEvent = name
}

// MarkUpstreamTerminal records the protocol terminal event the upstream sent.
func (s *StreamStatus) MarkUpstreamTerminal(name string) {
	if s == nil || !IsProtocolTerminalEvent(name) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observation.UpstreamTerminal == "" {
		s.observation.UpstreamTerminal = name
	}
}

// MarkUpstreamHandlerDone records a handler that finished the protocol on its
// own, such as a Dify message_end, as the upstream terminal.
func (s *StreamStatus) MarkUpstreamHandlerDone() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observation.UpstreamTerminal == "" {
		s.observation.UpstreamTerminal = streamTerminalHandlerDone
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
		StreamCancelSourcePingFailure, StreamCancelSourceWriteError, StreamCancelSourceUpstreamEOF:
		return true
	default:
		return false
	}
}

// MarkUpstreamUsage records that an upstream frame carried a usage object. It
// keeps any source an adaptor already named, so a later frame cannot overwrite
// a decision made while the stream was being handled.
func (s *StreamStatus) MarkUpstreamUsage() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observation.UsageSource == StreamUsageSourceNone {
		s.observation.UsageSource = StreamUsageSourceUpstream
	}
}

// SetUsageSource records where the billed usage came from.
func (s *StreamStatus) SetUsageSource(source StreamUsageSource) {
	if s == nil {
		return
	}
	switch source {
	case StreamUsageSourceNone, StreamUsageSourceUpstream, StreamUsageSourceEstimated, StreamUsageSourceLocal:
	default:
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observation.UsageSource = source
}

// FrameCarriesUsage reports whether a frame the upstream sent carries a usage
// object. Only the presence of the member is read, never its content.
func FrameCarriesUsage(data string) bool {
	if len(data) < 2 || data[0] != '{' {
		return false
	}
	for _, path := range []string{"usage", "response.usage", "usageMetadata"} {
		if value := gjson.Get(data, path); value.Exists() && value.IsObject() {
			return true
		}
	}
	return false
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
// MarkFailed always wins because an error after completion is still a failure.
func (s *StreamStatus) MarkCompleted() {
	s.markTerminal(ResponseOutcomeCompleted, "")
}

func (s *StreamStatus) MarkIncomplete(reason string) {
	s.markTerminal(ResponseOutcomeIncomplete, reason)
}

func (s *StreamStatus) MarkCancelled() {
	s.markTerminal(ResponseOutcomeCancelled, "")
}

func (s *StreamStatus) markTerminal(outcome ResponseOutcome, incompleteReason string) {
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

// MarkFailed records a protocol failure. Empty details never erase details
// recorded earlier, so a bare error envelope keeps the structured error.
func (s *StreamStatus) MarkFailed(code, errorType string, status int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.terminalSeen = true
	s.response = ResponseOutcomeFailed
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
