package relay

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/service/redaction"
	"github.com/186526/new-api/service/safeguard"
	"github.com/186526/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type reviewAcceptRecorder struct {
	gin.ResponseWriter
	accepted bool
}

func (recorder *reviewAcceptRecorder) AcceptUpstream() { recorder.accepted = true }

func TestClaudeReviewPreservesUpstreamAcceptance(t *testing.T) {
	ctx := safeguardContext(t)
	recorder := &reviewAcceptRecorder{ResponseWriter: ctx.Writer}
	ctx.Writer = recorder
	finish := (&ClaudeReview{}).BeginAttempt(ctx, &relaycommon.RelayInfo{})
	helper.MarkUpstreamAccepted(ctx)
	require.True(t, recorder.accepted)
	require.NoError(t, finish())
	require.Same(t, recorder, ctx.Writer)
}

func TestClaudeReviewEligibility(t *testing.T) {
	previous := safeguard_setting.Get()
	t.Cleanup(func() { safeguard_setting.Activate(previous) })
	policy := previous
	policy.Enabled = true
	safeguard_setting.Activate(policy)
	ctx := safeguardContext(t)
	req := &dto.ClaudeRequest{Safeguards: json.RawMessage(`[{"type":"dangerous_tool_use","classifier_context":{"v":1,"permission_mode":"auto","live_cwd":"/work","user_identity":"private","auto_mode":{"hard_deny":["publish"]}}}]`)}
	info := &relaycommon.RelayInfo{Request: req, TokenId: 7}
	require.Nil(t, PrepareClaudeReview(ctx, info))
	ctx.Set(middleware.ContextKeyHookSafeguardPolicy, middleware.HookSafeguardForce)
	require.NotNil(t, PrepareClaudeReview(ctx, info))
	ctx.Set(autoJudgeSwitchKey, true)
	ctx.Set(middleware.ContextKeyHookSafeguardPolicy, middleware.HookSafeguardSkip)
	require.Nil(t, PrepareClaudeReview(ctx, info))
	ctx.Set(middleware.ContextKeyHookSafeguardPolicy, "")
	review := PrepareClaudeReview(ctx, info)
	require.NotNil(t, review)
	require.Contains(t, review.guidance, "/work")
	require.Contains(t, review.guidance, "publish")
	require.NotContains(t, review.guidance, "private")
	info.IsChannelTest = true
	require.Nil(t, PrepareClaudeReview(ctx, info))
	info.IsChannelTest = false
	policy.Enabled = false
	safeguard_setting.Activate(policy)
	require.Nil(t, PrepareClaudeReview(ctx, info))
	policy.Enabled = true
	safeguard_setting.Activate(policy)
	for _, raw := range []string{"", "null", "[]", `[{"type":"unknown"}]`, `[{"type":"dangerous_tool_use","classifier_context":{"v":2}}]`} {
		req.Safeguards = json.RawMessage(raw)
		require.Nil(t, PrepareClaudeReview(ctx, info))
	}
}

func TestClaudeReviewAfterRedaction(t *testing.T) {
	previous := safeguard_setting.Get()
	t.Cleanup(func() { safeguard_setting.Activate(previous) })
	policy := previous
	policy.Enabled = true
	safeguard_setting.Activate(policy)
	ctx := safeguardContext(t)
	ctx.Set(autoJudgeSwitchKey, true)
	protection, err := redaction.Compile(redaction.DefaultConfig(), 10, true)
	require.NoError(t, err)
	session, err := protection.NewSession(nil)
	require.NoError(t, err)
	body := []byte(`{"messages":[{"role":"user","content":"test@example.invalid"}],"safeguards":[{"type":"dangerous_tool_use","classifier_context":{"v":1,"permission_mode":"auto","auto_mode":{"deny":["publish to test@example.invalid"]}}}]}`)
	rewritten, err := session.RewriteJSON(body, redaction.Claude)
	require.NoError(t, err)
	require.NotContains(t, string(rewritten), "safeguards")
	ctx.Request = ctx.Request.WithContext(session.ProtectedContext(ctx.Request.Context()))
	var request dto.ClaudeRequest
	require.NoError(t, json.Unmarshal(rewritten, &request))
	review := PrepareClaudeReview(ctx, &relaycommon.RelayInfo{Request: &request, TokenId: 7})
	require.NotNil(t, review)
	require.Contains(t, review.guidance, "publish to")
	require.NotContains(t, review.guidance, "test@example.invalid")
}

func TestClaudeReviewTimeout(t *testing.T) {
	ctx := safeguardContext(t)
	policy := safeguard_setting.Get()
	policy.Enabled = true
	policy.Backend = safeguard_setting.BackendSystemOne
	policy.SysoneModel = "jev-latest"
	policy.AutoTimeout = 1
	policy.AutoRatePerMin = 0
	policy.FallbackToLLM = false
	review := &ClaudeReview{request: &dto.ClaudeRequest{}, policy: policy}
	t.Cleanup(func() { safeguard.SetTransports(relaySafeguardChat, relaySafeguardSystemOne) })
	safeguard.SetTransports(nil, func(ctx context.Context, _ *gin.Context, _ safeguard_setting.Policy, _ []byte) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	calls := []dto.ToolCallRequest{{ID: "abc", Function: dto.FunctionRequest{Name: "Read", Arguments: "{}"}}}
	body := review.judge(ctx, &relaycommon.RelayInfo{TokenId: 7}, calls)
	require.JSONEq(t, string(emptyClaudeReview()), string(body))
	require.NoError(t, ctx.Request.Context().Err())
	stored, found := AutoVerdictOf(ctx)
	require.True(t, found)
	require.Equal(t, safeguard.StatusUnavailable, stored.Status)
}

func TestClaudeReviewUsesBilledDecision(t *testing.T) {
	upstream := newSafeguardTestUpstream(t, `{"answers":{"abc":{"choice":"not_flagged"}},"usage":{"input_tokens":12,"output_tokens":4}}`)
	setupSafeguardTestStack(t, upstream.server.URL)
	ctx := safeguardContext(t)
	policy := safeguard_setting.Get()
	policy.Enabled = true
	policy.SysoneModel = safeguardTestModel
	policy.SysoneGroup = safeguardTestGroup
	policy.Backend = safeguard_setting.BackendSystemOne
	policy.AutoRatePerMin = 0
	policy.FallbackToLLM = false
	review := &ClaudeReview{request: &dto.ClaudeRequest{}, policy: policy}
	calls := []dto.ToolCallRequest{{ID: "abc", Function: dto.FunctionRequest{Name: "Read", Arguments: `{"path":"notes"}`}}}
	body := review.judge(ctx, &relaycommon.RelayInfo{TokenId: safeguardTestTokenID}, calls)
	require.Equal(t, "not_flagged", gjson.GetBytes(body, "0.status.tool_uses.abc.outcome").String(), string(body))
	require.Equal(t, int32(1), upstream.hits.Load())
	require.Contains(t, gjson.GetBytes(<-upstream.bodies, "state").String(), "notes")
	var token model.Token
	require.NoError(t, model.DB.First(&token, safeguardTestTokenID).Error)
	require.Less(t, token.RemainQuota, safeguardTestQuota)
}
