package oaichat

import (
	"strings"
	"time"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/convmeta"
)

type ChatToResponsesStreamEvent struct {
	Type    string
	Payload dto.ResponsesStreamResponse
}

type ChatToResponsesStreamState struct {
	ID      string
	Model   string
	Created int64
	Usage   *dto.Usage

	// EmitSequenceNumber enables the required sequence_number field for current
	// Responses API SSE consumers while preserving the legacy relaykit default.
	EmitSequenceNumber bool
	// Tools marks the Chat function calls that encode Responses custom tools;
	// they are streamed back as custom_tool_call items.
	Tools *convmeta.ResponsesToolState

	status             string
	incompleteDetails  *dto.IncompleteDetails
	sentCreated        bool
	textOutputIndex    int
	textStarted        bool
	textDone           bool
	reasoningIndex     int
	reasoningStarted   bool
	reasoningDone      bool
	finalized          bool
	nextSequenceNumber int
	nextOutputIndex    int
	toolsByIndex       map[int]*chatToResponsesStreamTool
	hostedByID         map[string]*chatToResponsesHostedTool
	outputOrder        []chatToResponsesOutputRef
	text               strings.Builder
	annotations        []any
	reasoning          strings.Builder
	// usageText collects every text, reasoning, and tool argument delta sent
	// to the client. It is the missing-usage estimate and tells whether any
	// output reached the client.
	usageText strings.Builder
	// A mid-stream finish_reason closes the message and reasoning items. Deltas that
	// arrive afterwards open a fresh item (next segment ordinal) instead of touching the
	// closed one; the closed items are snapshotted so the final response keeps them.
	textSegment      int
	reasoningSegment int
	closedMessages   []dto.ResponsesOutput
	closedReasonings []dto.ResponsesOutput
}

type chatToResponsesStreamTool struct {
	ChatIndex   int
	OutputIndex int
	ItemID      string
	CallID      string
	Name        string
	Arguments   strings.Builder
	// Announced records that output_item.added was sent. Custom reports that
	// the call restores a Responses custom tool; it is fixed at announcement.
	Announced bool
	Custom    bool
	Done      bool
}

type chatToResponsesOutputRef struct {
	Kind      string
	Segment   int
	ToolIndex int
	HostedID  string
}

func NewChatToResponsesStreamState(id string, model string) *ChatToResponsesStreamState {
	return &ChatToResponsesStreamState{
		ID:              id,
		Model:           model,
		Created:         time.Now().Unix(),
		Usage:           &dto.Usage{},
		status:          "completed",
		textOutputIndex: -1,
		reasoningIndex:  -1,
		toolsByIndex:    make(map[int]*chatToResponsesStreamTool),
		hostedByID:      make(map[string]*chatToResponsesHostedTool),
	}
}

func (s *ChatToResponsesStreamState) StreamUsage() *dto.Usage {
	if s == nil {
		return nil
	}
	return s.Usage
}

func (s *ChatToResponsesStreamState) SetStreamUsage(usage *dto.Usage) {
	if s != nil && usage != nil {
		s.Usage = UsageFromChatUsage(usage)
	}
}

func ChatCompletionsStreamChunkToResponsesEvents(chunk *dto.ChatCompletionsStreamResponse, state *ChatToResponsesStreamState) ([]ChatToResponsesStreamEvent, error) {
	if chunk == nil || state == nil {
		return nil, nil
	}
	if state.ID == "" {
		state.ID = chunk.Id
	}
	if state.Model == "" {
		state.Model = chunk.Model
	}
	if state.Created == 0 {
		state.Created = chunk.Created
	}
	if chunk.Usage != nil {
		state.Usage = UsageFromChatUsage(chunk.Usage)
	}

	events := state.ensureCreated()
	for _, choice := range chunk.Choices {
		if choice.Delta.GetReasoningContent() != "" {
			events = append(events, state.appendReasoningDelta(choice.Delta.GetReasoningContent())...)
		}
		if choice.Delta.GetContentString() != "" {
			events = append(events, state.appendTextDelta(choice.Delta.GetContentString())...)
		}
		if len(choice.Delta.Annotations) > 0 {
			annotationEvents, err := state.appendAnnotationDelta(choice.Delta.Annotations)
			if err != nil {
				return nil, err
			}
			events = append(events, annotationEvents...)
		}
		for _, toolCall := range choice.Delta.ToolCalls {
			toolEvents, err := state.appendToolCallDelta(toolCall)
			if err != nil {
				return nil, err
			}
			events = append(events, toolEvents...)
		}
		if choice.FinishReason != nil && strings.TrimSpace(*choice.FinishReason) != "" {
			state.applyFinishReason(*choice.FinishReason)
			events = append(events, state.doneDeltaEvents()...)
		}
	}
	return events, nil
}

func (s *ChatToResponsesStreamState) ensureCreated() []ChatToResponsesStreamEvent {
	if s.sentCreated {
		return nil
	}
	s.sentCreated = true
	return []ChatToResponsesStreamEvent{s.event(responsesEventCreated, dto.ResponsesStreamResponse{
		Type:     responsesEventCreated,
		Response: s.createdResponse(),
	})}
}

func (s *ChatToResponsesStreamState) UsageText() string {
	if s == nil {
		return ""
	}
	return s.usageText.String()
}

func (s *ChatToResponsesStreamState) createdResponse() *dto.OpenAIResponsesResponse {
	return &dto.OpenAIResponsesResponse{
		ID:        s.ID,
		Object:    "response",
		CreatedAt: dto.IntValue(s.Created),
		Status:    []byte(`"in_progress"`),
		Model:     s.Model,
		Output:    []dto.ResponsesOutput{},
	}
}

func (s *ChatToResponsesStreamState) nextIndex(ref chatToResponsesOutputRef) int {
	index := s.nextOutputIndex
	s.nextOutputIndex++
	s.outputOrder = append(s.outputOrder, ref)
	return index
}

func (s *ChatToResponsesStreamState) nextHostedIndex(id string) int {
	index := s.nextOutputIndex
	s.nextOutputIndex++
	s.outputOrder = append(s.outputOrder, chatToResponsesOutputRef{Kind: "hosted", HostedID: id})
	return index
}
