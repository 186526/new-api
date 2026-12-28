package gatewaypolicy

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestRollingRules(t *testing.T) {
	_, err := Parse(`{"rolling":[{"user_id":7,"window":"1h","quota":10},{"group":"default","window":"30d","quota":4}]}`)
	require.NoError(t, err)
	for _, rule := range []string{
		`{"group":"","window":"24h","quota":4}`,
		`{"token_id":1,"window":"1d","quota":4}`,
		`{"user_id":2,"token_id":1,"window":"7d","quota":4}`,
		`{"token_id":1,"window":"24h","quota":0}`,
	} {
		_, err := Parse(`{"rolling":[` + rule + `]}`)
		require.Error(t, err)
	}
}
