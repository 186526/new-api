package relay

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/middleware"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/redaction"
	"github.com/186526/new-api/service/safeguard"
	"github.com/186526/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
)

const claudeReviewActive = "claude_pending_review_active"

// An empty set grants no permissions. Claude Code matches each action by ID.
func emptyClaudeReview() json.RawMessage {
	return json.RawMessage(`[{"type":"dangerous_tool_use","status":{"type":"available","tool_uses":{}}}]`)
}

type ClaudeReview struct {
	policy         safeguard_setting.Policy
	request        *dto.ClaudeRequest
	permissionMode string
	guidance       string
}

// Only expose the parts of the client's context needed to judge tool scope.
type claudeReviewContext struct {
	Version   int             `json:"v,omitempty"`
	Mode      string          `json:"permission_mode,omitempty"`
	Directory string          `json:"live_cwd,omitempty"`
	Trusted   json.RawMessage `json:"trusted_directories,omitempty"`
	AutoMode  json.RawMessage `json:"auto_mode,omitempty"`
	Refused   json.RawMessage `json:"refused_calls,omitempty"`
}

func PrepareClaudeReview(c *gin.Context, info *relaycommon.RelayInfo) *ClaudeReview {
	request, ok := info.Request.(*dto.ClaudeRequest)
	if !ok || info.IsPlayground || info.IsChannelTest || info.TokenId <= 0 {
		return nil
	}
	raw := request.Safeguards
	if len(raw) == 0 {
		raw = redaction.ClaudeSafeguards(c.Request.Context())
	}
	if len(raw) == 0 {
		return nil
	}
	policy := safeguard_setting.Get()
	override := middleware.HookSafeguardOverride(c)
	if !policy.Enabled || override == middleware.HookSafeguardSkip || (!c.GetBool(autoJudgeSwitchKey) && override != middleware.HookSafeguardForce) {
		return nil
	}
	var safeguards []struct {
		Type    string              `json:"type"`
		Context claudeReviewContext `json:"classifier_context"`
	}
	if json.Unmarshal(raw, &safeguards) != nil || len(safeguards) != 1 || safeguards[0].Type != "dangerous_tool_use" {
		return nil
	}
	check := safeguards[0].Context
	if check.Version > 1 || check.Version < 0 || (check.Mode != "" && check.Mode != "auto" && check.Mode != "plan") {
		return nil
	}
	guidance, err := json.Marshal(check)
	if err != nil || len(guidance) > 32<<10 {
		return nil
	}
	return &ClaudeReview{policy: policy, request: request, permissionMode: check.Mode, guidance: string(guidance)}
}

func nativeClaudeReview(info *relaycommon.RelayInfo) bool {
	native, _ := nativeRelayFormatForRequest(info)
	model := strings.ToLower(info.UpstreamModelName)
	return native == types.RelayFormatClaude && (strings.HasPrefix(model, "claude-") ||
		strings.HasPrefix(model, "anthropic.claude-") || strings.Contains(model, ".anthropic.claude-"))
}

// Wrap the client side of conversion, plugin editing and redaction. Only the
// final IDs and arguments seen by the client may receive a verdict.
func (review *ClaudeReview) BeginAttempt(c *gin.Context, info *relaycommon.RelayInfo) func() error {
	frames := claudeReviewFrames{judge: func(calls []dto.ToolCallRequest) json.RawMessage {
		return review.judge(c, info, calls)
	}}
	writer := newClaudeReviewWriter(c.Writer, func(body []byte) []byte {
		frames.trustUpstream = len(review.request.Safeguards) > 0 && nativeClaudeReview(info)
		return frames.rewrite(body)
	})
	c.Writer = writer
	c.Set(claudeReviewActive, true)
	return func() error {
		c.Set(claudeReviewActive, false)
		c.Writer = writer.ResponseWriter
		return writer.finish()
	}
}

func (review *ClaudeReview) judge(c *gin.Context, info *relaycommon.RelayInfo, calls []dto.ToolCallRequest) json.RawMessage {
	if len(calls) == 0 || !allowAutoJudge(info, review.policy) {
		return emptyClaudeReview()
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), autoJudgeTimeout(review.policy))
	defer cancel()
	request := safeguard.ClassifyRequest{
		ToolCalls: calls, Transcript: TranscriptFromRequest(review.request, review.policy.TranscriptChars),
		PermissionMode: review.permissionMode, Guidance: review.guidance, Pending: true, Auto: true, GinContext: c,
	}
	result, err := safeguard.ClassifyWithPolicy(ctx, review.policy, request)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	storeAutoVerdict(c, review.policy, result, err)
	if err != nil || result.Status != safeguard.StatusOK || len(result.Verdicts) != len(calls) {
		return emptyClaudeReview()
	}
	return encodeClaudeReview(result.Verdicts, calls)
}

func encodeClaudeReview(verdicts []safeguard.Verdict, calls []dto.ToolCallRequest) json.RawMessage {
	type evaluation struct {
		Type        string `json:"type"`
		Outcome     string `json:"outcome"`
		Explanation string `json:"explanation,omitempty"`
	}
	evaluated := make(map[string]evaluation, len(calls))
	for index, verdict := range verdicts {
		if verdict.ID != calls[index].ID || verdict.ID == "" {
			return emptyClaudeReview()
		}
		answer := evaluation{Type: "evaluated", Outcome: "not_flagged"}
		if verdict.Flagged {
			answer.Outcome = "flagged"
			answer.Explanation = trimChars(verdict.Explanation, 512)
		}
		evaluated[verdict.ID] = answer
	}
	body, err := common.Marshal([]map[string]any{{
		"type": "dangerous_tool_use", "status": map[string]any{"type": "available", "tool_uses": evaluated},
	}})
	if err != nil {
		return emptyClaudeReview()
	}
	return body
}
