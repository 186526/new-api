package openai

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
)

// streamToolRecovery recovers the tool calls a Chat answer writes into its
// streamed text. One recovery belongs to one answer: it sees every delta of
// that answer in order and holds the text of a possible tag until it closes.
//
// Any delta carrying text reaches the parser: a tag split across two deltas,
// or a payload inside an open tag, names the tag in neither of them, so a
// search for the tag in the frame would skip exactly the deltas that matter.
// The parser itself reads prose without a tag and gives it back unchanged.
//
// A native tool_calls delta stops the recovery of its own choice, because a
// model that used the native format in one answer must not also have its
// prose read as one. Other choices of the same stream keep their recovery.
type streamToolRecovery struct {
	recovery *relayconvert.RecoverStreamToolCalls
	// disabled holds the choices that stopped recovering: a native call was
	// seen, or the held text was already released.
	disabled map[int]bool
	// nextCall numbers the calls each choice recovered, so a later batch does
	// not reuse an index the client already saw.
	nextCall map[int]int
}

// enabled reads the channel switch, the same one the non-streaming lane reads,
// so both lanes of a channel either recover calls written as text or leave the
// bytes untouched.
func enabled(info *relaycommon.RelayInfo) bool {
	return info != nil && model_setting.GetGlobalSettings().TextToolCallRecovery.IsChannelEnabled(info.ChannelId, info.ChannelType)
}

// choiceDisabled reports whether a choice stopped recovering.
func (state *streamToolRecovery) choiceDisabled(index int) bool {
	return state.disabled[index]
}

// recoverableStreamFrame reports whether the frame that ends an answer still
// belongs to a lane the recovery serves. It repeats the guard handleStreamFormat
// applies to the frames before it: the channel switch is on, and the client
// reads a Chat answer rather than a Claude or Gemini one.
func recoverableStreamFrame(info *relaycommon.RelayInfo, data string, recovery *streamToolRecovery) bool {
	return recovery != nil && enabled(info) &&
		info.RelayFormat == types.RelayFormatOpenAI &&
		info.RelayMode == relayconstant.RelayModeChatCompletions &&
		isJSONObject(data)
}

// stopChoice makes one choice stop recovering: later deltas of that choice are
// forwarded as they came.
func (state *streamToolRecovery) stopChoice(index int) {
	if state.disabled == nil {
		state.disabled = make(map[int]bool)
	}
	state.disabled[index] = true
}

// recoverStreamToolDelta rewrites one Chat chunk. It answers an empty string
// when every piece of content was held as a possible call and the chunk has
// nothing else to send.
//
// The chunk is patched where it changed rather than rebuilt from a struct
// that names only choices, which would drop the id, model, usage and every
// other member the upstream sent.
func (state *streamToolRecovery) recoverStreamToolDelta(data string) (string, error) {
	if state == nil || !isJSONObject(data) {
		return data, nil
	}
	var frame map[string]interface{}
	if err := common.UnmarshalJsonStr(data, &frame); err != nil {
		return data, nil
	}
	choices, ok := frame["choices"].([]interface{})
	if !ok || len(choices) == 0 {
		return data, nil
	}
	if state.recovery == nil {
		state.recovery = relayconvert.NewRecoverStreamToolCalls()
	}
	changed, choicesChanged := false, false
	for _, rawChoice := range choices {
		choice, ok := rawChoice.(map[string]interface{})
		if !ok {
			continue
		}
		index := choiceIndex(choice)
		delta, _ := choice["delta"].(map[string]interface{})
		if hasNativeToolCalls(delta) {
			state.stopChoice(index)
			continue
		}
		text, _ := delta["content"].(string)
		if text == "" || state.choiceDisabled(index) {
			continue
		}
		keptText, calls := state.recovery.Push(index, text, time.Now())
		if keptText == text && len(calls) == 0 {
			continue
		}
		changed = true
		if keptText == "" {
			delete(delta, "content")
		} else {
			delta["content"] = keptText
		}
		if len(calls) > 0 {
			state.appendCalls(choice, delta, index, calls)
		}
		if _, hasContent := delta["content"]; !hasContent && !hasNativeToolCalls(delta) && len(delta) == 0 && choice["finish_reason"] == nil {
			// The whole delta was the start of a call that has not closed yet:
			// the choice is dropped, and so is the frame when no choice is left.
			choicesChanged = true
		}
	}
	if !changed {
		return data, nil
	}
	if choicesChanged {
		kept := make([]interface{}, 0, len(choices))
		for _, rawChoice := range choices {
			choice, ok := rawChoice.(map[string]interface{})
			if !ok {
				kept = append(kept, rawChoice)
				continue
			}
			if delta, _ := choice["delta"].(map[string]interface{}); len(delta) == 0 && choice["finish_reason"] == nil {
				continue
			}
			kept = append(kept, choice)
		}
		frame["choices"] = kept
	}
	if keptChoices, ok := frame["choices"].([]interface{}); ok && len(keptChoices) == 0 {
		return "", nil
	}
	encoded, err := common.Marshal(frame)
	if err != nil {
		return data, nil
	}
	return string(encoded), nil
}

// isJSONObject answers whether a frame is a JSON object, the only shape a Chat
// chunk takes; every other data line reached this handler by mistake and is
// left as it came.
func isJSONObject(data string) bool {
	return len(data) > 0 && data[0] == '{'
}

// choiceIndex reads the choice's position; a frame that omits it names the
// first choice.
func choiceIndex(choice map[string]interface{}) int {
	if value, ok := choice["index"].(float64); ok {
		return int(value)
	}
	return 0
}

// hasNativeToolCalls reports a delta that carries the protocol's own calls.
func hasNativeToolCalls(delta map[string]interface{}) bool {
	if delta == nil {
		return false
	}
	calls, ok := delta["tool_calls"].([]interface{})
	return ok && len(calls) > 0
}

// appendCalls writes the recovered calls into the delta and numbers them after
// the calls the choice already carried.
func (state *streamToolRecovery) appendCalls(choice, delta map[string]interface{}, index int, calls []dto.ToolCallResponse) {
	if state.nextCall == nil {
		state.nextCall = make(map[int]int)
	}
	existing, _ := delta["tool_calls"].([]interface{})
	for callIndex := range calls {
		calls[callIndex].SetIndex(state.nextCall[index])
		state.nextCall[index]++
		encoded, err := common.Marshal(calls[callIndex])
		if err != nil {
			continue
		}
		var written map[string]interface{}
		if common.Unmarshal(encoded, &written) != nil {
			continue
		}
		existing = append(existing, written)
	}
	delta["tool_calls"] = existing
	// The answer continues after a call, so this frame does not close it: a
	// finish reason here would end the client's read at the first call.
}

// takeFlush answers the text still held for an unterminated tag in each choice
// and stops the choices that held text. The parser flushes once, so a second
// call answers nothing even though the lane may offer a flush on every closing
// frame.
func (state *streamToolRecovery) takeFlush() map[int]string {
	if state == nil || state.recovery == nil {
		return nil
	}
	held := state.recovery.Flush()
	for index := range held {
		state.stopChoice(index)
	}
	return held
}
