package relayconvert

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	claudemessages "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/claude_messages"
	oaichat "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/oai_chat"
	oairesponses "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/oai_responses"
)

func newOAIResponsesToClaudeMessagesStreamState(options ResponseStreamOptions) any {
	return oairesponses.NewResponsesToClaudeStreamState(options.ID, options.Model)
}

func convertOAIResponsesStreamResponseToClaudeMessages(_ context.Context, info convmeta.Meta, response any, state any) ([]any, *dto.Usage, error) {
	responsesResponse, err := asOAIResponsesStreamResponse(response)
	if err != nil {
		return nil, nil, err
	}
	streamState, ok := state.(*oairesponses.ResponsesToClaudeStreamState)
	if !ok || streamState == nil {
		return nil, nil, errors.New("OAI responses to Claude stream state is required")
	}
	estimatedInputTokens := 0
	if info != nil {
		estimatedInputTokens = info.GetEstimatePromptTokens()
	}
	responses, usage, err := streamState.ConvertChunk(responsesResponse, estimatedInputTokens)
	if err != nil {
		return nil, usage, err
	}
	if info != nil && streamState.Done() {
		claudeInfo := info.EnsureClaudeConvertInfo()
		claudeInfo.Done = true
		if claudeInfo.Usage == nil {
			claudeInfo.Usage = usage
		}
	}
	return streamValuesFromAny(responses), usage, nil
}

func finalizeOAIResponsesStreamResponseToClaudeMessages(_ context.Context, info convmeta.Meta, state any) ([]any, *dto.Usage, error) {
	streamState, ok := state.(*oairesponses.ResponsesToClaudeStreamState)
	if !ok || streamState == nil {
		return nil, nil, errors.New("OAI responses to Claude stream state is required")
	}
	estimatedInputTokens := 0
	if info != nil {
		estimatedInputTokens = info.GetEstimatePromptTokens()
		if usage := info.EnsureClaudeConvertInfo().Usage; usage != nil {
			streamState.SetUsage(usage)
		}
	}
	responses, err := streamState.Finalize(estimatedInputTokens)
	if info != nil && streamState.Done() {
		info.EnsureClaudeConvertInfo().Done = true
	}
	return streamValuesFromAny(responses), streamState.Usage, err
}

func convertOAIChatResponseToClaudeMessages(_ context.Context, info convmeta.Meta, response any) (any, *dto.Usage, error) {
	chatResponse, err := asOAIChatResponse(response)
	if err != nil {
		return nil, nil, err
	}
	return ResponseOpenAI2Claude(chatResponse, info), UsageFromChatUsage(&chatResponse.Usage), nil
}

func convertOAIChatStreamResponseToClaudeMessages(_ context.Context, info convmeta.Meta, response any) (any, *dto.Usage, error) {
	chatResponse, err := asOAIChatStreamResponse(response)
	if err != nil {
		return nil, nil, err
	}
	return StreamResponseOpenAI2Claude(chatResponse, info), canonicalUsageFromResponse(chatResponse), nil
}

func finalizeOAIChatStreamResponseToClaudeMessages(_ context.Context, info convmeta.Meta, _ any) ([]any, *dto.Usage, error) {
	if info == nil {
		info = &convmeta.Values{}
	}
	usage := info.EnsureClaudeConvertInfo().Usage
	responses := oaichat.FinalizeStreamResponseOpenAI2Claude(info)
	return streamValuesFromAny(responses), usage, nil
}

func convertClaudeMessagesResponseToOAIChat(_ context.Context, _ convmeta.Meta, response any) (any, *dto.Usage, error) {
	claudeResponse, err := asClaudeResponse(response)
	if err != nil {
		return nil, nil, err
	}
	usage := usageFromClaudeResponse(claudeResponse)
	openAIResponse := ResponseClaude2OpenAI(claudeResponse)
	if usage != nil {
		openAIResponse.Usage = *usage
	}
	return openAIResponse, usage, nil
}

func convertClaudeMessagesStreamResponseToOAIChat(_ context.Context, _ convmeta.Meta, response any) (any, *dto.Usage, error) {
	claudeResponse, err := asClaudeResponse(response)
	if err != nil {
		return nil, nil, err
	}
	openAIResponse := StreamResponseClaude2OpenAI(claudeResponse)
	usage := usageFromClaudeResponse(claudeResponse)
	if openAIResponse != nil && usage != nil {
		openAIResponse.Usage = usage
	}
	return openAIResponse, usage, nil
}

func newClaudeMessagesToOAIChatStreamState(_ ResponseStreamOptions) any {
	return claudemessages.NewClaudeToChatStreamState()
}

func convertClaudeMessagesStreamResponseChunkToOAIChat(_ context.Context, _ convmeta.Meta, response any, state any) ([]any, *dto.Usage, error) {
	claudeResponse, err := asClaudeResponse(response)
	if err != nil {
		return nil, nil, err
	}
	streamState, ok := state.(*claudemessages.ClaudeToChatStreamState)
	if !ok || streamState == nil {
		return nil, nil, errors.New("Claude-to-Chat stream state is required")
	}
	openAIResponse, err := streamState.ConvertChunk(claudeResponse)
	if err != nil {
		return nil, nil, err
	}
	// Anthropic reports input tokens on message_start and only output tokens on
	// message_delta, so the chunk's own usage is merged into the accumulated one.
	// Attaching usage to a chunk that carried none would put a usage object on
	// every stream event; the accumulated value therefore replaces the chunk's
	// own only where the protocol already emits usage.
	chunkUsage := usageFromClaudeResponse(claudeResponse)
	if chunkUsage != nil {
		streamState.SetStreamUsage(dto.MergeUsageNonZero(streamState.StreamUsage(), chunkUsage))
	}
	usage := streamState.StreamUsage()
	if openAIResponse != nil && chunkUsage != nil && usage != nil {
		// Snapshot rather than share the pointer: the accumulator is mutated by
		// later chunks, and a shared pointer would rewrite events already sent.
		snapshot := *usage
		snapshot.BillingUsage = dto.CloneBillingUsage(usage.BillingUsage)
		openAIResponse.Usage = &snapshot
	}
	return streamValuesFromAny(openAIResponse), usage, nil
}
