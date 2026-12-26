package dto

import (
	"strings"

	"github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

// MarkIncomplete gives the terminal event precedence over a missing, null
// or contradictory completed status without turning failures into successes.
func (o *OpenAIResponsesResponse) MarkIncomplete() {
	if status := o.StatusString(); status == "" || status == "completed" {
		o.Status = []byte(`"incomplete"`)
	}
}

func (o *OpenAIResponsesResponse) StatusString() string {
	if o == nil || len(o.Status) == 0 {
		return ""
	}
	var status string
	_ = kitutil.Unmarshal(o.Status, &status)
	return strings.TrimSpace(status)
}

const ResponsesEventCancelled = "response.cancelled"

// Canonicalize the alternate spelling without rewriting the wire payload.
func (e *ResponsesStreamResponse) eventType() string {
	if e.Type == "response.canceled" {
		return ResponsesEventCancelled
	}
	return e.Type
}

// IsTerminal reports a response lifecycle event that carries the final snapshot.
// Standalone error envelopes are handled separately by the transport.
func (e *ResponsesStreamResponse) IsTerminal() bool {
	if e == nil {
		return false
	}
	switch e.eventType() {
	case "response.completed", "response.done", "response.incomplete", "response.failed", ResponsesEventCancelled:
		return true
	}
	return false
}

// FailureType returns the non-success event that must stop conversion.
// Cancellation must keep its distinct outcome and never replay pending tools.
func (e *ResponsesStreamResponse) FailureType() string {
	if e == nil {
		return ""
	}
	switch kind := e.eventType(); kind {
	case "error", "response.error", "response.failed", ResponsesEventCancelled:
		return kind
	}
	return e.Response.FailureType()
}

// FailureType maps a terminal response snapshot to its equivalent stream error.
func (o *OpenAIResponsesResponse) FailureType() string {
	switch o.StatusString() {
	case "failed":
		return "error"
	case "cancelled", "canceled":
		return ResponsesEventCancelled
	}
	return ""
}

func (e *ResponsesStreamResponse) IsFailure() bool {
	return e.FailureType() != ""
}
