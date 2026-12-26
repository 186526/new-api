package middleware

import (
	"testing"

	"github.com/QuantumNous/new-api/pkg/hookjs"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestGatewayHookFreezesSessionWithoutScripts(t *testing.T) {
	const body = `{"model":"chat","messages":[]}`
	for _, session := range []string{"", "original"} {
		ctx := hookTestContext(t, body)
		ctx.Set("id", 7)
		ctx.Set("token_id", 42)
		ctx.Request.Header.Set("X-Session-Id", session)
		expected := service.GatewaySession(ctx, []byte(body))
		GatewayHook()(ctx)
		require.False(t, hookjs.HasScripts())

		child := ctx.Copy()
		child.Request.Header.Set("X-Session-Id", "replacement")
		child.Set("gateway_scoped_session", "replacement")
		info := &relaycommon.RelayInfo{}
		service.BindSessionUsage(child, info)
		if session == "" {
			require.Nil(t, info.SessionAttribution)
			continue
		}
		require.NotEmpty(t, expected)
		require.NotNil(t, info.SessionAttribution)
		require.Equal(t, expected, info.SessionAttribution.Key)
	}
}
