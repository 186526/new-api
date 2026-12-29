package dubias

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDubiasFinalAnswers(t *testing.T) {
	for protocol, body := range map[string]string{
		"chat": `{"choices":[{"finish_reason":"stop","message":{"reasoning_content":"111","content":" 2 3 ","tool_calls":[{"function":{"arguments":"444"}}]}}]}`,
		"responses": `{"status":"completed","output":[
			{"type":"reasoning","summary":"111"},
			{"type":"function_call","arguments":"444"},
			{"type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"999"}]},
			{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"2 "},{"type":"output_text","text":"3"}]}
		]}`,
		"messages": `{"stop_reason":"end_turn","content":[
			{"type":"thinking","thinking":"111"},{"type":"tool_use","input":{"text":"444"}},
			{"type":"text","text":"2 "},{"type":"text","text":"3"}
		]}`,
		"gemini": `{"candidates":[{"finishReason":"STOP","content":{"parts":[
			{"thought":true,"text":"111"},{"functionCall":{"args":{"text":"444"}}},{"text":"2 3"}
		]}}]}`,
	} {
		t.Run(protocol, func(t *testing.T) {
			require.Equal(t, "2 3", Answer(protocol, []byte(body)))
			require.Empty(t, Answer(protocol, []byte(body[:len(body)-1])))
		})
	}
}

func TestDubiasRejectsIncompleteAnswers(t *testing.T) {
	for protocol, body := range map[string]string{
		"chat":      `{"choices":[{"finish_reason":"length","message":{"content":"2 3"}}]}`,
		"responses": `{"status":"incomplete","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"2 3"}]}]}`,
		"messages":  `{"stop_reason":"max_tokens","content":[{"type":"text","text":"2 3"}]}`,
		"gemini":    `{"candidates":[{"finishReason":"MAX_TOKENS","content":{"parts":[{"text":"2 3"}]}}]}`,
	} {
		t.Run(protocol, func(t *testing.T) {
			require.Empty(t, Answer(protocol, []byte(body)))
		})
	}
}

func TestDubiasAnswerByteLimit(t *testing.T) {
	message := func(text string) string {
		raw := fmt.Sprintf(`{"stop_reason":"stop_sequence","content":[{"type":"text","text":%q}]}`, text)
		return Answer("messages", []byte(raw))
	}
	text := strings.Repeat("42", 8<<10)
	require.Equal(t, text, message(text))
	require.Empty(t, message(text+"1"))
}
