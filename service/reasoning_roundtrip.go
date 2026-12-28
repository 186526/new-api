package service

import (
	"fmt"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/gin-gonic/gin"
)

// Bind opaque provider state to both the authenticated user and the selected
// channel. A retry on another provider must not disclose it.
func reasoningKey(info *relaycommon.RelayInfo) []byte {
	if info == nil || info.UserId <= 0 || info.GetChannelID() <= 0 || len(common.CryptoSecret) < 16 {
		return nil
	}
	scope := fmt.Sprintf("reasoning-v1:%d:%d", info.UserId, info.GetChannelID())
	return []byte(common.GenerateHMAC(scope))
}

func PreserveReasoning(info *relaycommon.RelayInfo, source, answer any) bool {
	if key := reasoningKey(info); key != nil {
		return relayconvert.PreserveReasoning(key, info.Request, source, answer)
	}
	return false
}

func preserveResponsesTerminal(info *relaycommon.RelayInfo, snapshot *dto.OpenAIResponsesResponse, results []relayconvert.ResponseResult) {
	if snapshot == nil || snapshot.StatusString() == "incomplete" {
		return
	}
	for _, item := range snapshot.Output {
		if item.Type != "reasoning" || item.EncryptedContent == nil {
			continue
		}
		// Use only the tool items to reconstruct exactly what Chat received.
		var tools dto.OpenAIResponsesResponse
		for _, output := range snapshot.Output {
			if output.Type == "function_call" || output.Type == "custom_tool_call" {
				tools.Output = append(tools.Output, output)
			}
		}
		chat, _, err := relayconvert.ResponsesResponseToChatCompletionsResponse(&tools, snapshot.ID)
		if err != nil || !PreserveReasoning(info, snapshot, chat) {
			return
		}
		for _, result := range results {
			var chunk *dto.ChatCompletionsStreamResponse
			switch value := result.Value.(type) {
			case *dto.ChatCompletionsStreamResponse:
				chunk = value
			case dto.ChatCompletionsStreamResponse:
				chunk = &value
			}
			if chunk != nil && chunk.IsFinished() && len(chunk.Choices[0].Delta.ReasoningDetails) == 0 {
				chunk.Choices[0].Delta.ReasoningDetails = chat.Choices[0].ReasoningDetails
				return
			}
		}
		return
	}
}

func restoreReasoning(ctx *gin.Context, info *relaycommon.RelayInfo, request, output any) {
	if ctx != nil && ctx.GetBool("gateway_carrier_stripped") {
		relayconvert.StripNativeReasoningCarriers(output)
		return
	}
	// The request passed to a converter is a per-attempt copy that may have
	// already stripped the opaque value. Retries share the untouched input.
	if info != nil && info.Request != nil {
		request = info.Request
	}
	relayconvert.RestoreReasoning(reasoningKey(info), request, output)
}
