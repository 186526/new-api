package common

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInspectLongDeltaPreservesUsage(t *testing.T) {
	long := strings.Repeat("字", 1<<16)
	for _, frame := range []string{
		`{"type":"response.output_text.delta","delta":"%"}`,
		`{"delta":"%","type":"message_delta","usage":{"output_tokens":4}}`,
		`{"type":"message_delta","delta":"%","usage":{"output_tokens":0}}`,
		`{"type":"message_delta","delta":"%\"","usage":{"output_tokens":1}}`,
		`{"type":"message_delta","delta":"%","usage":{"output_tokens":1}}`,
		`{"type":"message_delta","delta":"%\"usage\":true"}`,
		`{"type":"message_delta","usage":{"output_tokens":4},"delta":"%"}`,
		`{"type":"message_start","message":{"usage":{"input_tokens":1}},"delta":"%"}`,
		`{"type":"message_delta","delta":{"text":"%"},"usage":{"output_tokens":2}}`,
	} {
		short := strings.Replace(frame, "%", "a", 1)
		require.Equal(t, InspectStreamFrame(short), InspectStreamFrame(strings.Replace(frame, "%", long, 1)), frame)
	}
}
