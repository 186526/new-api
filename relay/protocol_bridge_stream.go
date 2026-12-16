package relay

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
)

// convertBufferedFrames splits the buffer into SSE frames and converts each
// one. Complete frames are those ending in a blank line; the trailing partial
// frame is converted too when the stream is over. It returns the first error the
// underlying writer reported, so a dead client reaches the caller instead of
// being reported as a delivered answer.
func (w *bridgeResponseWriter) convertBufferedFrames(final bool) error {
	var writeErr error
	for {
		frame, rest, ok := cutSSEFrame(w.buffer.Bytes())
		if !ok {
			break
		}
		w.buffer.Next(len(w.buffer.Bytes()) - len(rest))
		if err := w.convertFrame(frame); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if !final {
		return writeErr
	}
	if trailing := w.buffer.Bytes(); len(bytes.TrimSpace(trailing)) > 0 {
		w.buffer.Reset()
		if err := w.convertFrame(trailing); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if err := w.finalizeStream(); err != nil && writeErr == nil {
		writeErr = err
	}
	return writeErr
}

func cutSSEFrame(raw []byte) (frame, rest []byte, ok bool) {
	index := bytes.Index(raw, []byte("\n\n"))
	if index < 0 {
		return nil, raw, false
	}
	return raw[:index], raw[index+2:], true
}

// convertFrame converts one whole SSE frame. Every payload is decoded before
// anything is written, so a frame the native decoder cannot read goes out raw
// exactly once instead of after a converted prefix of that same frame.
//
// A frame that arrives after the bridge wrote the frame ending the stream is
// dropped unseen. finalizeStream runs at the [DONE] marker, at the last frame,
// and at the upstream's own failure terminal; each of those writes the client's
// last frame, so anything the upstream sends afterwards would describe an answer
// the client was already told had ended.
func (w *bridgeResponseWriter) convertFrame(frame []byte) error {
	if w.streamEnded {
		return nil
	}
	payloads := sseDataPayloads(frame)
	if len(payloads) == 0 {
		// A comment, a keepalive ping or an event line with no data: forwarded
		// as it was written, because it carries nothing to convert.
		return w.writeRawFrame(frame)
	}
	chunks := make([]any, len(payloads))
	for index, payload := range payloads {
		if payload == "[DONE]" {
			continue
		}
		chunk, ok := decodeNativeStreamChunk(w.native, payload)
		if !ok {
			return w.writeRawFrame(frame)
		}
		w.dropRepairFinishReason(chunk)
		chunks[index] = chunk
	}
	var writeErr error
	for index, payload := range payloads {
		if payload == "[DONE]" {
			// [DONE] is the stream's last marker: everything after it in the
			// same frame describes an answer the client was just told had ended.
			if err := w.finalizeStream(); err != nil && writeErr == nil {
				writeErr = err
			}
			return writeErr
		}
		chunk := chunks[index]
		if w.observeNativeChunk(chunk) {
			// The native stream ended on its own failure or cancellation
			// terminal. The converter produces no usable chunk for it, and it is
			// not a conclusion to carry in any case: the answer did not finish.
			// finalizeStream closes the client's stream here, and the rest of
			// this frame is dropped with the terminal for the same reason a
			// later frame is.
			if err := w.finalizeStream(); err != nil && writeErr == nil {
				writeErr = err
			}
			return writeErr
		}
		if err := w.convertStreamChunk(chunk); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	return writeErr
}

func sseDataPayloads(frame []byte) []string {
	var payloads []string
	for _, line := range strings.Split(string(frame), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		if payload == "" {
			continue
		}
		payloads = append(payloads, payload)
	}
	return payloads
}

// convertStreamChunk converts one decoded native chunk and writes the results.
func (w *bridgeResponseWriter) convertStreamChunk(chunk any) error {
	if w.streamState == nil {
		state, err := relayconvert.NewResponseStreamState(w.native, w.inbound, relayconvert.ResponseStreamOptions{
			ID:      helper.GetResponseID(w.c),
			Model:   w.info.UpstreamModelName,
			Created: common.GetTimestamp(),
		})
		if err != nil {
			logger.LogError(w.c, common.LogText("protocol bridge: open %s to %s stream: %s", w.native, w.inbound, err.Error()))
			return err
		}
		w.streamState = state
	}
	results, err := service.ConvertStreamResponseChunk(w.c, w.info, w.streamState, chunk)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: convert %s chunk to %s: %s", w.native, w.inbound, err.Error()))
		return err
	}
	var writeErr error
	for _, result := range results {
		if err := w.writeStreamValue(result.Value); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	return writeErr
}

func decodeNativeStreamChunk(native types.RelayFormat, payload string) (any, bool) {
	switch native {
	case types.RelayFormatOpenAI:
		var chunk dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(payload, &chunk); err != nil {
			return nil, false
		}
		return &chunk, true
	case types.RelayFormatClaude:
		var chunk dto.ClaudeResponse
		if err := common.UnmarshalJsonStr(payload, &chunk); err != nil {
			return nil, false
		}
		return &chunk, true
	case types.RelayFormatGemini:
		var chunk dto.GeminiChatResponse
		if err := common.UnmarshalJsonStr(payload, &chunk); err != nil {
			return nil, false
		}
		return &chunk, true
	case types.RelayFormatOpenAIResponses:
		var chunk dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(payload, &chunk); err != nil {
			return nil, false
		}
		return &chunk, true
	}
	return nil, false
}

// observeNativeChunk records what a decoded native chunk says about the end of
// the answer, and reports whether the chunk ends it as a failure. The chat lane
// is read per choice, because a multi-choice request finishes each choice on its
// own and only the choice carrying the answer decides this bridge's stream.
// Every other native format states the end once for the whole stream.
//
// A Responses stream states its end twice over: the success terminals
// (response.completed, response.done, response.incomplete) say the answer
// finished, while response.failed, response.error, response.cancelled and
// response.canceled say it did not. Only the first kind is a conclusion the
// converter can carry; the second is answered with the inbound protocol's
// failure frame instead, which is why it is reported rather than recorded.
func (w *bridgeResponseWriter) observeNativeChunk(chunk any) (failed bool) {
	switch typed := chunk.(type) {
	case *dto.ChatCompletionsStreamResponse:
		w.observeChatChunk(typed)
	case *dto.ClaudeResponse:
		if typed.Type == "message_stop" || strings.TrimSpace(typed.StopReason) != "" {
			w.nativeConcluded = true
		} else if typed.Delta != nil && typed.Delta.StopReason != nil && strings.TrimSpace(*typed.Delta.StopReason) != "" {
			w.nativeConcluded = true
		}
	case *dto.GeminiChatResponse:
		for _, candidate := range typed.Candidates {
			if candidate.FinishReason == nil {
				continue
			}
			reason := strings.TrimSpace(*candidate.FinishReason)
			if reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
				w.nativeConcluded = true
			}
		}
	case *dto.ResponsesStreamResponse:
		switch {
		case isResponsesSuccessTerminal(typed.Type):
			w.nativeConcluded = true
		case isResponsesFailureTerminal(typed.Type):
			return true
		}
	}
	return false
}

// isResponsesSuccessTerminal reports whether a Responses terminal says the
// answer finished. response.incomplete belongs here: the upstream stopped the
// answer short on purpose and said why, which the converter carries as the
// incomplete terminal.
func isResponsesSuccessTerminal(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.incomplete":
		return true
	}
	return false
}

// isResponsesFailureTerminal reports whether a Responses terminal reports an
// answer that did not finish. The converters reject response.failed and
// response.error instead of producing a chunk, and a rejected frame surfaces as
// a failed write, so the bridge drops these events and tells the client through
// the inbound protocol's failure frame.
func isResponsesFailureTerminal(eventType string) bool {
	switch eventType {
	case "response.failed", "response.error", "response.cancelled", "response.canceled":
		return true
	}
	return false
}

// observeChatChunk records the per-choice evidence the chat lane concludes
// from. It never latches a conclusion while the chunk arrives: a finish_reason
// on a choice the client never read says nothing about the answer, and on a
// multi-choice request the choices finish on their own schedules, so latching
// there announced a completed answer that was still to come, or that never
// came. finalizeStream reads the evidence instead, once no more chunks can
// arrive. A chunk may carry both a delta and a finish_reason, so the answer is
// recognised before its own finish_reason is recorded.
func (w *bridgeResponseWriter) observeChatChunk(chunk *dto.ChatCompletionsStreamResponse) {
	for _, choice := range chunk.Choices {
		if w.seenChoices == nil {
			w.seenChoices = make(map[int]struct{}, 1)
		}
		w.seenChoices[choice.Index] = struct{}{}
		if !w.answerChoiceSeen && chatChoiceCarriesAnswer(choice) {
			w.answerChoice = choice.Index
			w.answerChoiceSeen = true
		}
	}
	for _, choice := range chunk.Choices {
		if choice.FinishReason == nil || strings.TrimSpace(*choice.FinishReason) == "" {
			continue
		}
		if w.finishedChoices == nil {
			w.finishedChoices = make(map[int]struct{}, 1)
		}
		w.finishedChoices[choice.Index] = struct{}{}
	}
}

// chatConcluded reports whether the chat chunks recorded the end of the answer:
// the choice that carried the answer finished, or no choice ever carried one and
// the stream had a single choice to conclude. A stream that carried several
// choices without an answer never names the choice the client read, so it is not
// concluded.
func (w *bridgeResponseWriter) chatConcluded() bool {
	if w.answerChoiceSeen {
		_, finished := w.finishedChoices[w.answerChoice]
		return finished
	}
	if len(w.seenChoices) != 1 {
		return false
	}
	for index := range w.seenChoices {
		_, finished := w.finishedChoices[index]
		return finished
	}
	return false
}

// dropRepairFinishReason erases the finish_reason of a chunk the adaptor wrote
// in place of a terminal the upstream never sent. The reason is the relay's,
// not the upstream's, so the converter must not turn it into the inbound
// protocol's conclusion — a response.output_text.done, a message_stop or a
// Gemini finishReason would all tell the client the answer finished before the
// bridge writes the failure frame. The chunk's delta is untouched, so content
// the upstream did send is still converted.
func (w *bridgeResponseWriter) dropRepairFinishReason(chunk any) {
	if !w.repairFramePending() {
		return
	}
	typed, ok := chunk.(*dto.ChatCompletionsStreamResponse)
	if !ok {
		return
	}
	for index := range typed.Choices {
		typed.Choices[index].FinishReason = nil
	}
}

func (w *bridgeResponseWriter) repairFramePending() bool {
	return w.info != nil && w.info.StreamStatus != nil && w.info.StreamStatus.RepairFramePending()
}

func chatChoiceCarriesAnswer(choice dto.ChatCompletionsStreamResponseChoice) bool {
	return choice.Delta.GetContentString() != "" ||
		choice.Delta.GetReasoningContent() != "" ||
		len(choice.Delta.ToolCalls) > 0
}

// nativeStreamConcluded reports whether the upstream announced the end of the
// answer. A stream the channel's own handler repaired with a finish_reason
// chunk is not one: the repair says the relay ended the stream, not that the
// upstream did, so the frame must not be read as a conclusion.
//
// The format check here is coupled to decodeNativeStreamChunk, which decodes
// only RelayFormatOpenAI into a chat chunk: observeChatChunk records the
// per-choice evidence this branch reads, and every other native format reaches
// its own case in observeNativeChunk instead. A decoder that produced chat
// chunks for another format would record evidence no predicate here reads, so
// that switch and this one have to change together.
func (w *bridgeResponseWriter) nativeStreamConcluded() bool {
	if w.native == types.RelayFormatOpenAI {
		return w.chatConcluded() && !w.repairedUpstream()
	}
	return w.nativeConcluded && !w.repairedUpstream()
}

// repairedUpstream reports whether the native handler wrote a terminal frame of
// its own in place of one the upstream never sent. RelayInfo.StreamStatus is
// shared with the adaptor, which is the only writer of that record.
func (w *bridgeResponseWriter) repairedUpstream() bool {
	return w.info != nil && w.info.StreamStatus != nil && w.info.StreamStatus.RepairFrameDelivered()
}
