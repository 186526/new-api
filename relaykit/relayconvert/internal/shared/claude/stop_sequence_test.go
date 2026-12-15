package claude

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveStopSequenceStripsASequenceTheUpstreamLeftIn(t *testing.T) {
	resolved := ResolveStopSequence("stop", []string{"###END"}, "the answer###END")

	assert.True(t, resolved.Applied)
	assert.Equal(t, "stop_sequence", resolved.StopReason)
	require.NotNil(t, resolved.StopSequence)
	assert.Equal(t, "###END", *resolved.StopSequence)
	assert.Equal(t, "the answer", resolved.Text)
}

func TestResolveStopSequenceNamesTheOnlyRequestedSequence(t *testing.T) {
	resolved := ResolveStopSequence("stop", []string{"\n\nHuman:"}, "the answer")

	assert.True(t, resolved.Applied)
	assert.Equal(t, "stop_sequence", resolved.StopReason)
	require.NotNil(t, resolved.StopSequence)
	assert.Equal(t, "\n\nHuman:", *resolved.StopSequence)
	assert.Equal(t, "the answer", resolved.Text)
}

func TestResolveStopSequenceNamesNothingWhenSeveralWereRequested(t *testing.T) {
	resolved := ResolveStopSequence("stop", []string{"###END", "\n\nHuman:"}, "the answer")

	assert.True(t, resolved.Applied)
	assert.Equal(t, "stop_sequence", resolved.StopReason)
	assert.Nil(t, resolved.StopSequence)
	assert.Equal(t, "the answer", resolved.Text)
}

func TestResolveStopSequenceLeavesEveryOtherEndingAlone(t *testing.T) {
	tests := []struct {
		name         string
		finishReason string
		requested    []string
	}{
		{name: "no sequences requested", finishReason: "stop", requested: nil},
		{name: "truncated at the token budget", finishReason: "length", requested: []string{"###END"}},
		{name: "answered with a tool call", finishReason: "tool_calls", requested: []string{"###END"}},
		{name: "filtered", finishReason: "content_filter", requested: []string{"###END"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved := ResolveStopSequence(tt.finishReason, tt.requested, "the answer")

			assert.False(t, resolved.Applied)
			assert.Empty(t, resolved.StopReason)
			assert.Nil(t, resolved.StopSequence)
		})
	}
}

func TestResolveStopSequencePrefersTheLongestTrailingMatch(t *testing.T) {
	resolved := ResolveStopSequence("stop", []string{"END", "###END"}, "the answer###END")

	require.NotNil(t, resolved.StopSequence)
	assert.Equal(t, "###END", *resolved.StopSequence)
	assert.Equal(t, "the answer", resolved.Text)
}

func TestResolveStopSequenceWithoutTextNeverClaimsAMeasuredMatch(t *testing.T) {
	resolved := ResolveStopSequenceWithoutText("stop", []string{"###END"})

	assert.True(t, resolved.Applied)
	assert.Equal(t, "stop_sequence", resolved.StopReason)
	require.NotNil(t, resolved.StopSequence)
	assert.Equal(t, "###END", *resolved.StopSequence)
	assert.Empty(t, resolved.Text)
}
