package openai

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/setting/model_setting"
)

// streamToolRecovery recovers the tool calls a Chat answer writes into its
// streamed text. One recovery belongs to one answer: it sees every delta of
// that answer in order and holds the text of a possible tag until it closes.
//
// A native tool_calls delta closes the recovery for the rest of the answer,
// because a model that used the native format must not also have its prose
// read as one.
type streamToolRecovery struct {
	recovery *relayconvert.RecoverStreamToolCalls
	disabled bool
}

// enabled reads the channel switch, the same one the non-streaming lane reads,
// so both lanes of a channel either recover calls written as text or leave the
// bytes untouched.
func enabled(info *relaycommon.RelayInfo) bool {
	return info != nil && model_setting.GetGlobalSettings().TextToolCallRecovery.IsChannelEnabled(info.ChannelId, info.ChannelType)
}

// streamFramePatcher is the rewritable copy of one Chat chunk, so a delta the
// recovery leaves whole is forwarded with the members only it carried: a
// re-encoded chunk would add empty id, model and usage members upstream never
// sent.
type streamFramePatcher struct {
	Choices []streamFrameChoice `json:"choices"`
}

type streamFrameChoice struct {
	Delta  streamFrameDelta `json:"delta"`
	Index  int              `json:"index"`
	Finish *string          `json:"finish_reason,omitempty"`
}

type streamFrameDelta struct {
	Content   *string                `json:"content,omitempty"`
	ToolCalls []dto.ToolCallResponse `json:"tool_calls,omitempty"`
}

// recoverStreamToolDelta rewrites one Chat chunk. It answers an empty string
// when every piece of content was held as a possible call and the chunk has
// nothing else to send.
func (state *streamToolRecovery) recoverStreamToolDelta(data string) (string, error) {
	if state == nil || state.disabled || !strings.Contains(data, "tool_call") {
		return data, nil
	}
	var frame streamFramePatcher
	if err := common.UnmarshalJsonStr(data, &frame); err != nil {
		return data, nil
	}
	if len(frame.Choices) == 0 {
		return data, nil
	}
	var parsed dto.ChatCompletionsStreamResponse
	if common.UnmarshalJsonStr(data, &parsed) == nil {
		for index := range parsed.Choices {
			if len(parsed.Choices[index].Delta.ToolCalls) > 0 {
				state.disabled = true
				return data, nil
			}
		}
	}
	if state.recovery == nil {
		state.recovery = relayconvert.NewRecoverStreamToolCalls()
	}
	changed := false
	kept := frame.Choices[:0]
	for index := range frame.Choices {
		choice := frame.Choices[index]
		text := ""
		if choice.Delta.Content != nil {
			text = *choice.Delta.Content
		}
		keptText, calls := state.recovery.Push(choice.Index, text, time.Now())
		if keptText == text && len(calls) == 0 {
			kept = append(kept, choice)
			continue
		}
		changed = true
		if keptText == "" {
			choice.Delta.Content = nil
		} else {
			choice.Delta.Content = &keptText
		}
		if len(calls) > 0 {
			for callIndex := range calls {
				calls[callIndex].SetIndex(callIndex)
			}
			choice.Delta.ToolCalls = append(choice.Delta.ToolCalls, calls...)
			reason := "tool_calls"
			choice.Finish = &reason
		}
		if choice.Delta.Content == nil && len(choice.Delta.ToolCalls) == 0 {
			// The whole delta was the start of a call that has not closed yet.
			continue
		}
		kept = append(kept, choice)
	}
	if !changed {
		return data, nil
	}
	frame.Choices = kept
	if len(frame.Choices) == 0 {
		return "", nil
	}
	encoded, err := common.Marshal(frame)
	if err != nil {
		return data, nil
	}
	return string(encoded), nil
}

// takeFlush answers the text still held for an unterminated tag in each choice
// and stops the recovery. It runs once, though the lane may offer a flush on
// every closing frame.
func (state *streamToolRecovery) takeFlush() map[int]string {
	if state == nil || state.disabled || state.recovery == nil {
		return nil
	}
	held := state.recovery.Flush()
	state.disabled = true
	return held
}
