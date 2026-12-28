package claudemessages

import (
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/internal/carry"
)

// Keep only closed thinking blocks and the tool identities needed to bind
// them to the Chat turn. The next upstream attempt has a fresh converter.
type streamReasoning struct {
	blocks  []dto.ClaudeMediaMessage
	calls   []dto.ToolCallRequest
	active  *thinkingBlock
	size    int
	invalid bool
}

type thinkingBlock struct {
	index           int
	redacted        string
	text, signature strings.Builder
}

func (state *streamReasoning) reserve(size int) bool {
	if state.invalid || size > carry.MaxCarrierBytes-state.size {
		*state = streamReasoning{invalid: true}
		return false
	}
	state.size += size
	return true
}

func (state *streamReasoning) observe(event *dto.ClaudeResponse) {
	if state.invalid || event.Index == nil {
		return
	}
	index := *event.Index
	switch event.Type {
	case "content_block_start":
		block := event.ContentBlock
		if block == nil {
			return
		}
		if block.Type != "thinking" && block.Type != "redacted_thinking" {
			return
		}
		if state.active != nil {
			state.invalid = true
			return
		}
		if block.Type == "redacted_thinking" {
			if block.Data != "" && state.reserve(len(block.Data)+32) {
				state.active = &thinkingBlock{index: index, redacted: block.Data}
			}
			return
		}
		state.active = &thinkingBlock{index: index}
		state.append(block)
	case "content_block_delta":
		if state.active != nil && state.active.index == index && event.Delta != nil {
			state.append(event.Delta)
		}
	case "content_block_stop":
		block := state.active
		if block == nil || block.index != index {
			return
		}
		if block.redacted != "" {
			state.blocks = append(state.blocks, dto.ClaudeMediaMessage{Type: "redacted_thinking", Data: block.redacted})
		} else if block.signature.Len() > 0 && state.reserve(48) {
			text := block.text.String()
			state.blocks = append(state.blocks, dto.ClaudeMediaMessage{Type: "thinking", Thinking: &text, Signature: block.signature.String()})
		}
		state.active = nil
	}
}

func (state *streamReasoning) append(delta *dto.ClaudeMediaMessage) {
	if delta.Thinking != nil && state.reserve(len(*delta.Thinking)) {
		state.active.text.WriteString(*delta.Thinking)
	}
	if delta.Signature != "" && state.reserve(len(delta.Signature)) {
		state.active.signature.WriteString(delta.Signature)
	}
}

func (state *streamReasoning) rememberTool(tool *claudeToolBlock) {
	if len(state.blocks) == 0 || !state.reserve(tool.arguments.Len()+len(tool.id)+len(tool.name)+32) {
		return
	}
	if tool.index != len(state.calls) {
		state.invalid = true
		return
	}
	state.calls = append(state.calls, dto.ToolCallRequest{ID: tool.id, Type: "function", Function: dto.FunctionRequest{Name: tool.name, Arguments: tool.arguments.String()}})
}

// ReasoningTurn returns the two views only after a valid Chat terminal.
func (state *ClaudeToChatStreamState) ReasoningTurn() (*dto.ClaudeResponse, *dto.OpenAITextResponse) {
	reasoning := &state.reasoning
	if !state.finished || state.HasIncompleteTool() || reasoning.invalid || reasoning.active != nil || len(reasoning.blocks) == 0 || state.nextToolIndex != len(reasoning.calls) {
		return nil, nil
	}
	message := dto.Message{Role: "assistant"}
	if len(reasoning.calls) > 0 {
		message.SetToolCalls(reasoning.calls)
	}
	return &dto.ClaudeResponse{Content: reasoning.blocks}, &dto.OpenAITextResponse{Choices: []dto.OpenAITextResponseChoice{{Message: message}}}
}
