package gatewaypolicy

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestGatewayPolicyValidation(t *testing.T) {
	raw, err := json.Marshal(Defaults())
	require.NoError(t, err)
	policy, err := Parse(string(raw))
	require.NoError(t, err)
	require.True(t, policy.Enabled)
	_, err = Parse(`{"intent_model":"gpt-6-luna"}`)
	require.NoError(t, err)
	for _, raw := range []string{`null`, `{"limits":[{"round":-1}]}`, `{"sample_percent":101}`, `{"unknown":true}`, `{"routes":[{"name":"auto","members":[{"model":"auto","context":2}]}]}`, `{"intent_model":"bad model"}`} {
		_, err := Parse(raw)
		require.Error(t, err, raw)
	}
}

func TestReplayCapturePolicy(t *testing.T) {
	for raw, want := range map[string]bool{
		"{}": true,
		`{"enabled":false,"replay_capture":true}`: false,
		`{"replay":false,"replay_capture":true}`:  false,
		`{"replay":false}`:                        false,
		`{"replay":true,"replay_capture":false}`:  false,
		`{"replay_capture":true}`:                 true,
	} {
		policy, err := Parse(raw)
		require.NoError(t, err)
		require.Equal(t, want, policy.CaptureEnabled(), raw)
	}
	encoded, err := json.Marshal(Defaults())
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "replay_capture")
}
