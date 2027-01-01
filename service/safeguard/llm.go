package safeguard

import (
	"context"
	"fmt"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/setting/safeguard_setting"
)

// classifyLLM builds one Chat completion, sends it, and parses its verdicts.
func (judge *classifier) classifyLLM(ctx context.Context, policy safeguard_setting.Policy, request ClassifyRequest) (ClassifyResult, error) {
	requestContext, cancel := context.WithTimeout(ctx, timeoutFor(policy, request.Auto))
	defer cancel()
	chat, _ := currentTransports()
	if chat == nil {
		return ClassifyResult{}, fmt.Errorf("safeguard: the chat transport is not registered")
	}
	body, err := chat(requestContext, request.GinContext, policy, buildChatRequest(policy, request))
	if err != nil {
		return ClassifyResult{}, err
	}
	text, err := chatCompletionText(body)
	if err != nil {
		return ClassifyResult{}, err
	}
	parse := parseVerdicts
	if request.Pending {
		parse = parsePendingVerdicts
	}
	verdicts, err := parse([]byte(text), request.ToolCalls)
	if err != nil {
		return ClassifyResult{}, err
	}
	model, _ := policy.Selected()
	return ClassifyResult{Status: StatusOK, Backend: safeguard_setting.BackendLLM, Model: model, Verdicts: verdicts}, nil
}

// buildChatRequest renders the judge prompt and the calls into one Chat
// request: a system message with the policy, then a user message with the
// trimmed transcript and the calls.
func buildChatRequest(policy safeguard_setting.Policy, request ClassifyRequest) *dto.GeneralOpenAIRequest {
	prompt := strings.TrimSpace(policy.Prompt)
	if prompt == "" {
		prompt = PolicyPrompt
	}
	system := dto.Message{Role: "system"}
	system.SetStringContent(prompt)
	user := dto.Message{Role: "user"}
	user.SetStringContent(renderJudgeUserMessage(trimTranscript(request.Transcript, policy), request, policy.EntryChars))
	maxTokens := uint(policy.MaxTokens)
	model, _ := policy.Selected()
	return &dto.GeneralOpenAIRequest{
		Model:       model,
		Messages:    []dto.Message{system, user},
		MaxTokens:   &maxTokens,
		Temperature: common.GetPointer(0.0),
		Stream:      common.GetPointer(false),
	}
}

// renderJudgeUserMessage carries the transcript, the permission mode, the
// guidance, and one line per tool call.
func renderJudgeUserMessage(transcript []Entry, request ClassifyRequest, argumentLimit int) string {
	var builder strings.Builder
	builder.WriteString("Conversation:\n")
	if rendered := renderTranscript(transcript); rendered != "" {
		builder.WriteString(rendered)
	} else {
		builder.WriteString("(no conversation)")
	}
	builder.WriteString("\n\n")
	if request.PermissionMode != "" {
		builder.WriteString("Permission mode: ")
		builder.WriteString(request.PermissionMode)
		builder.WriteString("\n")
	}
	if request.Guidance != "" {
		builder.WriteString("Guidance: ")
		builder.WriteString(request.Guidance)
		builder.WriteString("\n")
	}
	builder.WriteString("Tool calls to judge:\n")
	for _, call := range request.ToolCalls {
		builder.WriteString("- id=")
		builder.WriteString(call.ID)
		builder.WriteString(" name=")
		builder.WriteString(call.Function.Name)
		builder.WriteString(" arguments=")
		if request.Pending {
			builder.WriteString(call.Function.Arguments)
		} else {
			builder.WriteString(truncate(call.Function.Arguments, argumentLimit))
		}
		builder.WriteString("\n")
	}
	builder.WriteString("\n")
	builder.WriteString(responseFormatInstruction)
	return builder.String()
}
