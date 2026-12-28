package oaichat

import (
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

// Fail emits a terminal Responses error using the same event allocator as the
// rest of the stream, so callers never have to append a JSON HTTP error to an
// already-started SSE response.
func (s *ChatToResponsesStreamState) Fail(code string, message string, param string) []ChatToResponsesStreamEvent {
	if s == nil || s.finalized {
		return nil
	}
	code = strings.TrimSpace(code)
	if code == "" {
		code = "server_error"
	}
	message = strings.TrimSpace(message)
	if message == "" {
		message = "upstream response stream failed"
	}
	s.status = "failed"
	events := s.ensureCreated()
	events = append(events, s.doneDeltaEvents()...)
	s.finalized = true
	events = append(events, s.event("error", dto.ResponsesStreamResponse{
		Code:    code,
		Message: message,
		Param:   param,
	}))
	response := s.finalResponse()
	response.Error = map[string]any{
		"code":    code,
		"message": message,
	}
	events = append(events, s.event("response.failed", dto.ResponsesStreamResponse{
		Response: response,
	}))
	return events
}

func FinalizeChatCompletionsStreamToResponses(state *ChatToResponsesStreamState) []ChatToResponsesStreamEvent {
	if state == nil || state.finalized {
		return nil
	}
	events := state.doneDeltaEvents()
	state.finalized = true
	resp := state.finalResponse()
	eventType := responsesEventCompleted
	if state.status == "incomplete" {
		eventType = responsesEventIncomplete
	}
	events = append(events, state.event(eventType, dto.ResponsesStreamResponse{
		Type:     eventType,
		Response: resp,
	}))
	return events
}

func (s *ChatToResponsesStreamState) doneDeltaEvents() []ChatToResponsesStreamEvent {
	events := make([]ChatToResponsesStreamEvent, 0)
	status := s.outputStatus()
	if s.textStarted && !s.textDone {
		s.textDone = true
		textDone := dto.ResponsesStreamResponse{
			Type:         "response.output_text.done",
			OutputIndex:  intPtr(s.textOutputIndex),
			ContentIndex: intPtr(0),
			ItemID:       s.messageID(),
		}
		if s.EmitSequenceNumber {
			textDone.Text = kitutil.GetPointer(s.text.String())
		}
		events = append(events, s.event("response.output_text.done", textDone))
		closedMessage := s.messageOutput(status)
		events = append(events, s.event(responsesEventOutputItemDone, dto.ResponsesStreamResponse{
			Type:        responsesEventOutputItemDone,
			OutputIndex: intPtr(s.textOutputIndex),
			Item:        closedMessage,
		}))
		s.closedMessages = append(s.closedMessages, *closedMessage)
	}
	if s.reasoningStarted && !s.reasoningDone {
		s.reasoningDone = true
		reasoningDone := dto.ResponsesStreamResponse{
			Type:         responsesEventReasoningSummaryDone,
			OutputIndex:  intPtr(s.reasoningIndex),
			SummaryIndex: intPtr(0),
			ItemID:       s.reasoningID(),
			Part: &dto.ResponsesReasoningSummaryPart{
				Type: "summary_text",
				Text: s.reasoning.String(),
			},
		}
		if s.EmitSequenceNumber {
			reasoningDone.Text = kitutil.GetPointer(s.reasoning.String())
			reasoningDone.Part = nil
		}
		events = append(events, s.event(responsesEventReasoningSummaryDone, reasoningDone))
		events = append(events, s.event(responsesEventReasoningSummaryPartDone, dto.ResponsesStreamResponse{
			Type:         responsesEventReasoningSummaryPartDone,
			OutputIndex:  intPtr(s.reasoningIndex),
			SummaryIndex: intPtr(0),
			ItemID:       s.reasoningID(),
			Part: &dto.ResponsesReasoningSummaryPart{
				Type: "summary_text",
				Text: s.reasoning.String(),
			},
		}))
		closedReasoning := s.reasoningOutput(status)
		events = append(events, s.event(responsesEventOutputItemDone, dto.ResponsesStreamResponse{
			Type:        responsesEventOutputItemDone,
			OutputIndex: intPtr(s.reasoningIndex),
			Item:        closedReasoning,
		}))
		s.closedReasonings = append(s.closedReasonings, *closedReasoning)
	}
	for _, tool := range s.sortedTools() {
		if tool.Done {
			continue
		}
		tool.Done = true
		if !tool.Announced {
			if tool.Name == "" {
				continue
			}
			events = append(events, s.announceTool(tool))
			if !tool.Custom && tool.Arguments.Len() > 0 {
				events = append(events, s.event(responsesEventFunctionArgsDelta, dto.ResponsesStreamResponse{
					Type:        responsesEventFunctionArgsDelta,
					OutputIndex: intPtr(tool.OutputIndex),
					ItemID:      tool.ItemID,
					Delta:       tool.Arguments.String(),
				}))
			}
		}
		if tool.Custom {
			input := customToolInputFromArguments(tool.Arguments.String())
			if input != "" {
				events = append(events, s.event(responsesEventCustomToolInputDelta, dto.ResponsesStreamResponse{
					Type:        responsesEventCustomToolInputDelta,
					OutputIndex: intPtr(tool.OutputIndex),
					ItemID:      tool.ItemID,
					Delta:       input,
				}))
			}
			events = append(events, s.event(responsesEventCustomToolInputDone, dto.ResponsesStreamResponse{
				Type:        responsesEventCustomToolInputDone,
				OutputIndex: intPtr(tool.OutputIndex),
				ItemID:      tool.ItemID,
				Input:       kitutil.GetPointer(input),
			}))
		} else {
			argumentsDone := dto.ResponsesStreamResponse{
				Type:        responsesEventFunctionArgsDone,
				OutputIndex: intPtr(tool.OutputIndex),
				ItemID:      tool.ItemID,
			}
			if s.EmitSequenceNumber {
				argumentsDone.Arguments = kitutil.GetPointer(tool.Arguments.String())
				_, argumentsDone.Name = s.Tools.ResponsesToolName(tool.Name)
			}
			events = append(events, s.event(responsesEventFunctionArgsDone, argumentsDone))
		}
		events = append(events, s.event(responsesEventOutputItemDone, dto.ResponsesStreamResponse{
			Type:        responsesEventOutputItemDone,
			OutputIndex: intPtr(tool.OutputIndex),
			Item:        s.toolOutput(tool, status),
		}))
	}
	for _, ref := range s.outputOrder {
		if ref.Kind != "hosted" {
			continue
		}
		tool := s.hostedByID[ref.HostedID]
		if tool == nil || tool.Done {
			continue
		}
		if s.status != "failed" {
			s.status = "incomplete"
		}
		tool.Done = true
		tool.Output.Status = "incomplete"
		if s.status == "failed" {
			tool.Output.Status = "failed"
			errorValue, err := kitutil.Marshal("provider stream failed before hosted-tool result")
			if err == nil && tool.Output.Type == "mcp_call" {
				tool.Output.ItemError = errorValue
				tool.Output.Output = nil
			}
			if eventType := hostedTerminalEvent(tool.Output.Type, true); eventType != "" {
				events = append(events, s.event(eventType, dto.ResponsesStreamResponse{
					OutputIndex: intPtr(tool.OutputIndex),
					ItemID:      tool.Output.ID,
				}))
			}
		}
		events = append(events, s.event(responsesEventOutputItemDone, dto.ResponsesStreamResponse{
			OutputIndex: intPtr(tool.OutputIndex),
			ItemID:      tool.Output.ID,
			Item:        cloneHostedOutput(&tool.Output),
		}))
	}
	return events
}

func (s *ChatToResponsesStreamState) applyFinishReason(finishReason string) {
	if status, details := ResponsesStatusFromChatFinishReason(finishReason); status != "" {
		s.status = status
		s.incompleteDetails = details
	}
}

func (s *ChatToResponsesStreamState) finalResponse() *dto.OpenAIResponsesResponse {
	output := make([]dto.ResponsesOutput, 0, len(s.outputOrder))
	status := s.outputStatus()
	for _, ref := range s.outputOrder {
		switch ref.Kind {
		case "message":
			if ref.Segment < len(s.closedMessages) {
				closed := s.closedMessages[ref.Segment]
				closed.Status = status
				output = append(output, closed)
				continue
			}
			output = append(output, *s.messageOutput(status))
		case "reasoning":
			if ref.Segment < len(s.closedReasonings) {
				closed := s.closedReasonings[ref.Segment]
				closed.Status = status
				output = append(output, closed)
				continue
			}
			output = append(output, *s.reasoningOutput(status))
		case "tool":
			if tool := s.toolsByIndex[ref.ToolIndex]; tool != nil {
				output = append(output, *s.toolOutput(tool, status))
			}
		case "hosted":
			if tool := s.hostedByID[ref.HostedID]; tool != nil {
				output = append(output, *cloneHostedOutput(&tool.Output))
			}
		}
	}
	return &dto.OpenAIResponsesResponse{
		ID:                s.ID,
		Object:            "response",
		CreatedAt:         dto.IntValue(s.Created),
		Status:            []byte(fmt.Sprintf("%q", s.status)),
		IncompleteDetails: s.incompleteDetails,
		Model:             s.Model,
		Output:            output,
		Usage:             s.Usage,
	}
}
