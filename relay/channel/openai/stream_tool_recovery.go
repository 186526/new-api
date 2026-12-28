package openai

import (
	"strings"
	"time"

	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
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

// The parser must see plain deltas too, since they establish whether a later
// tag starts a line. Only materialize the choices array after a change.
func (state *streamToolRecovery) recoverStreamToolDelta(data string) (string, error) {
	if state == nil || !isJSONObject(data) || !gjson.Valid(data) {
		return data, nil
	}
	choices := gjson.Get(data, "choices")
	if !choices.IsArray() {
		return data, nil
	}
	var output strings.Builder
	var patchErr error
	choices.ForEach(func(_, choice gjson.Result) bool {
		patched, err := state.recoverChoice(choice)
		if err != nil {
			patchErr = err
			return false
		}
		if output.Len() == 0 {
			if patched == choice.Raw {
				return true
			}
			// Keep all unmodified choices preceding the first change.
			prefix := strings.TrimSpace(choices.Raw[:choice.Index-choices.Index])
			output.WriteString(strings.TrimSpace(strings.TrimSuffix(prefix, ",")))
		}
		if patched != "" {
			if output.Len() > 1 {
				output.WriteByte(',')
			}
			output.WriteString(patched)
		}
		return true
	})
	if patchErr != nil || output.Len() == 0 {
		return data, patchErr
	}
	if output.Len() == 1 {
		return "", nil
	}
	output.WriteByte(']')
	return sjson.SetRaw(data, "choices", output.String())
}

func (state *streamToolRecovery) recoverChoice(choice gjson.Result) (string, error) {
	index := int(choice.Get("index").Int())
	delta := choice.Get("delta")
	if delta.Get("tool_calls.0").Exists() {
		state.stopChoice(index)
		return choice.Raw, nil
	}
	content := delta.Get("content")
	if content.Type != gjson.String || content.Str == "" || state.choiceDisabled(index) {
		return choice.Raw, nil
	}
	if state.recovery == nil {
		state.recovery = relayconvert.NewRecoverStreamToolCalls()
	}
	keptText, calls := state.recovery.Push(index, content.Str, time.Now())
	if keptText == content.Str && len(calls) == 0 {
		return choice.Raw, nil
	}
	var patched string
	var err error
	if keptText == "" {
		patched, err = sjson.Delete(choice.Raw, "delta.content")
	} else {
		patched, err = sjson.Set(choice.Raw, "delta.content", keptText)
	}
	if err != nil {
		return choice.Raw, err
	}
	if len(calls) != 0 {
		return state.appendCalls(patched, index, calls)
	}
	if keptText == "" && choice.Get("finish_reason").Type == gjson.Null && len(gjson.Get(patched, "delta").Map()) == 0 {
		return "", nil
	}
	return patched, nil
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

func (state *streamToolRecovery) appendCalls(choice string, index int, calls []dto.ToolCallResponse) (string, error) {
	if state.nextCall == nil {
		state.nextCall = make(map[int]int)
	}
	for callIndex := range calls {
		calls[callIndex].SetIndex(state.nextCall[index])
		state.nextCall[index]++
	}
	return sjson.Set(choice, "delta.tool_calls", calls)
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
