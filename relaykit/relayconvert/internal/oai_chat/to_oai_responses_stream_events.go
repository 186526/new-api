package oaichat

import (
	"fmt"

	"github.com/186526/new-api/relaykit/dto"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

func (s *ChatToResponsesStreamState) appendTextDelta(delta string) []ChatToResponsesStreamEvent {
	events := s.startText()
	s.text.WriteString(delta)
	s.usageText.WriteString(delta)
	events = append(events, s.event(responsesEventOutputTextDelta, dto.ResponsesStreamResponse{
		Type:         responsesEventOutputTextDelta,
		OutputIndex:  intPtr(s.textOutputIndex),
		ContentIndex: intPtr(0),
		Delta:        delta,
		ItemID:       s.messageID(),
	}))
	return events
}

func (s *ChatToResponsesStreamState) startText() []ChatToResponsesStreamEvent {
	if s.textDone {
		s.textSegment++
		s.textStarted = false
		s.textDone = false
		s.text.Reset()
		s.annotations = nil
	}
	if !s.textStarted {
		s.textStarted = true
		s.textOutputIndex = s.nextIndex(chatToResponsesOutputRef{Kind: "message", Segment: s.textSegment})
		return []ChatToResponsesStreamEvent{s.event(responsesEventOutputItemAdded, dto.ResponsesStreamResponse{
			Type:        responsesEventOutputItemAdded,
			OutputIndex: intPtr(s.textOutputIndex),
			Item: &dto.ResponsesOutput{
				Type:    responsesOutputTypeMessage,
				ID:      s.messageID(),
				Status:  "in_progress",
				Role:    "assistant",
				Content: []dto.ResponsesOutputContent{},
			},
		})}
	}
	return nil
}

func (s *ChatToResponsesStreamState) appendAnnotationDelta(raw []byte) ([]ChatToResponsesStreamEvent, error) {
	annotations, err := chatAnnotationsToResponses(raw)
	if err != nil {
		return nil, err
	}
	events := s.startText()
	for _, annotation := range annotations {
		annotationJSON, err := kitutil.Marshal(annotation)
		if err != nil {
			return nil, fmt.Errorf("marshal Responses annotation: %w", err)
		}
		annotationIndex := len(s.annotations)
		s.annotations = append(s.annotations, annotation)
		events = append(events, s.event(responsesEventOutputTextAnnotationAdded, dto.ResponsesStreamResponse{
			Type:            responsesEventOutputTextAnnotationAdded,
			OutputIndex:     intPtr(s.textOutputIndex),
			ContentIndex:    intPtr(0),
			AnnotationIndex: intPtr(annotationIndex),
			Annotation:      annotationJSON,
			ItemID:          s.messageID(),
		}))
	}
	return events, nil
}

func (s *ChatToResponsesStreamState) appendReasoningDelta(delta string) []ChatToResponsesStreamEvent {
	events := make([]ChatToResponsesStreamEvent, 0, 3)
	if s.reasoningDone {
		s.reasoningSegment++
		s.reasoningStarted = false
		s.reasoningDone = false
		s.reasoning.Reset()
	}
	if !s.reasoningStarted {
		s.reasoningStarted = true
		s.reasoningIndex = s.nextIndex(chatToResponsesOutputRef{Kind: "reasoning", Segment: s.reasoningSegment})
		events = append(events, s.event(responsesEventOutputItemAdded, dto.ResponsesStreamResponse{
			Type:        responsesEventOutputItemAdded,
			OutputIndex: intPtr(s.reasoningIndex),
			Item: &dto.ResponsesOutput{
				Type:    responsesOutputTypeReasoning,
				ID:      s.reasoningID(),
				Status:  "in_progress",
				Summary: []dto.ResponsesReasoningSummaryPart{},
			},
		}))
		events = append(events, s.event(responsesEventReasoningSummaryPartAdded, dto.ResponsesStreamResponse{
			Type:         responsesEventReasoningSummaryPartAdded,
			OutputIndex:  intPtr(s.reasoningIndex),
			SummaryIndex: intPtr(0),
			ItemID:       s.reasoningID(),
			Part:         &dto.ResponsesReasoningSummaryPart{Type: "summary_text"},
		}))
	}
	s.reasoning.WriteString(delta)
	s.usageText.WriteString(delta)
	events = append(events, s.event(responsesEventReasoningSummaryDelta, dto.ResponsesStreamResponse{
		Type:         responsesEventReasoningSummaryDelta,
		OutputIndex:  intPtr(s.reasoningIndex),
		SummaryIndex: intPtr(0),
		Delta:        delta,
		ItemID:       s.reasoningID(),
	}))
	return events
}

func (s *ChatToResponsesStreamState) outputStatus() string {
	if s.status == "incomplete" || s.status == "failed" {
		return "incomplete"
	}
	return "completed"
}

func (s *ChatToResponsesStreamState) messageID() string {
	return fmt.Sprintf("%s_msg_%d", s.ID, s.textSegment)
}

func (s *ChatToResponsesStreamState) reasoningID() string {
	return fmt.Sprintf("%s_reasoning_%d", s.ID, s.reasoningSegment)
}

func (s *ChatToResponsesStreamState) messageOutput(status string) *dto.ResponsesOutput {
	annotations := s.annotations
	if annotations == nil {
		annotations = []any{}
	}
	return &dto.ResponsesOutput{
		Type:   responsesOutputTypeMessage,
		ID:     s.messageID(),
		Status: status,
		Role:   "assistant",
		Content: []dto.ResponsesOutputContent{
			{
				Type:        "output_text",
				Text:        s.text.String(),
				Annotations: annotations,
			},
		},
	}
}

func (s *ChatToResponsesStreamState) reasoningOutput(status string) *dto.ResponsesOutput {
	return &dto.ResponsesOutput{
		Type:   responsesOutputTypeReasoning,
		ID:     s.reasoningID(),
		Status: status,
		Summary: []dto.ResponsesReasoningSummaryPart{
			{
				Type: "summary_text",
				Text: s.reasoning.String(),
			},
		},
	}
}

func (s *ChatToResponsesStreamState) event(eventType string, payload dto.ResponsesStreamResponse) ChatToResponsesStreamEvent {
	if s.EmitSequenceNumber {
		sequenceNumber := s.nextSequenceNumber
		s.nextSequenceNumber++
		payload.SequenceNumber = &sequenceNumber
	}
	return responsesStreamEvent(eventType, payload)
}
