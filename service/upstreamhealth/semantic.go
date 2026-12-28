// Package upstreamhealth observes upstream replies without retaining their contents.
package upstreamhealth

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
)

// CheckBody classifies a complete generation response. HTML inside an answer
// is legitimate content. Only the envelope itself must be JSON.
func CheckBody(body []byte) string {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return "empty"
	}
	if body[0] == '<' {
		return "html"
	}
	if !gjson.ValidBytes(body) {
		return "invalid_json"
	}
	root := gjson.ParseBytes(body)
	if root.Get("response").IsObject() {
		root = root.Get("response")
	}
	if reason := responseError(root); reason != "" {
		return reason
	}
	if hasOutput(root) || allowedEmpty(root) {
		return ""
	}
	return "empty"
}

func responseError(root gjson.Result) string {
	if root.Get("error").Type != gjson.Null {
		return "upstream_error"
	}
	switch root.Get("status").String() {
	case "failed", "canceled", "cancelled":
		return "upstream_error"
	case "incomplete":
		if !allowedStop(root.Get("incomplete_details.reason").String()) {
			return "incomplete"
		}
	}
	return ""
}

func allowedStop(reason string) bool {
	switch strings.ToLower(reason) {
	case "length", "max_output_tokens", "max_tokens", "content_filter", "content_policy_violation", "safety", "refusal", "blocked", "blocklist", "prohibited_content", "recitation", "spii", "image_safety", "image_prohibited_content":
		return true
	}
	return false
}

func allowedEmpty(root gjson.Result) bool {
	if allowedStop(root.Get("stop_reason").String()) || allowedStop(root.Get("delta.stop_reason").String()) || allowedStop(root.Get("incomplete_details.reason").String()) {
		return true
	}
	if reason := root.Get("promptFeedback.blockReason").String(); reason != "" && reason != "BLOCK_REASON_UNSPECIFIED" {
		return true
	}
	switch root.Get("status").String() {
	case "in_progress", "queued":
		return true
	}
	for _, choice := range root.Get("choices").Array() {
		if allowedStop(choice.Get("finish_reason").String()) {
			return true
		}
	}
	for _, candidate := range root.Get("candidates").Array() {
		if allowedStop(candidate.Get("finishReason").String()) {
			return true
		}
	}
	return false
}

func present(value gjson.Result) bool {
	switch value.Type {
	case gjson.String:
		return strings.TrimSpace(value.Str) != ""
	case gjson.JSON:
		found := false
		value.ForEach(func(_, item gjson.Result) bool { found = item.Type != gjson.Null; return !found })
		return found
	}
	return false
}

func content(block gjson.Result) bool {
	if block.Type == gjson.String {
		return present(block)
	}
	switch block.Get("type").String() {
	case "tool_use", "server_tool_use", "function_call", "custom_tool_call", "mcp_call", "web_search_call", "file_search_call", "computer_call", "image_generation_call", "code_interpreter_call", "redacted_thinking", "compaction", "refusal":
		return true
	}
	for _, key := range []string{"text", "thinking", "refusal", "reasoning_content", "reasoning", "function_call", "functionCall", "tool_calls", "inlineData", "fileData", "executableCode", "audio", "partial_json", "encrypted_content", "summary"} {
		if present(block.Get(key)) {
			return true
		}
	}
	return false
}

func messageOutput(message gjson.Result) bool {
	if content(message) {
		return true
	}
	parts := message.Get("content")
	if parts.Type == gjson.String {
		return present(parts)
	}
	for _, part := range parts.Array() {
		if content(part) {
			return true
		}
	}
	return false
}

func hasOutput(root gjson.Result) bool {
	for _, choice := range root.Get("choices").Array() {
		if present(choice.Get("text")) || messageOutput(choice.Get("delta")) || messageOutput(choice.Get("message")) {
			return true
		}
	}
	for _, candidate := range root.Get("candidates").Array() {
		for _, part := range candidate.Get("content.parts").Array() {
			if content(part) {
				return true
			}
		}
	}
	for _, item := range root.Get("output").Array() {
		if messageOutput(item) {
			return true
		}
	}
	// Responses echoes request configuration in text and reasoning. Only
	// actual output items and the output_text shortcut contain an answer.
	if root.Get("output").IsArray() || root.Get("object").String() == "response" {
		return present(root.Get("output_text"))
	}
	return messageOutput(root) || present(root.Get("output_text")) || present(root.Get("completion")) || present(root.Get("result"))
}

// FrameHasOutput uses the same content rules for a downstream delivery as
// for the upstream first-token clock, without retaining the payload.
func FrameHasOutput(data string) bool {
	var state frames
	state.inspect(data)
	return state.output
}

type frames struct {
	output    bool
	exception bool
	strict    bool
	terminal  bool
	reason    string
}

// Frame only needs to inspect the beginning of a live stream. StreamStatus
// owns the termination verdict once the scanner has seen output.
func (state *frames) inspect(data string) {
	if data == "[DONE]" {
		if !state.strict {
			state.terminal = true
		}
		return
	}
	if !gjson.Valid(data) {
		state.reason = "invalid_json"
		return
	}
	frame := gjson.Parse(data)
	kind := frame.Get("type").String()
	if strings.HasPrefix(kind, "response.") || kind == "message_start" || strings.HasPrefix(kind, "content_block_") || kind == "message_delta" {
		state.strict = true
	}
	switch kind {
	case "error", "response.error", "response.failed", "response.cancelled", "response.canceled":
		state.reason = "upstream_error"
	case "response.completed", "response.done", "response.incomplete":
		state.terminal = true
		frame = frame.Get("response")
		if reason := responseError(frame); reason != "" {
			state.reason = reason
		}
	case "message_stop":
		state.terminal = true
	case "ping", "message_start", "response.created", "response.in_progress":
		return
	case "response.output_text.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta", "response.function_call_arguments.delta", "response.refusal.delta", "response.audio.delta":
		state.output = state.output || present(frame.Get("delta"))
		return
	}
	if frame.Get("error").Type != gjson.Null {
		state.reason = "upstream_error"
	}
	if !state.output {
		state.output = hasOutput(frame) || content(frame.Get("content_block")) || content(frame.Get("delta")) || messageOutput(frame.Get("item"))
		state.exception = state.exception || allowedEmpty(frame)
	}
}

func (state frames) failure() string {
	if state.reason != "" {
		return state.reason
	}
	if !state.output && !state.exception {
		return "empty"
	}
	return ""
}

// CheckStream validates the entire recorder body used by active probes,
// independently of the size limit applied to diagnostic log text.
func CheckStream(body []byte) string {
	var state frames
	for line := range bytes.SplitSeq(body, []byte{'\n'}) {
		payload, found := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
		if !found {
			continue
		}
		if data := bytes.TrimSpace(payload); len(data) != 0 {
			state.inspect(string(data))
		}
	}
	if state.strict && !state.terminal {
		return "missing_terminal"
	}
	return state.failure()
}
