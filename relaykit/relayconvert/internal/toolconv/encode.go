package toolconv

import (
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func AttachRequest(format types.RelayFormat, request any, set Set, options *convmeta.Options) (any, []types.ConversionDiagnostic, error) {
	if set.Empty() {
		return request, nil, nil
	}
	var (
		value       any
		diagnostics []types.ConversionDiagnostic
		err         error
	)
	switch format {
	case types.RelayFormatOpenAI:
		value, diagnostics, err = attachOpenAIChatRequest(request, set, options)
	case types.RelayFormatOpenAIResponses:
		value, diagnostics, err = attachOpenAIResponsesRequest(request, set, options)
	case types.RelayFormatClaude:
		value, diagnostics, err = attachClaudeRequest(request, set, options)
	case types.RelayFormatGemini:
		value, diagnostics, err = attachGeminiRequest(request, set, options)
	default:
		value = request
	}
	diagnostics = append(set.Diagnostics, diagnostics...)
	if err != nil {
		return nil, diagnostics, err
	}
	for index := range diagnostics {
		diagnostics[index].From = set.Source
		diagnostics[index].To = format
	}
	if err := types.RejectConversionLoss(options.EffectiveToolLossPolicy(), diagnostics); err != nil {
		return nil, diagnostics, err
	}
	return value, diagnostics, nil
}
