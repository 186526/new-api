package claudemessages

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	sharedopenai "github.com/186526/new-api/relaykit/relayconvert/internal/shared/openai"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

func StreamResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.ChatCompletionsStreamResponse {
	var response dto.ChatCompletionsStreamResponse
	response.Object = "chat.completion.chunk"
	response.Model = claudeResponse.Model
	response.Choices = make([]dto.ChatCompletionsStreamResponseChoice, 0)
	tools := make([]dto.ToolCallResponse, 0)
	fcIdx := 0
	if claudeResponse.Index != nil {
		fcIdx = *claudeResponse.Index
	}
	var choice dto.ChatCompletionsStreamResponseChoice
	if claudeResponse.Type == "message_start" {
		if claudeResponse.Message != nil {
			response.Id = claudeResponse.Message.Id
			response.Model = claudeResponse.Message.Model
		}
		choice.Delta.SetContentString("")
		choice.Delta.Role = "assistant"
	} else if claudeResponse.Type == "content_block_start" {
		if claudeResponse.ContentBlock != nil {
			if claudeResponse.ContentBlock.Type == "text" && claudeResponse.ContentBlock.Text != nil {
				choice.Delta.SetContentString(*claudeResponse.ContentBlock.Text)
				annotations, err := claudeCitationsToChat(claudeResponse.ContentBlock.Citations, *claudeResponse.ContentBlock.Text, 0)
				if err == nil {
					choice.Delta.Annotations, _ = marshalChatAnnotations(annotations)
				}
			}
			if claudeResponse.ContentBlock.Type == "thinking" {
				if claudeResponse.ContentBlock.Thinking == nil || *claudeResponse.ContentBlock.Thinking == "" {
					return nil
				}
				choice.Delta.ReasoningContent = claudeResponse.ContentBlock.Thinking
			}
			if claudeResponse.ContentBlock.Type == "tool_use" {
				tools = append(tools, dto.ToolCallResponse{
					Index: kitutil.GetPointer(fcIdx),
					ID:    claudeResponse.ContentBlock.Id,
					Type:  "function",
					Function: dto.FunctionResponse{
						Name:      claudeResponse.ContentBlock.Name,
						Arguments: "",
					},
				})
			}
		} else {
			return nil
		}
	} else if claudeResponse.Type == "content_block_delta" {
		if claudeResponse.Delta != nil {
			choice.Delta.Content = claudeResponse.Delta.Text
			switch claudeResponse.Delta.Type {
			case "input_json_delta":
				if claudeResponse.Delta.PartialJson == nil {
					return nil
				}
				tools = append(tools, dto.ToolCallResponse{
					Type:  "function",
					Index: kitutil.GetPointer(fcIdx),
					Function: dto.FunctionResponse{
						Arguments: *claudeResponse.Delta.PartialJson,
					},
				})
			case "signature_delta":
				return nil
			case "thinking_delta":
				choice.Delta.ReasoningContent = claudeResponse.Delta.Thinking
			case "citations_delta":
				if len(claudeResponse.Delta.Citation) > 0 {
					raw, _ := kitutil.Marshal([]json.RawMessage{claudeResponse.Delta.Citation})
					annotations, err := claudeCitationsToChat(raw, "", 0)
					if err == nil {
						choice.Delta.Annotations, _ = marshalChatAnnotations(annotations)
					}
				}
			}
		}
	} else if claudeResponse.Type == "message_delta" {
		if claudeResponse.Delta == nil || claudeResponse.Delta.StopReason == nil {
			return nil
		}
		finishReason := StopReasonClaudeToOpenAI(*claudeResponse.Delta.StopReason)
		if finishReason == "" || finishReason == "null" {
			return nil
		}
		choice.FinishReason = &finishReason
	} else {
		return nil
	}
	if len(tools) > 0 {
		choice.Delta.Content = nil
		choice.Delta.ToolCalls = tools
	}
	response.Choices = append(response.Choices, choice)

	return &response
}

type claudeToolBlock struct {
	index     int
	id, name  string
	arguments strings.Builder
}

// ClaudeToChatStreamState translates Anthropic content block indexes into the
// independent, dense index space used by Chat Completions tool_calls. Text and
// thinking blocks therefore do not create holes in the downstream tool array.
type ClaudeToChatStreamState struct {
	reasoning               streamReasoning
	usage                   *dto.Usage
	openTools               map[int]*claudeToolBlock
	toolBytes               int
	invalidTool             bool
	blockTypeByContentBlock map[int]string
	nextToolIndex           int
	hasOutput               bool
	finished                bool
}

func (s *ClaudeToChatStreamState) HasOutput() bool {
	return s.hasOutput
}

func NewClaudeToChatStreamState() *ClaudeToChatStreamState {
	return &ClaudeToChatStreamState{}
}

func (s *ClaudeToChatStreamState) ConvertChunk(claudeResponse *dto.ClaudeResponse) (*dto.ChatCompletionsStreamResponse, error) {
	if s == nil {
		return nil, fmt.Errorf("Claude-to-Chat stream state is required")
	}
	if claudeResponse == nil {
		return nil, nil
	}
	if s.finished {
		// A nil error tells the host it can commit the input block to usage.
		if claudeResponse.Type == "content_block_start" || claudeResponse.Type == "content_block_delta" {
			return nil, fmt.Errorf("Claude content block received after message completion")
		}
		return nil, nil
	}
	if s.blockTypeByContentBlock == nil {
		s.blockTypeByContentBlock = make(map[int]string)
	}

	s.reasoning.observe(claudeResponse)
	converted := *claudeResponse
	switch claudeResponse.Type {
	case "error":
		s.invalidTool = true
		s.finished = true
		return nil, nil
	case "message_stop":
		// Some compatible upstreams omit the final message_delta. Only an
		// explicit stop can close the stream, never EOF or a partial tool.
		s.finished = true
		if !s.hasOutput {
			return nil, nil
		}
		reason := "end_turn"
		if s.nextToolIndex > 0 {
			reason = "tool_use"
		}
		converted.Type = "message_delta"
		converted.Delta = &dto.ClaudeMediaMessage{StopReason: &reason}
	case "content_block_start":
		if claudeResponse.ContentBlock == nil {
			break
		}
		blockType := strings.TrimSpace(claudeResponse.ContentBlock.Type)
		if blockType == "" {
			break
		}
		if claudeResponse.Index == nil {
			return nil, fmt.Errorf("Claude content block stream start is missing index")
		}
		contentBlockIndex := *claudeResponse.Index
		s.blockTypeByContentBlock[contentBlockIndex] = blockType
		if blockType != "tool_use" {
			if isClaudeHostedToolStreamBlock(blockType) {
				return nil, nil
			}
			break
		}
		// Upstream may repeat a start frame. Keep its dense index and the
		// arguments accumulated so far. A conflicting identity cannot finish.
		id := strings.TrimSpace(claudeResponse.ContentBlock.Id)
		name := strings.TrimSpace(claudeResponse.ContentBlock.Name)
		if s.openTools == nil {
			s.openTools = make(map[int]*claudeToolBlock)
		}
		tool := s.openTools[contentBlockIndex]
		if tool == nil {
			tool = &claudeToolBlock{index: s.nextToolIndex, id: id, name: name}
			s.nextToolIndex++
			s.openTools[contentBlockIndex] = tool
		}
		if id == "" || name == "" || tool.id != id || tool.name != name {
			s.invalidTool = true
		}
		converted.Index = kitutil.GetPointer(tool.index)
	case "content_block_delta":
		if claudeResponse.Delta == nil || claudeResponse.Delta.Type != "input_json_delta" {
			break
		}
		if claudeResponse.Index == nil {
			return nil, fmt.Errorf("Claude tool-use stream delta is missing content block index")
		}
		if claudeResponse.Delta.PartialJson == nil {
			return nil, fmt.Errorf("Claude tool-use stream delta is missing partial JSON")
		}
		contentBlockIndex := *claudeResponse.Index
		tool, exists := s.openTools[contentBlockIndex]
		if !exists {
			if isClaudeHostedToolStreamBlock(s.blockTypeByContentBlock[contentBlockIndex]) {
				return nil, nil
			}
			return nil, fmt.Errorf("Claude tool-use stream delta references unknown content block index %d", contentBlockIndex)
		}
		args := *claudeResponse.Delta.PartialJson
		if len(args) > sharedopenai.MaxToolCallBufferBytes-s.toolBytes {
			return nil, fmt.Errorf("Claude tool call arguments exceed the buffer limit")
		}
		s.toolBytes += len(args)
		tool.arguments.WriteString(args)
		converted.Index = kitutil.GetPointer(tool.index)
	case "content_block_stop":
		if claudeResponse.Index != nil {
			index := *claudeResponse.Index
			delete(s.blockTypeByContentBlock, index)
			if tool := s.openTools[index]; tool != nil {
				if tool.arguments.Len() > 0 && !sharedopenai.IsToolArgumentObject(tool.arguments.String()) {
					s.invalidTool = true
				}
				s.reasoning.rememberTool(tool)
				s.toolBytes -= tool.arguments.Len()
				delete(s.openTools, index)
			}
		}
	}

	chunk := StreamResponseClaude2OpenAI(&converted)
	if chunk != nil {
		for _, choice := range chunk.Choices {
			delta := choice.Delta
			s.hasOutput = s.hasOutput || delta.GetContentString() != "" || delta.GetReasoningContent() != "" || len(delta.ToolCalls) > 0
			if choice.FinishReason != nil {
				s.finished = true
				if *choice.FinishReason == "tool_calls" && (s.nextToolIndex == 0 || s.invalidTool || len(s.openTools) > 0) {
					return nil, nil
				}
			}
		}
	}
	return chunk, nil
}

func isClaudeHostedToolStreamBlock(blockType string) bool {
	switch blockType {
	case "server_tool_use", "mcp_tool_use", "web_search_tool_result", "mcp_tool_result", "code_execution_tool_result", "web_fetch_tool_result":
		return true
	default:
		return false
	}
}

func (s *ClaudeToChatStreamState) StreamUsage() *dto.Usage {
	if s == nil {
		return nil
	}
	return s.usage
}

// SetStreamUsage replaces the accumulated usage; nil clears it.
func (s *ClaudeToChatStreamState) SetStreamUsage(usage *dto.Usage) {
	if s == nil {
		return
	}
	s.usage = usage
}

func (s *ClaudeToChatStreamState) HasIncompleteTool() bool {
	return s.invalidTool || len(s.openTools) > 0
}
