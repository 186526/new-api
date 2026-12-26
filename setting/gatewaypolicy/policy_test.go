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
	for _, raw := range []string{`null`, `{"limits":[{"round":-1}]}`, `{"sample_percent":101}`, `{"unknown":true}`, `{"routes":[{"name":"auto","members":[{"model":"auto","context":2}]}]}`, `{"intent_model":"gpt"}`} {
		_, err := Parse(raw)
		require.Error(t, err, raw)
	}
}
