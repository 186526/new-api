package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/QuantumNous/new-api/setting/user_hook"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func publishUserHookForTest(t *testing.T) {
	t.Helper()
	previous := user_hook.Get()
	t.Cleanup(func() { user_hook.Publish(previous) })
	enabled := previous
	enabled.Enabled = true
	enabled.AllowModelRewrite = true
	user_hook.Publish(enabled)
}

func TestUserPolicyCannotSkipTheSafeguardClassifier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c := hookTestContext(t, `{"model":"m"}`)

	applyPolicyOverride(c, hookScope{user: true}, &hookjs.PolicyOverride{Safeguard: HookSafeguardSkip})
	assert.Empty(t, HookSafeguardOverride(c))

	applyPolicyOverride(c, hookScope{user: true}, &hookjs.PolicyOverride{Safeguard: HookSafeguardForce})
	assert.Equal(t, HookSafeguardForce, HookSafeguardOverride(c))

	admin := hookTestContext(t, `{"model":"m"}`)
	applyPolicyOverride(admin, hookScope{}, &hookjs.PolicyOverride{Safeguard: HookSafeguardSkip})
	assert.Equal(t, HookSafeguardSkip, HookSafeguardOverride(admin))
}

func TestUserPreferModelStaysInsideTheTokensLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	publishUserHookForTest(t)

	c := hookTestContext(t, `{"model":"m"}`)
	c.Set(string(constant.ContextKeyTokenModelLimitEnabled), true)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"allowed-model": true})

	applyHookRewrite(c, hookScope{user: true}, []byte(`{"model":"m"}`), hookjs.RequestHookResult{PreferModel: "denied-model"}, capabilitiesFor(hookScope{user: true}))
	assert.NotEqual(t, "denied-model", requestModel(c))
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	body, err := storage.Bytes()
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"m"}`, string(body))

	applyHookRewrite(c, hookScope{user: true}, []byte(`{"model":"m"}`), hookjs.RequestHookResult{PreferModel: "allowed-model"}, capabilitiesFor(hookScope{user: true}))
	assert.Equal(t, "allowed-model", requestModel(c))
}

// A rewrite the gateway refuses answers the request instead of continuing with
// the model the request named.
func TestRefusedModelRewriteAnswersTheRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	publishUserHookForTest(t)

	c := hookTestContext(t, `{"model":"m"}`)
	c.Set(string(constant.ContextKeyTokenModelLimitEnabled), true)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"allowed-model": true})

	body := applyModelRewrite(c, hookScope{user: true}, []byte(`{"model":"m"}`), "denied-model", capabilitiesFor(hookScope{user: true}))
	assert.JSONEq(t, `{"model":"m"}`, string(body))
	message, rejected := hookRewriteMessageOf(c)
	require.True(t, rejected)
	assert.NotEmpty(t, message)

	rejection := rewriteRejection(c)
	require.NotNil(t, rejection)
	assert.Equal(t, http.StatusForbidden, rejection.status)
	assert.Equal(t, message, rejection.message)
	assert.True(t, c.GetBool(hookRejectionKey))
}

// A user's synthetic answer is only written after the administrator's rules ran:
// a global rejection still wins, and a user rejection ends the chain untouched.
func TestGlobalRejectOutranksAUserRespond(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previous := user_hook.Get()
	t.Cleanup(func() { user_hook.Publish(previous) })
	enabled := previous
	enabled.Enabled = true
	enabled.AllowRespond = false
	user_hook.Publish(enabled)

	c := hookTestContext(t, `{"model":"m"}`)
	rejection, synthetic := runRequestChain(c, []hookScope{{scope: hookjs.Scope{Level: hookjs.ScopeGlobal}, user: true}})
	assert.Nil(t, rejection)
	assert.Nil(t, synthetic)
}

// A global rewrite of the request drops the user's synthetic answer: the
// rewritten request is the one that has to travel upstream.
func TestGlobalRewriteDropsAUserRespond(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c := hookTestContext(t, `{"answer":"user"}`)
	answer := func(hookjs.RequestHookInput) (hookjs.RequestHookResult, bool) {
		return hookjs.RequestHookResult{Action: hookjs.RequestActionRespond, Body: json.RawMessage(`{"answer":"user"}`)}, true
	}
	rewrite := func(hookjs.RequestHookInput) (hookjs.RequestHookResult, bool) {
		return hookjs.RequestHookResult{Action: hookjs.RequestActionRewrite, Body: json.RawMessage(`{"answer":"admin"}`)}, true
	}

	rejection, synthetic := runRequestChain(c, []hookScope{
		{scope: hookjs.Scope{Level: hookjs.ScopeUser}, user: true, run: answer},
		{scope: hookjs.Scope{Level: hookjs.ScopeGlobal}, run: rewrite},
	})
	assert.Nil(t, rejection)
	assert.Nil(t, synthetic)
	storage, stored := common.GetBodyStorage(c)
	require.NoError(t, stored)
	body, err := storage.Bytes()
	require.NoError(t, err)
	assert.JSONEq(t, `{"answer":"admin"}`, string(body))
}

// A Responses WebSocket frame arrives as a POST without an upgrade header, so
// the frame marker decides that the Hook may not answer it.
func TestResponsesWSFrameRefusesToBeAnswered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c := hookTestContext(t, `{"model":"m"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	assert.True(t, respondAllowedOnTransport(c))

	MarkResponsesWSFrame(c)
	assert.False(t, respondAllowedOnTransport(c))
	assert.True(t, UpstreamHookIsWebSocket(c))
}
