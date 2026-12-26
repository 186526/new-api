package upstreamhealth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSemanticBody(t *testing.T) {
	for _, test := range []struct{ raw, reason string }{
		{"<html><title>please wait</title>", "html"},
		{"{", "invalid_json"},
		{"{}", "empty"},
		{"", "empty"},
		{`{"choices":[{"message":{"role":"assistant","content":"  "},"finish_reason":"stop"}]}`, "empty"},
		{`{"choices":[{"message":{"content":"<html>test</html>"}}]}`, ""},
		{`{"choices":[{"message":{"tool_calls":[{"function":{"name":"f"}}]}}]}`, ""},
		{`{"choices":[{"message":{"refusal":"no"}}]}`, ""},
		{`{"choices":[{"finish_reason":"length"}]}`, ""},
		{`{"output":[{"type":"function_call","name":"f","arguments":"{}"}]}`, ""},
		{`{"object":"response","output":[],"text":{"format":{"type":"text"}},"reasoning":{"effort":"high"}}`, "empty"},
		{`{"output":[{"type":"message","content":[{"type":"output_text","text":"hi"}]}]}`, ""},
		{`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}`, ""},
		{`{"status":"incomplete","incomplete_details":{"reason":"server_error"}}`, "incomplete"},
		{`{"content":[{"type":"tool_use","name":"test"}]}`, ""},
		{`{"candidates":[{"finishReason":"SAFETY"}]}`, ""},
		{`{"promptFeedback":{"blockReason":"SAFETY"}}`, ""},
		{`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup"}}]}}]}`, ""},
		{`{"candidates":[{"content":{"parts":[{}]},"finishReason":"STOP"}]}`, "empty"},
	} {
		require.Equal(t, test.reason, CheckBody([]byte(test.raw)), test.raw)
	}
}

func TestHealthWindowThresholdsAndExpiry(t *testing.T) {
	start := time.Unix(1800000000, 0)
	for _, tc := range []struct {
		count, fail int
		want        float64
	}{{19, 10, 1}, {20, 1, 1}, {20, 2, 0.5}, {20, 6, 0.1}} {
		var lane history
		for i := 0; i < tc.count; i++ {
			sample := observation{At: start.UnixMicro(), Millis: 10}
			if i < tc.fail {
				sample.Reason = "empty"
			}
			lane.add(sample)
		}
		report := lane.summarize(start)
		require.Equal(t, tc.want, report.Multiplier)
		require.Equal(t, tc.fail, report.Failures)
		require.Zero(t, lane.summarize(start.Add(10*time.Minute)).Samples)
	}
}
func TestThreeSlowResponsesUsePriorBaseline(t *testing.T) {
	start := time.Unix(1800000000, 0)
	var lane history
	for i := range 23 {
		delay := int64(50)
		if i >= 20 {
			delay = 151
		}
		lane.add(observation{At: start.UnixMicro() + int64(i), Millis: delay})
	}
	report := lane.summarize(start.Add(time.Second))
	require.Equal(t, 0.5, report.Multiplier)
	require.EqualValues(t, 50, report.P90Millis)
	lane.add(observation{At: start.Add(time.Second).UnixMicro(), Millis: 150})
	require.Equal(t, 1.0, lane.summarize(start.Add(2*time.Second)).Multiplier)
}
