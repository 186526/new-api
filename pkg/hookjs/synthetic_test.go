package hookjs

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A body of one protocol is never written as another: a client of the route
// would read a document its protocol does not define.
func TestSyntheticDocumentRefusesAnotherProtocol(t *testing.T) {
	for _, test := range []struct {
		name     string
		protocol SyntheticProtocol
		body     string
	}{
		{"chat read as claude", SyntheticClaude, `{"object":"chat.completion","choices":[]}`},
		{"claude read as chat", SyntheticOpenAIChat, `{"type":"message","role":"assistant","content":[],"stop_reason":"end_turn"}`},
		{"gemini read as responses", SyntheticOpenAIResponses, `{"candidates":[{"content":{"parts":[{"text":"hi"}]}}]}`},
		{"responses read as chat", SyntheticOpenAIChat, `{"object":"response","output":[]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := syntheticDocument(test.protocol, []byte(test.body))
			require.ErrorIs(t, err, ErrSyntheticBody)
		})
	}

	document, err := syntheticDocument(SyntheticOpenAIChat, []byte(`{"object":"chat.completion","choices":[]}`))
	require.NoError(t, err)
	assert.True(t, hasMember(document, "choices"))
}

// A Claude answer with several blocks streams each block under its own index,
// opened, fed and closed before the next one starts.
func TestClaudeStreamPairsEveryBlock(t *testing.T) {
	frames := claudeStream(map[string]any{
		"content": []any{
			map[string]any{"type": "text", "text": "first"},
			map[string]any{"type": "text", "text": "second"},
		},
	})
	var pairs []string
	for _, frame := range frames {
		line := frameData(t, frame)
		var event map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &event))
		kind, _ := event["type"].(string)
		if kind == "message_start" || kind == "message_delta" || kind == "message_stop" {
			continue
		}
		index, _ := event["index"].(float64)
		pairs = append(pairs, kind+":"+jsonNumberText(index))
		if kind == "content_block_start" && index == 0 {
			block, _ := event["content_block"].(map[string]any)
			assert.Equal(t, "text", block["type"])
			assert.Equal(t, "", block["text"])
		}
	}
	assert.Equal(t, []string{
		"content_block_start:0", "content_block_delta:0", "content_block_stop:0",
		"content_block_start:1", "content_block_delta:1", "content_block_stop:1",
	}, pairs)
}

func jsonNumberText(value float64) string {
	encoded, _ := json.Marshal(int(value))
	return string(encoded)
}

// frameData answers the data line of one server-sent event frame.
func frameData(t *testing.T, frame []byte) string {
	t.Helper()
	for _, line := range strings.Split(string(frame), "\n") {
		if data, found := strings.CutPrefix(line, "data: "); found {
			return data
		}
	}
	t.Fatalf("frame has no data line: %q", frame)
	return ""
}

func TestDecisionSyntheticShapes(t *testing.T) {
	require.JSONEq(t, `{"error":{"code":403,"message":"denied","status":"PERMISSION_DENIED"}}`, string(SyntheticErrorBody(SyntheticGeminiDecisions, 403, "denied")))
	ordered := []byte(`{"answers":[{"type":"predicate","probability":0.5}]}`)
	named := []byte(`{"answers":{"q":{"type":"noul","noul":0.5}}}`)
	for _, protocol := range []SyntheticProtocol{SyntheticOpenAIDecisions, SyntheticGeminiDecisions, SyntheticSystemOne} {
		valid, invalid := named, ordered
		if protocol == SyntheticOpenAIDecisions {
			valid, invalid = ordered, named
		}
		_, err := syntheticDocument(protocol, valid)
		require.NoError(t, err)
		_, err = syntheticDocument(protocol, invalid)
		require.ErrorIs(t, err, ErrSyntheticBody)
	}
	require.JSONEq(t, `{"detail":{"error_type":"hook_rejection","message":"denied"}}`, string(SyntheticErrorBody(SyntheticSystemOne, 403, "denied")))
}
