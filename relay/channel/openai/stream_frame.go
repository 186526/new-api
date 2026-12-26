package openai

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// chatStreamFrame retains the exact upstream bytes for delivery. Tool recovery
// can replace them, in which case only the replacement needs decoding again.
type chatStreamFrame struct {
	raw   string
	chunk *chatStreamEnvelope
	err   error
}

type chatStreamEnvelope struct {
	dto.ChatCompletionsStreamResponse
	Error json.RawMessage `json:"error"`
}

func decodeChatStreamFrame(data string) chatStreamFrame {
	var chunk chatStreamEnvelope
	err := common.Unmarshal(common.StringToByteSlice(data), &chunk)
	return chatStreamFrame{raw: data, chunk: &chunk, err: err}
}

func (frame chatStreamFrame) refusal() *types.NewAPIError {
	// The image hook recognizes both wrapped and top-level errors. An
	// incompatible delta must not hide an error in the same envelope.
	if frame.err == nil && frame.chunk.Object != "error" && (len(frame.chunk.Error) == 0 || string(frame.chunk.Error) == "null") {
		return nil
	}
	if refusal := ImageCeilingRefusalFor(frame.raw); refusal != nil {
		return refusal
	}
	return chatStreamError(frame.raw)
}

func (frame chatStreamFrame) concludes(format types.RelayFormat, data string) bool {
	if format != types.RelayFormatOpenAI || frame.chunk == nil || frame.err != nil || frame.raw != data {
		return formatCarriesFinishReason(format, data)
	}
	for _, choice := range frame.chunk.Choices {
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			return true
		}
	}
	return false
}

func (frame chatStreamFrame) usage() *dto.Usage {
	if frame.err == nil {
		return frame.chunk.Usage
	}
	// A previous chunk can still carry complete usage when its choices are
	// provider-specific and do not decode as a Chat delta.
	var fields struct {
		Usage *dto.Usage `json:"usage"`
	}
	if common.UnmarshalJsonStr(frame.raw, &fields) != nil {
		return nil
	}
	return fields.Usage
}
