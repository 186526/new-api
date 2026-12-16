package common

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
