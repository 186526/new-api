package service

import (
	"strings"

	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func ConvertResponse(c *gin.Context, info *relaycommon.RelayInfo, target types.RelayFormat, response any) (*relayconvert.ResponseResult, error) {
	result, err := relayconvert.ConvertResponse(c, info, target, response)
	if err == nil && result != nil && result.From != result.To && PreserveReasoning(info, response, result.Value) {
		for index := range result.Diagnostics {
			diagnostic := &result.Diagnostics[index]
			if diagnostic.From == types.RelayFormatClaude && diagnostic.Code == "continuation_state_lost" && strings.HasSuffix(diagnostic.Path, "].data") {
				diagnostic.Severity = types.ConversionDiagnosticWarning
				diagnostic.Code = "continuation_state_carried"
				diagnostic.Message = "Claude encrypted thinking state is preserved in a gateway carrier"
			}
		}
	}
	if result != nil {
		info.RecordConversionDiagnostics(c, result.Diagnostics)
	}
	return result, err
}

func ConvertStreamResponse(c *gin.Context, info *relaycommon.RelayInfo, target types.RelayFormat, response any) (*relayconvert.ResponseResult, error) {
	result, err := relayconvert.ConvertStreamResponse(c, info, target, response)
	if result != nil {
		info.RecordConversionDiagnostics(c, result.Diagnostics)
	}
	return result, err
}

func ConvertStreamResponseChunk(c *gin.Context, info *relaycommon.RelayInfo, state *relayconvert.ResponseStreamState, response any) ([]relayconvert.ResponseResult, error) {
	results, err := relayconvert.ConvertStreamResponseChunk(c, info, state, response)
	if err == nil && state != nil && state.To == types.RelayFormatOpenAI {
		if event, ok := response.(*dto.ResponsesStreamResponse); ok && event.IsTerminal() && event.Type != "response.incomplete" && !event.IsFailure() {
			preserveResponsesTerminal(info, event.Response, results)
		}
	}
	if state != nil {
		info.RecordConversionDiagnostics(c, state.Diagnostics())
	}
	return results, err
}

func FinalizeStreamResponse(c *gin.Context, info *relaycommon.RelayInfo, state *relayconvert.ResponseStreamState) ([]relayconvert.ResponseResult, error) {
	results, err := relayconvert.FinalizeStreamResponse(c, info, state)
	if state != nil {
		info.RecordConversionDiagnostics(c, state.Diagnostics())
	}
	return results, err
}
