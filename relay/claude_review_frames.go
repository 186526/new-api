package relay

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
)

const (
	maxClaudeReviewTools = 32
	maxClaudeReviewBytes = 128 << 10
)

// The client correlates decisions by the IDs in the final Messages response.
// Upstream IDs and argument chunks may differ before conversion.
type claudeReviewFrames struct {
	judge         func([]dto.ToolCallRequest) json.RawMessage
	trustUpstream bool
	tools         []*claudeReviewTool
	size          int
	invalid       bool
	finished      bool
}

type claudeReviewTool struct {
	index   int
	id      string
	name    string
	input   string
	partial strings.Builder
	closed  bool
}

type claudeReviewBlock struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

type reviewObject map[string]json.RawMessage

func (frames *claudeReviewFrames) rewrite(data []byte) []byte {
	var frame reviewObject
	if json.Unmarshal(data, &frame) != nil || frame == nil {
		frames.invalid = true
		return data
	}
	var kind string
	if json.Unmarshal(frame["type"], &kind) != nil || kind == "error" || frame["error"] != nil && string(frame["error"]) != "null" {
		frames.invalid = true
		return data
	}
	changed := frames.removeUpstreamResult(frame)
	switch kind {
	case "message":
		if !frames.finished && frame["safeguard_results"] == nil {
			frames.collectMessage(frame["content"])
			var reason string
			if frame["stop_reason"] != nil && json.Unmarshal(frame["stop_reason"], &reason) != nil {
				frames.invalid = true
			}
			frame["safeguard_results"] = frames.finish(reason)
			changed = true
		}
		frames.finished = true
	case "message_start":
		changed = frames.rewriteNested(frame, "message") || changed
	case "message_delta":
		changed = frames.rewriteNested(frame, "delta") || changed
	case "content_block_start", "content_block_delta", "content_block_stop":
		if !frames.finished && !frames.invalid {
			frames.collectEvent(kind, frame)
		}
	}
	if !changed {
		return data
	}
	patched, err := json.Marshal(frame)
	if err != nil {
		return data
	}
	return patched
}

func (frames *claudeReviewFrames) removeUpstreamResult(object reviewObject) bool {
	if object["safeguard_results"] == nil || frames.trustUpstream {
		return false
	}
	delete(object, "safeguard_results")
	return true
}

func (frames *claudeReviewFrames) rewriteNested(frame reviewObject, field string) bool {
	var object reviewObject
	if json.Unmarshal(frame[field], &object) != nil || object == nil {
		frames.invalid = true
		return false
	}
	changed := frames.removeUpstreamResult(object)
	var reason string
	if field == "delta" && !frames.finished && json.Unmarshal(object["stop_reason"], &reason) == nil && reason != "" {
		// Claude Code reads the result from delta itself, not the SSE envelope.
		if frame["safeguard_results"] == nil && object["safeguard_results"] == nil {
			object["safeguard_results"] = frames.finish(reason)
			changed = true
		}
		frames.finished = true
	}
	if !changed {
		return false
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return false
	}
	frame[field] = raw
	return true
}

func (frames *claudeReviewFrames) collectMessage(content json.RawMessage) {
	var blocks []claudeReviewBlock
	if json.Unmarshal(content, &blocks) != nil || len(frames.tools) > 0 {
		frames.invalid = true
		return
	}
	for index, block := range blocks {
		if block.Type == "tool_use" {
			frames.start(index, block, true)
			if frames.invalid {
				return
			}
		}
	}
}

func (frames *claudeReviewFrames) collectEvent(kind string, frame reviewObject) {
	var index *int
	if json.Unmarshal(frame["index"], &index) != nil || index == nil || *index < 0 {
		frames.invalid = true
		return
	}
	if kind == "content_block_start" {
		var block claudeReviewBlock
		if json.Unmarshal(frame["content_block"], &block) != nil {
			frames.invalid = true
			return
		}
		if block.Type == "tool_use" {
			frames.start(*index, block, false)
		}
		return
	}
	for _, tool := range frames.tools {
		if tool.index != *index {
			continue
		}
		switch {
		case tool.closed:
			frames.invalid = true
		case kind == "content_block_stop":
			tool.closed = true
		default:
			frames.appendPartial(tool, frame["delta"])
		}
		return
	}
}

func (frames *claudeReviewFrames) start(index int, block claudeReviewBlock, closed bool) {
	frames.size += len(block.ID) + len(block.Name) + len(block.Input)
	if frames.size > maxClaudeReviewBytes || len(frames.tools) >= maxClaudeReviewTools ||
		block.ID == "" || block.ID != strings.TrimSpace(block.ID) || strings.TrimSpace(block.Name) == "" {
		frames.invalid = true
		return
	}
	for _, other := range frames.tools {
		if other.index == index || other.id == block.ID {
			frames.invalid = true
			return
		}
	}
	frames.tools = append(frames.tools, &claudeReviewTool{
		index: index, id: block.ID, name: block.Name, input: string(block.Input), closed: closed,
	})
}

func (frames *claudeReviewFrames) appendPartial(tool *claudeReviewTool, raw json.RawMessage) {
	var delta struct {
		Type    string  `json:"type"`
		Partial *string `json:"partial_json"`
	}
	if json.Unmarshal(raw, &delta) != nil || delta.Type != "input_json_delta" || delta.Partial == nil {
		frames.invalid = true
		return
	}
	if *delta.Partial == "" {
		return
	}
	// An empty object is a placeholder for the streamed input. A second
	// representation with actual parameters would be ambiguous.
	if tool.input != "" {
		var initial reviewObject
		if json.Unmarshal([]byte(tool.input), &initial) != nil || initial == nil || len(initial) > 0 {
			frames.invalid = true
			return
		}
		tool.input = ""
	}
	frames.size += len(*delta.Partial)
	if frames.size > maxClaudeReviewBytes {
		frames.invalid = true
		return
	}
	tool.partial.WriteString(*delta.Partial)
}

func (frames *claudeReviewFrames) finish(reason string) json.RawMessage {
	if frames.invalid || len(frames.tools) == 0 || reason != "" && reason != "tool_use" {
		return emptyClaudeReview()
	}
	calls := make([]dto.ToolCallRequest, 0, len(frames.tools))
	for _, tool := range frames.tools {
		input := tool.input
		if input == "" {
			input = tool.partial.String()
		}
		raw := bytes.TrimSpace([]byte(input))
		if !tool.closed || len(raw) == 0 || raw[0] != '{' || !json.Valid(raw) {
			return emptyClaudeReview()
		}
		calls = append(calls, dto.ToolCallRequest{
			ID: tool.id, Type: "function", Function: dto.FunctionRequest{Name: tool.name, Arguments: input},
		})
	}
	result := frames.judge(calls)
	if !json.Valid(result) {
		return emptyClaudeReview()
	}
	return result
}
