package relay

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	reviewStart    = `{"type":"content_block_start","index":7,"content_block":{"type":"tool_use","id":"use_1","name":"Bash","input":{}}}`
	reviewStop     = `{"type":"content_block_stop","index":7}`
	reviewTerminal = `{"type":"message_delta","delta":{"stop_reason":"tool_use","future":true},"usage":{"output_tokens":11}}`
	reviewAnswer   = `[{"type":"dangerous_tool_use","status":{"type":"available","tool_uses":{"use_1":{"type":"evaluated","outcome":"flagged"}}}}]`
)

func TestClaudeReviewFramesJSON(t *testing.T) {
	var calls []dto.ToolCallRequest
	frames := claudeReviewFrames{judge: func(batch []dto.ToolCallRequest) json.RawMessage {
		calls = batch
		return json.RawMessage(reviewAnswer)
	}}
	message := `{"type":"message","unknown":{"val":9007199254740993},"content":[{"type":"text","text":"note"},{"type":"tool_use","id":"use_1","name":"Bash","input":{"n":9007199254740993}}],"safeguard_results":[{"fake":true}]}`
	body := frames.rewrite([]byte(message))
	require.Len(t, calls, 1)
	require.Equal(t, "use_1", calls[0].ID)
	require.Equal(t, "Bash", calls[0].Function.Name)
	require.Equal(t, `{"n":9007199254740993}`, calls[0].Function.Arguments)
	require.Equal(t, "9007199254740993", gjson.GetBytes(body, "unknown.val").Raw)
	require.JSONEq(t, reviewAnswer, gjson.GetBytes(body, "safeguard_results").Raw)
}

func TestClaudeReviewFramesStream(t *testing.T) {
	var batches [][]dto.ToolCallRequest
	frames := claudeReviewFrames{judge: func(batch []dto.ToolCallRequest) json.RawMessage {
		batches = append(batches, batch)
		return json.RawMessage(reviewAnswer)
	}}
	for _, frame := range []string{
		reviewStart,
		`{"type":"content_block_delta","index":7,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"p"}}`,
		`{"type":"content_block_start","index":8,"content_block":{"type":"tool_use","id":"use_2","name":"Read","input":{"file":"a"}}}`,
		`{"type":"content_block_stop","index":8}`,
		`{"type":"content_block_delta","index":7,"delta":{"type":"input_json_delta","partial_json":"wd\"}"}}`,
		reviewStop,
		`{"type":"message_delta","delta":{"stop_reason":null}}`,
	} {
		require.Equal(t, frame, string(frames.rewrite([]byte(frame))))
	}
	require.Empty(t, batches)
	body := frames.rewrite([]byte(reviewTerminal))
	require.JSONEq(t, reviewAnswer, gjson.GetBytes(body, "delta.safeguard_results").Raw)
	require.False(t, gjson.GetBytes(body, "safeguard_results").Exists())
	require.True(t, gjson.GetBytes(body, "delta.future").Bool())
	require.Equal(t, int64(11), gjson.GetBytes(body, "usage.output_tokens").Int())
	duplicate := frames.rewrite([]byte(`{"type":"message_delta","delta":{"stop_reason":"tool_use","safeguard_results":[{"fake":true}]}}`))
	require.False(t, gjson.GetBytes(duplicate, "delta.safeguard_results").Exists())
	require.Len(t, batches, 1)
	require.Len(t, batches[0], 2)
	require.Equal(t, "use_1", batches[0][0].ID)
	require.Equal(t, `{"command":"pwd"}`, batches[0][0].Function.Arguments)
	require.Equal(t, "use_2", batches[0][1].ID)
	require.Equal(t, `{"file":"a"}`, batches[0][1].Function.Arguments)
}

func TestClaudeReviewFramesEmptyPartial(t *testing.T) {
	frames := claudeReviewFrames{judge: func(calls []dto.ToolCallRequest) json.RawMessage {
		require.Equal(t, "{}", calls[0].Function.Arguments)
		return json.RawMessage(reviewAnswer)
	}}
	frames.rewrite([]byte(reviewStart))
	frames.rewrite([]byte(`{"type":"content_block_delta","index":7,"delta":{"type":"input_json_delta","partial_json":""}}`))
	frames.rewrite([]byte(reviewStop))
	body := frames.rewrite([]byte(reviewTerminal))
	require.JSONEq(t, reviewAnswer, gjson.GetBytes(body, "delta.safeguard_results").Raw)
}

func TestClaudeReviewFramesNoDecision(t *testing.T) {
	tool := `{"type":"tool_use","id":"use_1","name":"Bash","input":{}}`
	tooMany := make([]string, 33)
	for index := range tooMany {
		tooMany[index] = strings.Replace(tool, "use_1", fmt.Sprintf("call_%d", index), 1)
	}
	for label, content := range map[string]string{
		"no tools":      `{"type":"text","text":"hello"}`,
		"duplicate id":  tool + "," + tool,
		"missing id":    `{"type":"tool_use","name":"Read","input":{}}`,
		"missing input": `{"type":"tool_use","id":"a","name":"Read"}`,
		"invalid input": strings.Replace(tool, "{}", "[]", 1),
		"oversized":     strings.Replace(tool, "{}", `{"command":"`+strings.Repeat("x", 128<<10)+`"}`, 1),
		"too many":      strings.Join(tooMany, ","),
	} {
		t.Run(label, func(t *testing.T) {
			frames := claudeReviewFrames{}
			body := frames.rewrite([]byte(`{"type":"message","content":[` + content + `]}`))
			require.JSONEq(t, string(emptyClaudeReview()), gjson.GetBytes(body, "safeguard_results").Raw)
		})
	}
	for label, events := range map[string][]string{
		"unfinished":                 {reviewStart},
		"after stop":                 {reviewStart, reviewStop, `{"type":"content_block_delta","index":7,"delta":{"type":"input_json_delta","partial_json":"{}"}}`},
		"bad partial":                {reviewStart, `{"type":"content_block_delta","index":7,"delta":{"type":"input_json_delta","partial_json":"{"}}`, reviewStop},
		"duplicate index":            {reviewStart, reviewStart, reviewStop},
		"conflicting input":          {strings.Replace(reviewStart, "{}", `{"command":"pwd"}`, 1), `{"type":"content_block_delta","index":7,"delta":{"type":"input_json_delta","partial_json":"{}"}}`, reviewStop},
		"oversized partial":          {reviewStart, `{"type":"content_block_delta","index":7,"delta":{"type":"input_json_delta","partial_json":"` + strings.Repeat(" ", 128<<10) + `{}"}}`, reviewStop},
		"duplicate id across blocks": {reviewStart, reviewStop, strings.Replace(reviewStart, "7", "8", 1), strings.Replace(reviewStop, "7", "8", 1)},
	} {
		t.Run(label, func(t *testing.T) {
			frames := claudeReviewFrames{}
			for _, event := range events {
				frames.rewrite([]byte(event))
			}
			body := frames.rewrite([]byte(reviewTerminal))
			require.JSONEq(t, string(emptyClaudeReview()), gjson.GetBytes(body, "delta.safeguard_results").Raw)
		})
	}
}

func TestClaudeReviewFramesTrust(t *testing.T) {
	for _, input := range []string{
		`{"type":"message","content":[{"type":"tool_use","id":"use_1","name":"Bash","input":{}}],"safeguard_results":[{"fake":true}]}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use","safeguard_results":[{"fake":true}]}}`,
		`{"type":"message_start","message":{"safeguard_results":[{"fake":true}]}}`,
	} {
		trusted := claudeReviewFrames{trustUpstream: true}
		if gjson.Get(input, "type").String() == "message_delta" {
			trusted.rewrite([]byte(reviewStart))
			trusted.rewrite([]byte(reviewStop))
		}
		require.Equal(t, input, string(trusted.rewrite([]byte(input))))
		untrusted := claudeReviewFrames{judge: func([]dto.ToolCallRequest) json.RawMessage { return json.RawMessage(reviewAnswer) }}
		require.NotContains(t, string(untrusted.rewrite([]byte(input))), "fake")
	}
	frames := claudeReviewFrames{}
	errorFrame := `{"type":"error","error":{"message":"test"}}`
	require.Equal(t, errorFrame, string(frames.rewrite([]byte(errorFrame))))
}

func TestClaudeReviewFramesTruncatedTool(t *testing.T) {
	frames := claudeReviewFrames{}
	frames.rewrite([]byte(reviewStart))
	frames.rewrite([]byte(reviewStop))
	body := frames.rewrite([]byte(`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`))
	require.JSONEq(t, string(emptyClaudeReview()), gjson.GetBytes(body, "delta.safeguard_results").Raw)
	frames = claudeReviewFrames{}
	body = frames.rewrite([]byte(`{"type":"message","content":[{"type":"tool_use","id":"use_1","name":"Bash","input":{}}],"stop_reason":"max_tokens"}`))
	require.JSONEq(t, string(emptyClaudeReview()), gjson.GetBytes(body, "safeguard_results").Raw)
}
