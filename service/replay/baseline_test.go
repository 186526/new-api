package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/stretchr/testify/require"
)

func TestGatewayReplaySyntheticMatrix(t *testing.T) {
	for upstream := range toolStreams {
		for client := range toolStreams {
			t.Run(upstream+"_to_"+client, func(t *testing.T) {
				report, err := syntheticStream(t.Context(), upstream, client, &convmeta.Options{})
				require.NoError(t, err)
				require.NotEmpty(t, report.Events)
				require.True(t, report.ToolCall, report.Events)
				require.NotEqual(t, "missing", report.Terminal, report.Events)
				require.NotNil(t, report.Usage)
				wire, err := json.Marshal(report)
				require.NoError(t, err)
				require.NotContains(t, string(wire), "call_test")
				require.NotContains(t, string(wire), "arguments\":")
			})
		}
	}
}

type projectedHost struct{ replayTestHost }

func (projectedHost) Project(_ context.Context, result *Result, body json.RawMessage) {
	estimate := len(body)
	result.ProjectedQuota = &estimate
}
func (projectedHost) Options(context.Context, int) *convmeta.Options {
	return &convmeta.Options{Claude: convmeta.ClaudeOptions{DefaultMaxTokens: func(string) int { return 67 }}}
}

func TestGatewayReplayPreviousBinary(t *testing.T) {
	path := os.Getenv("REPLAY_TEST_BINARY")
	if path == "" {
		t.Skip("set REPLAY_TEST_BINARY to the built replay-baseline executable")
	}
	require.True(t, trustedCommand(path))
	t.Setenv("GATEWAY_REPLAY_BASELINE", path)
	host := projectedHost{}
	snap := replayFixture()
	snap.Input = json.RawMessage(`{"messages":[{"role":"user","content":"private"}],"stream":true}`)
	result := compare(t.Context(), host, snap, snap.Attempts[0])
	require.NotNil(t, result.Version)
	require.Empty(t, result.Error)
	require.True(t, *result.Changed)
	require.False(t, *result.Version.Changed, result.Version.Differences)
	require.Equal(t, result.Stream, result.Version.Stream)
	require.Zero(t, *result.Version.QuotaDelta)
	require.Equal(t, result.ProjectedQuota, result.Version.ProjectedQuota)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := newBaselineInput(snap, result, nil).execute(ctx, path)
	require.Error(t, err)
}

func TestGatewayReplayBaselineContract(t *testing.T) {
	snap := replayFixture()
	stored, err := prepare(snap)
	require.NoError(t, err)
	input := newBaselineInput(stored, Result{Model: stored.Model, Protocol: "claude"}, nil)
	wire, err := json.Marshal(input)
	require.NoError(t, err)
	for _, private := range []string{snap.ID, snap.Session, "private", "Converted", "Outbound"} {
		require.NotContains(t, string(wire), private)
	}
	var output bytes.Buffer
	require.NoError(t, RunBaseline(t.Context(), bytes.NewReader(wire), &output))
	var previous baselineOutput
	require.NoError(t, json.Unmarshal(output.Bytes(), &previous))
	require.NoError(t, previous.validate("claude"))
	require.Error(t, previous.validate("gemini"))
	require.NotContains(t, output.String(), "call_test")
	previous.Stream.Events = []string{strings.Repeat("a", 97)}
	require.Error(t, previous.validate("claude"))
	require.Error(t, RunBaseline(t.Context(), strings.NewReader(strings.Repeat(" ", baselineLimit+1)), &output))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	buffer := baselineBuffer{cancel: cancel}
	_, err = buffer.Write(make([]byte, baselineLimit+1))
	require.Error(t, err)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
}

func TestGatewayReplayUnconfiguredAndInvalid(t *testing.T) {
	t.Setenv("GATEWAY_REPLAY_BASELINE", "")
	snap := replayFixture()
	host := projectedHost{}
	current := compare(t.Context(), host, snap, snap.Attempts[0])
	require.Nil(t, current.Version)
	require.Empty(t, current.Error)
	require.NotNil(t, current.Stream)
	for _, bad := range []string{"./replay-baseline", "/bin/sh", "/"} {
		t.Setenv("GATEWAY_REPLAY_BASELINE", bad)
		result := compare(t.Context(), host, snap, snap.Attempts[0])
		require.Equal(t, "baseline_unavailable", result.Error)
		require.Nil(t, result.Version.Changed)
		require.Equal(t, current.ChangedFields, result.ChangedFields)
	}
}

func TestGatewayReplayVersionDiff(t *testing.T) {
	oldPrice, currentPrice := 10, 7
	version := VersionComparison{Status: 200, ProjectedQuota: &oldPrice, ChangedFields: []string{"messages"},
		Stream: &StreamReport{Events: []string{"delta"}, Terminal: "missing"}}
	version.compare(Result{Status: 200, Diagnostics: []string{"tool_loss"}, ProjectedQuota: &currentPrice,
		Stream: &StreamReport{Events: []string{"delta.tool_calls", "finish_reason"}, Terminal: "tool_calls", ToolCall: true, Diagnostics: []string{"stream_loss"}, Usage: &StreamUsage{Input: 12}}})
	require.True(t, *version.Changed)
	require.Equal(t, -3, *version.QuotaDelta)
	require.ElementsMatch(t, []string{"request", "diagnostics", "projected_quota", "stream.events", "stream.terminal", "stream.tool_call", "stream.diagnostics", "stream.usage"}, version.Differences)
}
