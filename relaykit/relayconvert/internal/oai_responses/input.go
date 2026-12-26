package oairesponses

import (
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/ir"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
)

// Input is scoped to a single conversion. A multi-hop route can produce
// another Responses request later and must never read the first one's items.
type Input struct {
	DTO   *dto.OpenAIResponsesRequest
	Items []map[string]any
}

func InputFromRequest(request any) (Input, error) {
	if body, ok := request.(*ir.ConversationRequest); ok {
		source, err := openAIResponsesRequestFromAny(body.Source)
		return Input{DTO: source, Items: body.ResponsesItems}, err
	}
	source, err := openAIResponsesRequestFromAny(request)
	return Input{DTO: source}, err
}

func (input Input) messages() ([]map[string]any, error) {
	if input.Items == nil {
		return responsesInputItems(input.DTO.Input)
	}
	messages, _, err := dto.ExpandResponsesItems(input.Items)
	if err != nil {
		return nil, reasoning.AsClientError(err)
	}
	return messages, nil
}
