package oauth

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProviderProfileAccessPolicy(t *testing.T) {
	policy, err := parseAccessPolicy(`{"conditions":[{"field":" profile.verified ","op":"eq","value":true}],"groups":[{"logic":" OR ","conditions":[{"field":"level","op":"gte","value":3},{"field":"teams","op":"contains","value":"staff"}]}]}`)
	require.NoError(t, err)
	for _, test := range []struct {
		profile string
		allowed bool
	}{
		{`{"profile":{"verified":true},"level":3}`, true},
		{`{"profile":{"verified":true},"teams":["staff"]}`, true},
		{`{"profile":{"verified":false},"teams":["staff"]}`, false},
		{`{"profile":{"verified":true},"level":2}`, false},
		{`{}`, false},
	} {
		allowed, failure := evaluateAccessPolicy(test.profile, policy)
		require.Equal(t, test.allowed, allowed)
		require.Equal(t, !allowed, failure != nil)
	}
}

func TestInvalidAccessPolicy(t *testing.T) {
	for _, raw := range []string{`{`, `{}`, `{"groups":[{}]}`, `{"logic":"xor"}`, `{"conditions":[{"field":"role","op":"in","value":"admin"}]}`, `{"conditions":[{"field":"role","op":"unknown"}]}`} {
		_, err := parseAccessPolicy(raw)
		require.Error(t, err)
	}
}
