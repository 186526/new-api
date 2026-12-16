package relay

import (
	"bytes"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
)

// convertDocument reads a native document and returns it in the inbound
// protocol. The bool is false when the document does not read as the native
// format, which leaves the caller to forward the bytes as they are.
func (w *bridgeResponseWriter) convertDocument(raw []byte) ([]byte, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, false
	}
	nativeResponse, ok := decodeNativeResponse(w.native, raw)
	if !ok {
		return nil, false
	}
	result, err := service.ConvertResponse(w.c, w.info, w.inbound, nativeResponse)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: convert %s response to %s: %s", w.native, w.inbound, err.Error()))
		return nil, false
	}
	converted, err := common.Marshal(result.Value)
	if err != nil {
		return nil, false
	}
	return converted, true
}

func decodeNativeResponse(native types.RelayFormat, raw []byte) (any, bool) {
	switch native {
	case types.RelayFormatOpenAI:
		var response dto.OpenAITextResponse
		if err := common.Unmarshal(raw, &response); err != nil {
			return nil, false
		}
		return &response, true
	case types.RelayFormatClaude:
		var response dto.ClaudeResponse
		if err := common.Unmarshal(raw, &response); err != nil {
			return nil, false
		}
		return &response, true
	case types.RelayFormatGemini:
		var response dto.GeminiChatResponse
		if err := common.Unmarshal(raw, &response); err != nil {
			return nil, false
		}
		return &response, true
	case types.RelayFormatOpenAIResponses:
		var response dto.OpenAIResponsesResponse
		if err := common.Unmarshal(raw, &response); err != nil {
			return nil, false
		}
		return &response, true
	}
	return nil, false
}
