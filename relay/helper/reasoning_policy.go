package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/pkg/hookjs"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/reasoning"
	"github.com/186526/new-api/service"
	hostreasoning "github.com/186526/new-api/setting/reasoning"
	"github.com/186526/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type reasoningPolicy struct {
	info     *relaycommon.RelayInfo
	model    string
	explicit reasoning.Intent
	native   hostreasoning.AutoEffortDecision
}

type reasoningSummary struct {
	EstimatedTokens int `json:"estimatedTokens"`
	MessageCount    int `json:"messageCount"`
	ToolCount       int `json:"toolCount"`
	ImageCount      int `json:"imageCount"`
}

type reasoningInput struct {
	Model              string                         `json:"model"`
	MappedModel        string                         `json:"mappedModel"`
	ChannelID          int                            `json:"channelId"`
	Group              string                         `json:"group"`
	Effort             reasoning.Effort               `json:"effort"`
	ExplicitlyDisabled bool                           `json:"explicitlyDisabled"`
	Session            *reasoningSession              `json:"session,omitempty"`
	Config             *hostreasoning.AutoEffortRules `json:"config"`
	Summary            reasoningSummary               `json:"summary"`
	DefaultDecision    struct {
		Effort  reasoning.Effort `json:"effort"`
		Applied bool             `json:"applied"`
		Reason  string           `json:"reason"`
	} `json:"defaultDecision"`
}

type reasoningSession struct {
	Usage *types.SessionUsage `json:"usage"`
}

func (policy reasoningPolicy) input(ctx *gin.Context) reasoningInput {
	info := policy.info
	effort := reasoning.EffectiveEffort(policy.explicit)
	input := reasoningInput{
		Model: info.OriginModelName, MappedModel: policy.model,
		ChannelID: info.GetChannelID(), Group: info.UsingGroup,
		Effort: effort, ExplicitlyDisabled: effort == reasoning.EffortNone,
		Config: info.AutoReasoning.Rules, Summary: reasoningRequestSummary(info),
	}
	input.DefaultDecision.Effort = policy.native.EffectiveEffort
	input.DefaultDecision.Applied = policy.native.Applied
	input.DefaultDecision.Reason = policy.native.Reason
	if usage := service.ReadSessionUsage(ctx); usage != nil {
		input.Session = &reasoningSession{Usage: usage}
	}
	return input
}

func reasoningRequestSummary(info *relaycommon.RelayInfo) reasoningSummary {
	summary := reasoningSummary{ImageCount: relaycommon.RequestImageCount(info.RelayFormat, info.Request)}
	switch request := info.Request.(type) {
	case *dto.GeneralOpenAIRequest:
		summary.MessageCount, summary.ToolCount = len(request.Messages), len(request.Tools)
	case *dto.ClaudeRequest:
		summary.MessageCount, summary.ToolCount = len(request.Messages), len(request.GetTools())
	case *dto.OpenAIResponsesRequest:
		input := gjson.ParseBytes(request.Input)
		if input.Type == gjson.String {
			summary.MessageCount = 1
		} else {
			summary.MessageCount = int(input.Get("#").Int())
		}
		summary.ToolCount = relaycommon.ToolDeclarationCount(gjson.ParseBytes(request.Tools))
	case *dto.GeminiChatRequest:
		summary.MessageCount = len(request.Contents)
		summary.ToolCount = relaycommon.ToolDeclarationCount(gjson.ParseBytes(request.Tools))
	}
	summary.EstimatedTokens = info.AutoReasoning.Scale
	if info.AutoReasoning.Rules.Metric() != "estimated_tokens" {
		summary.EstimatedTokens, _ = EstimateAutoReasoningScale("estimated_tokens", info)
	}
	return summary
}

type reasoningAction struct {
	Action string           `json:"action"`
	Effort reasoning.Effort `json:"effort,omitempty"`
}

func (decision *reasoningAction) decode(raw json.RawMessage) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(decision); err != nil {
		return err
	}
	switch decision.Action {
	case "apply":
		if hostreasoning.ValidAutoEffort(decision.Effort) {
			return nil
		}
	case "skip", "default", "reject":
		if decision.Effort == "" {
			return nil
		}
	}
	return errors.New("invalid reasoning decision")
}

func (policy reasoningPolicy) decide(ctx *gin.Context) (hostreasoning.AutoEffortDecision, error) {
	var decision reasoningAction
	var call context.Context = context.Background()
	if ctx != nil {
		call = ctx
	}
	apply, err := hookjs.Decide(call, "reasoning", policy.input(ctx), decision.decode)
	if err != nil || (apply && decision.Action == "reject") {
		return policy.native, errors.New(i18n.T(ctx, i18n.MsgGatewayRequestRejected))
	}
	if !apply || decision.Action == "default" {
		return policy.native, nil
	}
	if decision.Action == "skip" {
		policy.native.Applied = false
		policy.native.Reason = "hook_skip"
		policy.native.EffectiveEffort = reasoning.EffectiveEffort(policy.explicit)
		policy.native.Intent = policy.explicit
		return policy.native, nil
	}
	return policy.info.AutoReasoning.Rules.ResolveGoal(policy.explicit, policy.native.Scale, decision.Effort), nil
}

// PreviewReasoning applies the real explicit-disable and conflict rules to a
// simulated request without loading a channel or invoking a provider.
func PreviewReasoning(input, raw json.RawMessage) (any, error) {
	var result reasoningAction
	if err := result.decode(raw); err != nil {
		return nil, err
	}
	if result.Action != "apply" {
		return raw, nil
	}
	config := gjson.GetBytes(input, "config").Raw
	if config == "" {
		config = "{}"
	}
	rules, err := hostreasoning.ParseAutoEffortOption(config)
	if err != nil {
		return nil, err
	}
	explicit := reasoning.Intent{Effort: reasoning.Effort(gjson.GetBytes(input, "effort").String())}
	if gjson.GetBytes(input, "explicitlyDisabled").Bool() {
		explicit = reasoning.Intent{Mode: reasoning.ModeDisabled}
	}
	final := rules.ResolveGoal(explicit, int(gjson.GetBytes(input, "summary.estimatedTokens").Int()), result.Effort)
	return gin.H{"effort": final.EffectiveEffort, "applied": final.Applied, "reason": final.Reason}, nil
}
