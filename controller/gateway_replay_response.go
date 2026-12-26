package controller

import (
	"bufio"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/replay"
	"github.com/tidwall/gjson"
)

func observeProbe(response *http.Response, start time.Time, result *replay.Result) {
	reader := &io.LimitedReader{R: response.Body, N: 1<<20 + 1}
	if strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream") {
		observeProbeStream(reader, start, result)
	} else {
		body, err := io.ReadAll(reader)
		if err != nil || reader.N <= 0 || !gjson.ValidBytes(body) {
			result.Error = "invalid_response"
			return
		}
		observeProbeFrame(gjson.ParseBytes(body), result)
	}
	if result.Error != "" {
		return
	}
	switch result.Terminal {
	case "missing", "":
		result.Error = "terminal_missing"
	case "failed", "cancelled":
		result.Error = "upstream_failed"
	}
}

func observeProbeStream(reader *io.LimitedReader, start time.Time, result *replay.Result) {
	var calls probeCalls
	defer calls.finish(result)
	result.Terminal = "missing"
	reason := ""
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 256<<10)
	for scanner.Scan() {
		raw, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		raw = strings.TrimSpace(raw)
		if raw == "[DONE]" {
			if result.Protocol == string(types.RelayFormatOpenAI) && reason != "" {
				result.Terminal = reason
			}
			return
		}
		if !gjson.Valid(raw) {
			result.Error = "invalid_response"
			return
		}
		frame := gjson.Parse(raw)
		calls.frame(frame, result)
		if result.TTFTMillis == nil && (len(calls.byIndex) > 0 || probeContent(frame)) {
			elapsed := time.Since(start).Milliseconds()
			result.TTFTMillis = &elapsed
		}
		if result.Error != "" || result.Terminal == "failed" || result.Terminal == "cancelled" {
			return
		}
		switch result.Protocol {
		case types.RelayFormatClaude:
			if frame.Get("type").Str == "message_stop" {
				if reason != "" {
					result.Terminal = reason
				}
				return
			}
			if value := frame.Get("delta.stop_reason").Str; value != "" {
				reason = probeReason(value)
			}
			result.Terminal = "missing"
		case string(types.RelayFormatOpenAI):
			if result.Terminal != "missing" {
				reason = result.Terminal
			}
			result.Terminal = "missing"
		case types.RelayFormatOpenAIResponses:
			switch frame.Get("type").Str {
			case "response.completed", "response.done", "response.incomplete":
				return
			}
			result.Terminal = "missing"
		}
	}
	if scanner.Err() != nil || reader.N <= 0 {
		result.Error = "stream_limit"
	}
}

func observeProbeFrame(frame gjson.Result, result *replay.Result) {
	var calls probeCalls
	calls.frame(frame, result)
	calls.finish(result)
}

func (calls *probeCalls) frame(frame gjson.Result, result *replay.Result) {
	if !frame.IsObject() {
		result.Error = "invalid_response"
		return
	}
	calls.observe(frame, result.Protocol)
	for _, path := range []string{"usage", "message.usage", "response.usage", "usageMetadata"} {
		usage := frame.Get(path)
		if usage.IsObject() {
			observeProbeUsage(usage, result)
		}
	}
	if frame.Get("error").IsObject() || frame.Get("response.error").IsObject() || frame.Get("type").Str == "error" {
		result.Terminal = "failed"
		return
	}
	switch result.Protocol {
	case types.RelayFormatOpenAIResponses:
		observeResponsesTerminal(frame, result)
	case types.RelayFormatClaude:
		if frame.Get("type").Str == "error" {
			result.Terminal = "failed"
			return
		}
		if frame.Get("type").Str == "message_stop" {
			result.Terminal = "completed"
		}
		if reason := frame.Get("stop_reason").Str; reason != "" && frame.Get("type").Str != "message_delta" {
			result.Terminal = probeReason(reason)
		}
	case types.RelayFormatGemini:
		if reason := frame.Get("candidates.0.finishReason").Str; reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
			result.Terminal = probeReason(reason)
		}
	default:
		if reason := frame.Get("choices.0.finish_reason").Str; reason != "" {
			result.Terminal = probeReason(reason)
		}
	}
}

func observeResponsesTerminal(frame gjson.Result, result *replay.Result) {
	status := strings.TrimPrefix(frame.Get("type").Str, "response.")
	switch status {
	case "response", "":
		status = frame.Get("status").Str
	case "completed", "done":
		if nested := frame.Get("response.status").Str; nested != "" {
			status = nested
		}
	}
	switch status {
	case "completed", "done":
		result.Terminal = "completed"
	case "incomplete":
		reason := firstProbeValue(frame, "response.incomplete_details.reason", "incomplete_details.reason")
		switch relaycommon.ClassifyIncompleteReason(reason) {
		case relaycommon.IncompleteReasonOutputLimit:
			result.Terminal = "limit"
		case relaycommon.IncompleteReasonPolicyFiltered:
			result.Terminal = "filtered"
		default:
			result.Terminal = "failed"
		}
	case "error", "failed":
		result.Terminal = "failed"
	case "cancelled", "canceled":
		result.Terminal = "cancelled"
	}
}

func probeReason(reason string) string {
	switch strings.ToLower(reason) {
	case "stop", "stop_sequence", "end_turn", "completed":
		return "completed"
	case "length", "max_tokens", "max_output_tokens":
		return "limit"
	case "content_filter", "safety", "refusal":
		return "filtered"
	case "tool_calls", "function_call", "tool_use":
		return "tool_call"
	}
	return "failed"
}

func firstProbeValue(frame gjson.Result, paths ...string) string {
	for _, path := range paths {
		if value := frame.Get(path).Str; value != "" {
			return value
		}
	}
	return ""
}

func probeContent(frame gjson.Result) bool {
	switch frame.Get("type").Str {
	case "ping", "message_start", "response.created", "response.in_progress", "response.queued":
		return false
	case "response.output_text.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta", "response.refusal.delta":
		return strings.TrimSpace(frame.Get("delta").Str) != ""
	}
	for _, path := range []string{"choices.0.delta.content", "choices.0.delta.reasoning_content", "choices.0.delta.refusal", "choices.0.message.content", "choices.0.message.refusal", "choices.0.text", "delta.text", "delta.thinking", "content_block.text", "content_block.thinking", "output_text"} {
		if strings.TrimSpace(frame.Get(path).Str) != "" {
			return true
		}
	}
	for _, path := range []string{"content", "candidates.0.content.parts", "choices.0.message.content", "choices.0.delta.content", "item.content"} {
		if probeOutputText(frame.Get(path)) {
			return true
		}
	}
	for _, path := range []string{"output", "response.output"} {
		for _, item := range frame.Get(path).Array() {
			if probeOutputText(item.Get("content")) {
				return true
			}
		}
	}
	return false
}

func probeOutputText(parts gjson.Result) bool {
	for _, part := range parts.Array() {
		if strings.TrimSpace(firstProbeValue(part, "text", "thinking", "refusal")) != "" {
			return true
		}
	}
	return false
}

func observeProbeUsage(usage gjson.Result, result *replay.Result) {
	result.UsagePresent = true
	count := func(target **int, paths ...string) {
		for _, path := range paths {
			field := usage.Get(path)
			if !field.Exists() || field.Type == gjson.Null {
				continue
			}
			number, err := strconv.ParseUint(field.Raw, 10, 31)
			if err != nil {
				result.Error = "invalid_usage"
				return
			}
			measured := int(number)
			*target = &measured
			return
		}
	}
	previousThoughts := result.ReasoningTokens
	count(&result.InputTokens, "prompt_tokens", "input_tokens", "promptTokenCount")
	count(&result.OutputTokens, "completion_tokens", "output_tokens", "candidatesTokenCount")
	count(&result.TotalTokens, "total_tokens", "totalTokenCount")
	count(&result.ReasoningTokens, "completion_tokens_details.reasoning_tokens", "output_tokens_details.reasoning_tokens", "thoughtsTokenCount")
	if result.Protocol == types.RelayFormatGemini && result.ReasoningTokens != nil {
		// Gemini reports cumulative thoughts separately from visible tokens.
		output := *result.ReasoningTokens
		if result.OutputTokens != nil {
			output += *result.OutputTokens
			if usage.Get("candidatesTokenCount").Type != gjson.Number && previousThoughts != nil {
				output -= *previousThoughts
			}
		}
		result.OutputTokens = &output
	}
	count(&result.CacheReadTokens, "prompt_tokens_details.cached_tokens", "input_tokens_details.cached_tokens", "cache_read_input_tokens", "cachedContentTokenCount", "prompt_cache_hit_tokens")
	count(&result.CacheWriteTokens, "cache_creation_input_tokens", "prompt_tokens_details.cache_write_tokens", "input_tokens_details.cache_write_tokens", "prompt_tokens_details.cached_creation_tokens", "input_tokens_details.cached_creation_tokens")
	result.CachePresent = result.CacheReadTokens != nil || result.CacheWriteTokens != nil
}
