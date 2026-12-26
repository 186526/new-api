package oairesponses

import (
	"fmt"
	"strings"
	"time"

	"github.com/186526/new-api/relaykit/dto"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

type ResponsesToChatStreamState struct {
	ID           string
	Model        string
	Created      int64
	IncludeUsage bool

	Usage *dto.Usage

	sentStart                  bool
	finalized                  bool
	hasSentText                bool
	messages                   messageProgress
	anonymousText              bool
	sentAnnotationCount        int
	sawToolCall                bool
	invalidTool                bool
	hasSentReasoning           bool
	needsReasoningSummaryBreak bool
	nextToolIndex              int
	toolByKey                  map[string]*responsesStreamTool
	outputIndexToKey           map[int]string
	itemIDToKey                map[string]string
	callIDToKey                map[string]string
	toolInputBuffer
	usageText strings.Builder
}

type responsesStreamTool struct {
	CallID     string
	ItemID     string
	Name       string
	input      *toolInput
	Index      int
	sentID     string
	ArgsSentAt int
}

func NewResponsesToChatStreamState(model string, includeUsage bool) *ResponsesToChatStreamState {
	return &ResponsesToChatStreamState{
		Model:        model,
		Created:      time.Now().Unix(),
		IncludeUsage: includeUsage,
		Usage:        &dto.Usage{},
	}
}

func (s *ResponsesToChatStreamState) StreamUsage() *dto.Usage {
	if s == nil {
		return nil
	}
	return s.Usage
}

func (s *ResponsesToChatStreamState) SetStreamUsage(usage *dto.Usage) {
	if s != nil && usage != nil {
		s.Usage = usage
	}
}

func (s *ResponsesToChatStreamState) UsageText() string {
	if s == nil {
		return ""
	}
	return s.usageText.String()
}

func ResponsesStreamEventToChatChunks(event *dto.ResponsesStreamResponse, state *ResponsesToChatStreamState) ([]dto.ChatCompletionsStreamResponse, error) {
	if event == nil || state == nil || state.finalized {
		return nil, nil
	}

	if failure := event.FailureType(); failure != "" {
		state.applyResponseMetadata(event.Response)
		state.finalized = true
		state.releaseTracking()
		return nil, fmt.Errorf("responses stream error: %s", failure)
	}
	switch event.Type {
	case responsesEventCreated:
		state.applyResponseMetadata(event.Response)
		return state.ensureStart(), nil
	case responsesEventReasoningSummaryDelta, responsesEventReasoningTextDelta:
		return state.reasoningDelta(event.Delta), nil
	case responsesEventReasoningSummaryDone, responsesEventReasoningTextDone:
		if state.hasSentReasoning {
			state.needsReasoningSummaryBreak = true
		}
		return nil, nil
	case responsesEventOutputTextDelta, responsesEventRefusalDelta:
		return state.messageDelta(responseStreamEventItemID(event), event.OutputIndex, event.Delta), nil
	case responsesEventOutputTextAnnotationAdded:
		return state.annotationRawDelta(event.Annotation)
	case responsesEventOutputItemAdded, responsesEventOutputItemDone:
		if event.Type == responsesEventOutputItemDone && event.Item != nil && event.Item.Type == responsesOutputTypeMessage {
			return state.messageSnapshot(event, state.hasSentText), nil
		}
		if event.Item == nil || !isResponsesToolOutputType(event.Item.Type) {
			return nil, nil
		}
		return state.toolItem(event), nil
	case responsesEventFunctionArgsDelta, responsesEventCustomToolInputDelta, responsesEventFunctionArgsDone, responsesEventCustomToolInputDone:
		return state.toolArguments(event), nil
	case responsesEventCompleted, responsesEventDone, responsesEventIncomplete:
		response := event.Response
		if event.Type == responsesEventIncomplete {
			response = ensureIncompleteResponse(response)
		}
		state.applyResponseMetadata(response)
		chunks, err := state.terminalOutputChunks(response)
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, state.finalize(response)...)
		return chunks, nil
	default:
		return nil, nil
	}
}

func FinalizeResponsesToChatStream(state *ResponsesToChatStreamState) []dto.ChatCompletionsStreamResponse {
	if state == nil {
		return nil
	}
	return state.finalize(nil)
}

func (s *ResponsesToChatStreamState) applyResponseMetadata(response *dto.OpenAIResponsesResponse) {
	if response == nil {
		return
	}
	if response.ID != "" && s.ID == "" {
		s.ID = response.ID
	}
	if response.Model != "" {
		s.Model = response.Model
	}
	if response.CreatedAt != 0 {
		s.Created = int64(response.CreatedAt)
	}
	if response.Usage != nil {
		s.Usage = dto.MergeUsageNonZero(s.Usage, UsageFromResponsesUsage(response.Usage))
	}
}

func (s *ResponsesToChatStreamState) ensureStart() []dto.ChatCompletionsStreamResponse {
	if s.sentStart {
		return nil
	}
	s.sentStart = true
	return []dto.ChatCompletionsStreamResponse{s.makeChunk(dto.ChatCompletionsStreamResponseChoiceDelta{
		Role:    "assistant",
		Content: kitutil.GetPointer(""),
	}, nil)}
}

func responseMessageText(out *dto.ResponsesOutput) string {
	var text strings.Builder
	for _, part := range out.Content {
		if part.Type == "output_text" || part.Type == "refusal" {
			text.WriteString(responsesContentText(part))
		}
	}
	return text.String()
}

func (s *ResponsesToChatStreamState) messageSnapshot(event *dto.ResponsesStreamResponse, hadText bool) []dto.ChatCompletionsStreamResponse {
	out := event.Item
	id := responseStreamEventItemID(event)
	if (out.Role != "" && out.Role != "assistant") || (hadText && s.anonymousText) {
		return nil
	}
	sent := s.messages.find(id, event.OutputIndex)
	if sent == nil && hadText && id == "" && event.OutputIndex == nil {
		return nil
	}
	return s.messageDelta(id, event.OutputIndex, sent.suffix(s.usageText.String(), responseMessageText(out)))
}

func (s *ResponsesToChatStreamState) messageDelta(id string, index *int, delta string) []dto.ChatCompletionsStreamResponse {
	if delta == "" {
		return nil
	}
	if id == "" && index == nil {
		s.anonymousText = true
	} else {
		s.messages.record(id, index, s.usageText.Len(), len(delta))
	}
	s.usageText.WriteString(delta)
	s.hasSentText = true
	chunks := s.ensureStart()
	chunks = append(chunks, s.makeChunk(dto.ChatCompletionsStreamResponseChoiceDelta{
		Content: &delta,
	}, nil))
	return chunks
}

func (s *ResponsesToChatStreamState) terminalOutputChunks(response *dto.OpenAIResponsesResponse) ([]dto.ChatCompletionsStreamResponse, error) {
	if s == nil || response == nil || len(response.Output) == 0 {
		return nil, nil
	}

	var chunks []dto.ChatCompletionsStreamResponse
	hadSentText := s.hasSentText
	hadSentReasoning := s.hasSentReasoning
	annotationOffset := 0
	for i := range response.Output {
		out := &response.Output[i]
		switch {
		case out.Type == responsesOutputTypeMessage:
			chunks = append(chunks, s.messageSnapshot(&dto.ResponsesStreamResponse{Item: out, OutputIndex: &i}, hadSentText)...)
			annotationChunks, err := s.remainingAnnotationChunks(out, annotationOffset)
			if err != nil {
				return nil, err
			}
			chunks = append(chunks, annotationChunks...)
			annotationOffset += responsesOutputAnnotationCount(out)
		case out.Type == responsesOutputTypeReasoning && !hadSentReasoning:
			chunks = append(chunks, s.reasoningDelta(reasoningOutputText(out))...)
		case isResponsesToolOutputType(out.Type):
			if _, ok := validToolInput(out); !ok || response.StatusString() == "incomplete" {
				continue
			}
			chunks = append(chunks, s.toolItem(&dto.ResponsesStreamResponse{Item: out})...)
		}
	}
	return chunks, nil
}

func (s *ResponsesToChatStreamState) annotationRawDelta(raw []byte) ([]dto.ChatCompletionsStreamResponse, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var annotation map[string]any
	if err := kitutil.Unmarshal(raw, &annotation); err != nil {
		return nil, fmt.Errorf("invalid Responses stream annotation: %w", err)
	}
	return s.annotationDelta(annotation)
}

func (s *ResponsesToChatStreamState) annotationDelta(annotation any) ([]dto.ChatCompletionsStreamResponse, error) {
	converted, err := responseAnnotationToChat(annotation)
	if err != nil {
		return nil, err
	}
	raw, err := kitutil.Marshal([]any{converted})
	if err != nil {
		return nil, fmt.Errorf("marshal Chat annotation: %w", err)
	}
	s.sentAnnotationCount++
	chunks := s.ensureStart()
	chunks = append(chunks, s.makeChunk(dto.ChatCompletionsStreamResponseChoiceDelta{
		Annotations: raw,
	}, nil))
	return chunks, nil
}

func (s *ResponsesToChatStreamState) remainingAnnotationChunks(output *dto.ResponsesOutput, offset int) ([]dto.ChatCompletionsStreamResponse, error) {
	if output == nil {
		return nil, nil
	}
	annotations := make([]any, 0)
	for _, content := range output.Content {
		annotations = append(annotations, content.Annotations...)
	}
	start := max(s.sentAnnotationCount-offset, 0)
	if start >= len(annotations) {
		return nil, nil
	}
	var chunks []dto.ChatCompletionsStreamResponse
	for _, annotation := range annotations[start:] {
		converted, err := s.annotationDelta(annotation)
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, converted...)
	}
	return chunks, nil
}

func responsesOutputAnnotationCount(output *dto.ResponsesOutput) int {
	count := 0
	for _, content := range output.Content {
		count += len(content.Annotations)
	}
	return count
}

func (s *ResponsesToChatStreamState) reasoningDelta(delta string) []dto.ChatCompletionsStreamResponse {
	if delta == "" {
		return nil
	}
	if s.needsReasoningSummaryBreak {
		if strings.HasPrefix(delta, "\n\n") {
			s.needsReasoningSummaryBreak = false
		} else if strings.HasPrefix(delta, "\n") {
			delta = "\n" + delta
			s.needsReasoningSummaryBreak = false
		} else {
			delta = "\n\n" + delta
			s.needsReasoningSummaryBreak = false
		}
	}
	s.usageText.WriteString(delta)
	chunks := s.ensureStart()
	chunks = append(chunks, s.makeChunk(dto.ChatCompletionsStreamResponseChoiceDelta{
		ReasoningContent: &delta,
	}, nil))
	s.hasSentReasoning = true
	return chunks
}

func (s *ResponsesToChatStreamState) finalize(response *dto.OpenAIResponsesResponse) []dto.ChatCompletionsStreamResponse {
	if s.finalized {
		return nil
	}
	s.finalized = true
	defer s.releaseTracking()

	chunks := s.ensureStart()

	finishReason := "stop"
	if mappedReason, ok := ResponsesFinishReasonFromStatus(response); ok {
		finishReason = mappedReason
	} else if s.hasInvalidTool() {
		finishReason = "length"
	} else if s.sawToolCall {
		finishReason = "tool_calls"
	}
	chunks = append(chunks, s.makeChunk(dto.ChatCompletionsStreamResponseChoiceDelta{}, &finishReason))
	if s.IncludeUsage && s.Usage != nil {
		chunks = append(chunks, dto.ChatCompletionsStreamResponse{
			Id:      s.ID,
			Object:  "chat.completion.chunk",
			Created: s.Created,
			Model:   s.Model,
			Choices: make([]dto.ChatCompletionsStreamResponseChoice, 0),
			Usage:   s.Usage,
		})
	}
	return chunks
}

func (s *ResponsesToChatStreamState) makeChunk(delta dto.ChatCompletionsStreamResponseChoiceDelta, finishReason *string) dto.ChatCompletionsStreamResponse {
	return dto.ChatCompletionsStreamResponse{
		Id:      s.ID,
		Object:  "chat.completion.chunk",
		Created: s.Created,
		Model:   s.Model,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Index:        0,
				Delta:        delta,
				FinishReason: finishReason,
			},
		},
	}
}
