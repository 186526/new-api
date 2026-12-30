//go:build hookjs_wasi

package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRetryHookCanOnlyStopAllowedAttempts(t *testing.T) {
	raw := `{"fields":[{"key":"rate","mode":"retry","script":"retry.on().where(ctx=>ctx.status===429).addHook(()=>({action:'skip'}))"}],"lifecycle":{"retry":{"hook_script_key":"rate"}}}`
	sources, err := hookjs.ParseScripts(raw)
	require.NoError(t, err)
	require.NoError(t, hookjs.LoadSetting(raw, sources))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(nil)) })
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	failure := types.NewOpenAIError(errors.New("limited"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests)
	require.Equal(t, "attempt_budget_exhausted", DecideRelayRetry(ctx, failure, 0).Reason)
	_, called := ctx.Get(hookjs.LifecycleLogKey)
	require.False(t, called)
	require.Equal(t, PolicyDecision{Action: "stop", Reason: "hook_retry_stopped", Source: "hook"}, DecideRelayRetry(ctx, failure, 1))
}
