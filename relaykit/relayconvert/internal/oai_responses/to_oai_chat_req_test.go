package oairesponses

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesRequestToChatCompletionsRequestInstructionsAndScalarInput(t *testing.T) {
	stream := true
	temperature := 0.0
	topP := 0.9
	maxOutputTokens := uint(128)
	parallelToolCalls := true

	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model:                "gpt-test",
		Instructions:         mustRawMessage(t, "system rules"),
		Input:                mustRawMessage(t, "hello"),
		Stream:               &stream,
		StreamOptions:        &dto.StreamOptions{IncludeUsage: true},
		MaxOutputTokens:      &maxOutputTokens,
		Temperature:          &temperature,
		TopP:                 &topP,
		User:                 mustRawMessage(t, "user-1"),
		Store:                mustRawMessage(t, false),
		Metadata:             mustRawMessage(t, map[string]any{"trace": "abc"}),
		ParallelToolCalls:    mustRawMessage(t, parallelToolCalls),
		PromptCacheKey:       mustRawMessage(t, "cache-key"),
		PromptCacheRetention: mustRawMessage(t, "24h"),
		Reasoning:            &dto.Reasoning{Effort: "medium"},
	})
	require.NoError(t, err)

	assert.Equal(t, "gpt-test", got.Model)
	require.Len(t, got.Messages, 2)
	assert.Equal(t, dto.Message{Role: "system", Content: "system rules"}, got.Messages[0])
	assert.Equal(t, dto.Message{Role: "user", Content: "hello"}, got.Messages[1])
	assert.Same(t, &stream, got.Stream)
	require.NotNil(t, got.StreamOptions)
	assert.True(t, got.StreamOptions.IncludeUsage)
	assert.Equal(t, maxOutputTokens, lo.FromPtr(got.MaxCompletionTokens))
	assert.Equal(t, 0.0, lo.FromPtr(got.Temperature))
	assert.Equal(t, 0.9, lo.FromPtr(got.TopP))
	assert.True(t, lo.FromPtr(got.ParallelTooCalls))
	assert.Equal(t, "cache-key", got.PromptCacheKey)
	assert.Equal(t, "medium", got.ReasoningEffort)
	assert.Equal(t, `"user-1"`, string(got.User))
	assert.Equal(t, `false`, string(got.Store))
	assert.Equal(t, "abc", gjson.GetBytes(got.Metadata, "trace").String())
}

func TestResponsesRequestToChatCompletionsRequestPreservesQwenThinkingBudget(t *testing.T) {
	tests := []struct {
		name   string
		budget json.RawMessage
		want   int64
	}{
		{name: "positive budget", budget: json.RawMessage(`128`), want: 128},
		{name: "zero budget", budget: json.RawMessage(`0`), want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
				Model:          "qwen-plus",
				Input:          mustRawMessage(t, "hello"),
				EnableThinking: json.RawMessage(`true`),
				ThinkingBudget: tt.budget,
			})
			require.NoError(t, err)
			assert.Equal(t, tt.budget, got.ThinkingBudget)

			encoded, err := kitutil.Marshal(got)
			require.NoError(t, err)

			assert.True(t, gjson.GetBytes(encoded, "enable_thinking").Bool())
			value := gjson.GetBytes(encoded, "thinking_budget")
			assert.True(t, value.Exists())
			assert.Equal(t, tt.want, value.Int())
		})
	}
}

func TestResponsesRequestToChatCompletionsRequestMultimodalInput(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{"type": "input_text", "text": "look"},
					{"type": "input_image", "image_url": "https://example.test/a.png", "detail": "low"},
					{"type": "input_file", "file_id": "file_1", "filename": "a.txt"},
					{"type": "input_audio", "input_audio": map[string]any{"data": "abc", "format": "wav"}},
					{"type": "input_video", "video_url": map[string]any{"url": "https://example.test/v.mp4"}},
				},
			},
		}),
	})
	require.NoError(t, err)

	require.Len(t, got.Messages, 1)
	assert.Equal(t, "user", got.Messages[0].Role)
	parts := got.Messages[0].ParseContent()
	require.Len(t, parts, 5)
	assert.Equal(t, dto.ContentTypeText, parts[0].Type)
	assert.Equal(t, "look", parts[0].Text)
	assert.Equal(t, dto.ContentTypeImageURL, parts[1].Type)
	assert.Equal(t, "https://example.test/a.png", parts[1].GetImageMedia().Url)
	assert.Equal(t, dto.ContentTypeFile, parts[2].Type)
	assert.Equal(t, "file_1", parts[2].GetFile().FileId)
	assert.Equal(t, dto.ContentTypeInputAudio, parts[3].Type)
	assert.Equal(t, "wav", parts[3].GetInputAudio().Format)
	assert.Equal(t, dto.ContentTypeVideoUrl, parts[4].Type)
	assert.Equal(t, "https://example.test/v.mp4", parts[4].GetVideoUrl().Url)
}

func TestResponsesRequestToChatCompletionsRequestAssistantTextAndFunctionCallCoexist(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, []map[string]any{
			{
				"role": "assistant",
				"content": []map[string]any{
					{"type": "output_text", "text": "I will call."},
				},
			},
			{
				"type":      "function_call",
				"call_id":   "call_1",
				"name":      "lookup",
				"arguments": map[string]any{"q": "x"},
			},
			{
				"type":    "function_call_output",
				"call_id": "call_1",
				"output":  map[string]any{"ok": true},
			},
		}),
	})
	require.NoError(t, err)

	require.Len(t, got.Messages, 2)
	assert.Equal(t, "assistant", got.Messages[0].Role)
	assert.Equal(t, "I will call.", got.Messages[0].StringContent())
	toolCalls := got.Messages[0].ParseToolCalls()
	require.Len(t, toolCalls, 1)
	assert.Equal(t, "call_1", toolCalls[0].ID)
	assert.Equal(t, "function", toolCalls[0].Type)
	assert.Equal(t, "lookup", toolCalls[0].Function.Name)
	assert.JSONEq(t, `{"q":"x"}`, toolCalls[0].Function.Arguments)
	assert.Equal(t, "tool", got.Messages[1].Role)
	assert.Equal(t, "call_1", got.Messages[1].ToolCallId)
	assert.JSONEq(t, `{"ok":true}`, got.Messages[1].StringContent())
}

func TestResponsesRequestToChatCompletionsRequestOnlyFunctionCallCreatesAssistant(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, []map[string]any{
			{
				"type":      "function_call",
				"call_id":   "call_1",
				"name":      "lookup",
				"arguments": `{"q":"x"}`,
			},
		}),
	})
	require.NoError(t, err)

	require.Len(t, got.Messages, 1)
	assert.Equal(t, "assistant", got.Messages[0].Role)
	assert.Nil(t, got.Messages[0].Content)
	toolCalls := got.Messages[0].ParseToolCalls()
	require.Len(t, toolCalls, 1)
	assert.Equal(t, `{"q":"x"}`, toolCalls[0].Function.Arguments)
}

func TestResponsesRequestToChatCompletionsRequestToolsToolChoiceAndTextFormat(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, "hello"),
		Tools: mustRawMessage(t, []map[string]any{
			{
				"type":        "function",
				"name":        "lookup",
				"description": "Lookup data",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"q": map[string]any{"type": "string"},
					},
				},
			},
		}),
		ToolChoice: mustRawMessage(t, map[string]any{
			"type": "function",
			"name": "lookup",
		}),
		Text: mustRawMessage(t, map[string]any{
			"format": map[string]any{
				"type":   "json_schema",
				"name":   "answer",
				"schema": map[string]any{"type": "object"},
				"strict": true,
			},
		}),
	})
	require.NoError(t, err)

	require.Len(t, got.Tools, 1)
	assert.Equal(t, "function", got.Tools[0].Type)
	assert.Equal(t, "lookup", got.Tools[0].Function.Name)
	assert.Equal(t, "Lookup data", got.Tools[0].Function.Description)
	assert.Equal(t, "object", gjson.GetBytes(got.Tools[0].Function.Parameters, "type").String())
	assert.Equal(t, map[string]any{
		"type": "function",
		"function": map[string]any{
			"name": "lookup",
		},
	}, got.ToolChoice)
	require.NotNil(t, got.ResponseFormat)
	assert.Equal(t, "json_schema", got.ResponseFormat.Type)
	assert.Equal(t, `{"name":"answer","schema":{"type":"object"},"strict":true}`, string(got.ResponseFormat.JsonSchema))
}

// Chat's response_format.json_schema object has no "type" member; an upstream
// that validates it strictly, such as Mistral, rejects the extra member with
// 422 and the retry loop turns that into a 500.
func TestResponsesRequestToChatCompletionsRequestJSONSchemaDropsInnerType(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, "hello"),
		Text: json.RawMessage(`{"format":{"type":"json_schema","name":"answer","strict":true,` +
			`"description":"the answer","schema":{"type":"object","properties":{"b":{"type":"string"},"a":{"type":"string"}}}}}`),
	})
	require.NoError(t, err)

	encoded, err := kitutil.Marshal(got)
	require.NoError(t, err)
	assert.Equal(t, `{"description":"the answer","name":"answer",`+
		`"schema":{"type":"object","properties":{"b":{"type":"string"},"a":{"type":"string"}}},"strict":true}`,
		gjson.GetBytes(encoded, "response_format.json_schema").Raw)
	assert.False(t, gjson.GetBytes(encoded, "response_format.json_schema.type").Exists())
	assert.Equal(t, "json_schema", gjson.GetBytes(encoded, "response_format.type").String())
}

func TestResponsesRequestToChatCompletionsRequestJSONObjectFormatIsUnchanged(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, "hello"),
		Text:  mustRawMessage(t, map[string]any{"format": map[string]any{"type": "json_object"}}),
	})
	require.NoError(t, err)

	encoded, err := kitutil.Marshal(got)
	require.NoError(t, err)
	assert.Equal(t, `{"type":"json_object"}`, gjson.GetBytes(encoded, "response_format").Raw)
}

// text is what a Chat upstream returns when response_format is absent, and
// some OpenAI-compatible upstreams reject an explicit {"type":"text"}.
func TestResponsesRequestToChatCompletionsRequestTextFormatOmitsResponseFormat(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, "hello"),
		Text:  mustRawMessage(t, map[string]any{"format": map[string]any{"type": "text"}}),
	})
	require.NoError(t, err)

	assert.Nil(t, got.ResponseFormat)
	encoded, err := kitutil.Marshal(got)
	require.NoError(t, err)
	assert.False(t, gjson.GetBytes(encoded, "response_format").Exists())
}

func TestResponsesRequestToChatCompletionsRequestEncodesCustomToolHistoryAsFunction(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, []map[string]any{
			{
				"type":    "custom_tool_call",
				"call_id": "call_custom",
				"name":    "exec",
				"input":   "echo \"hi\" && ls",
			},
			{
				"type":    "custom_tool_call_output",
				"call_id": "call_custom",
				"output":  "hi",
			},
		}),
	})
	require.NoError(t, err)

	require.Len(t, got.Messages, 2)
	toolCalls := got.Messages[0].ParseToolCalls()
	require.Len(t, toolCalls, 1)
	assert.Equal(t, "function", toolCalls[0].Type)
	assert.Equal(t, "call_custom", toolCalls[0].ID)
	assert.Equal(t, "exec", toolCalls[0].Function.Name)
	assert.Equal(t, `echo "hi" && ls`, gjson.Get(toolCalls[0].Function.Arguments, "input").String())
	assert.Empty(t, toolCalls[0].Custom)
	assert.Equal(t, dto.Message{Role: "tool", ToolCallId: "call_custom", Content: "hi"}, got.Messages[1])
}

func TestResponsesRequestToChatCompletionsRequestRejectsNamelessCustomToolCall(t *testing.T) {
	_, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, []map[string]any{
			{"type": "custom_tool_call", "call_id": "call_custom", "input": "ls"},
		}),
	})
	require.ErrorContains(t, err, "custom_tool_call item is missing name")
}

func TestResponsesRequestToChatCompletionsRequestRejectsStatefulFields(t *testing.T) {
	tests := []struct {
		name string
		req  *dto.OpenAIResponsesRequest
		want string
	}{
		{
			name: "conversation",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Conversation: mustRawMessage(t, "conv_1")},
			want: "conversation",
		},
		{
			name: "previous response",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", PreviousResponseID: "resp_1"},
			want: "previous_response_id",
		},
		{
			name: "prompt",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Prompt: mustRawMessage(t, map[string]any{"id": "pmpt_1"})},
			want: "prompt",
		},
		{
			name: "context management",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", ContextManagement: mustRawMessage(t, map[string]any{"type": "auto"})},
			want: "context_management",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ResponsesRequestToChatCompletionsRequest(context.Background(), tt.req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.Contains(t, err.Error(), "stateful fields")
		})
	}
}

func TestResponsesRequestToChatCompletionsRequestPreservesPenalties(t *testing.T) {
	tests := []struct {
		name          string
		frequencyRaw  json.RawMessage
		frequencyWant *float64
		presenceRaw   json.RawMessage
		presenceWant  *float64
	}{
		{
			name:          "positive values",
			frequencyRaw:  json.RawMessage(`0.5`),
			frequencyWant: lo.ToPtr(0.5),
			presenceRaw:   json.RawMessage(`1.5`),
			presenceWant:  lo.ToPtr(1.5),
		},
		{
			name:          "explicit zero values",
			frequencyRaw:  json.RawMessage(`0.0`),
			frequencyWant: lo.ToPtr(0.0),
			presenceRaw:   json.RawMessage(`0.0`),
			presenceWant:  lo.ToPtr(0.0),
		},
		{
			name:         "unset stays nil",
			frequencyRaw: nil,
			presenceRaw:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
				Model:            "gpt-test",
				Input:            mustRawMessage(t, "hello"),
				FrequencyPenalty: tt.frequencyRaw,
				PresencePenalty:  tt.presenceRaw,
			})
			require.NoError(t, err)

			assert.Equal(t, tt.frequencyWant, got.FrequencyPenalty)
			assert.Equal(t, tt.presenceWant, got.PresencePenalty)
		})
	}
}

func TestResponsesRequestToChatCompletionsRequestRejectsMalformedPenalty(t *testing.T) {
	_, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model:            "gpt-test",
		Input:            mustRawMessage(t, "hello"),
		FrequencyPenalty: json.RawMessage(`"not-a-number"`),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "frequency_penalty")
}

func TestResponsesRequestToChatCompletionsRequestToolOutputContentParts(t *testing.T) {
	const dataURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	imagePart := map[string]any{"type": "input_image", "image_url": dataURL}

	tests := []struct {
		name        string
		output      any
		wantContent string
		jsonContent bool
		wantMedia   []string
	}{
		{
			name:        "text and image keep text on tool message",
			output:      []any{map[string]any{"type": "input_text", "text": "screenshot taken"}, imagePart},
			wantContent: "screenshot taken",
			wantMedia:   []string{dto.ContentTypeImageURL},
		},
		{
			name:        "image only uses placeholder",
			output:      []any{imagePart},
			wantContent: "[image]",
			wantMedia:   []string{dto.ContentTypeImageURL},
		},
		{
			name:        "mixed media dedupes placeholder labels",
			output:      []any{imagePart, map[string]any{"type": "input_file", "file_id": "file_1"}, imagePart},
			wantContent: "[image] [file]",
			wantMedia:   []string{dto.ContentTypeImageURL, dto.ContentTypeFile, dto.ContentTypeImageURL},
		},
		{
			name: "text parts join with newline",
			output: []any{
				map[string]any{"type": "input_text", "text": "first"},
				map[string]any{"type": "output_text", "text": ""},
				map[string]any{"type": "text", "text": "second"},
			},
			wantContent: "first\nsecond",
		},
		{
			name:        "string passes through",
			output:      "done",
			wantContent: "done",
		},
		{
			name:        "object stays json",
			output:      map[string]any{"ok": true},
			wantContent: `{"ok":true}`,
			jsonContent: true,
		},
		{
			name:        "plain array stays json",
			output:      []any{1, 2},
			wantContent: `[1,2]`,
			jsonContent: true,
		},
		{
			name:        "unknown part keeps whole array",
			output:      []any{imagePart, map[string]any{"type": "refusal", "refusal": "no"}},
			wantContent: `[{"type":"input_image","image_url":"` + dataURL + `"},{"type":"refusal","refusal":"no"}]`,
			jsonContent: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
				Model: "gpt-test",
				Input: mustRawMessage(t, []map[string]any{
					{"type": "function_call", "call_id": "call_1", "name": "view_image", "arguments": "{}"},
					{"type": "function_call_output", "call_id": "call_1", "output": tt.output},
					{"role": "user", "content": "next"},
				}),
			})
			require.NoError(t, err)

			wantLen := 3
			if tt.wantMedia != nil {
				wantLen = 4
			}
			require.Len(t, got.Messages, wantLen)
			assert.Equal(t, "tool", got.Messages[1].Role)
			assert.Equal(t, "call_1", got.Messages[1].ToolCallId)
			if tt.jsonContent {
				assert.JSONEq(t, tt.wantContent, got.Messages[1].StringContent())
			} else {
				assert.Equal(t, tt.wantContent, got.Messages[1].StringContent())
			}
			assert.Equal(t, dto.Message{Role: "user", Content: "next"}, got.Messages[wantLen-1])
			if tt.wantMedia == nil {
				return
			}

			assert.Equal(t, "user", got.Messages[2].Role)
			parts := got.Messages[2].ParseContent()
			require.Len(t, parts, len(tt.wantMedia))
			for i, wantType := range tt.wantMedia {
				assert.Equal(t, wantType, parts[i].Type)
			}
			require.NotNil(t, parts[0].GetImageMedia())
			assert.Equal(t, dataURL, parts[0].GetImageMedia().Url)
		})
	}
}

func TestResponsesRequestToChatCompletionsRequestHoistsToolOutputMediaAfterToolBatch(t *testing.T) {
	const dataURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	imageOutput := []any{map[string]any{"type": "input_image", "image_url": dataURL}}

	t.Run("parallel outputs stay contiguous", func(t *testing.T) {
		got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
			Model: "gpt-test",
			Input: mustRawMessage(t, []map[string]any{
				{"type": "function_call", "call_id": "call_1", "name": "screenshot", "arguments": "{}"},
				{"type": "function_call", "call_id": "call_2", "name": "read_file", "arguments": "{}"},
				{"type": "function_call_output", "call_id": "call_1", "output": imageOutput},
				{"type": "function_call_output", "call_id": "call_2", "output": "file contents"},
				{"role": "user", "content": "what do you see?"},
			}),
		})
		require.NoError(t, err)

		require.Len(t, got.Messages, 5)
		assert.Equal(t, "assistant", got.Messages[0].Role)
		assert.Len(t, got.Messages[0].ParseToolCalls(), 2)
		assert.Equal(t, dto.Message{Role: "tool", ToolCallId: "call_1", Content: "[image]"}, got.Messages[1])
		assert.Equal(t, dto.Message{Role: "tool", ToolCallId: "call_2", Content: "file contents"}, got.Messages[2])
		assert.Equal(t, "user", got.Messages[3].Role)
		parts := got.Messages[3].ParseContent()
		require.Len(t, parts, 1)
		assert.Equal(t, dto.ContentTypeImageURL, parts[0].Type)
		assert.Equal(t, dto.Message{Role: "user", Content: "what do you see?"}, got.Messages[4])
	})

	t.Run("custom tool outputs stay in the same batch", func(t *testing.T) {
		got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
			Model: "gpt-test",
			Input: mustRawMessage(t, []map[string]any{
				{"type": "function_call", "call_id": "call_1", "name": "screenshot", "arguments": "{}"},
				{"type": "custom_tool_call", "call_id": "call_2", "name": "exec", "input": "ls"},
				{"type": "function_call_output", "call_id": "call_1", "output": imageOutput},
				{"type": "custom_tool_call_output", "call_id": "call_2", "output": "file.txt"},
			}),
		})
		require.NoError(t, err)

		require.Len(t, got.Messages, 4)
		assert.Len(t, got.Messages[0].ParseToolCalls(), 2)
		assert.Equal(t, dto.Message{Role: "tool", ToolCallId: "call_1", Content: "[image]"}, got.Messages[1])
		assert.Equal(t, dto.Message{Role: "tool", ToolCallId: "call_2", Content: "file.txt"}, got.Messages[2])
		assert.Equal(t, "user", got.Messages[3].Role)
	})

	t.Run("trailing output flushes media at end of input", func(t *testing.T) {
		got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
			Model: "gpt-test",
			Input: mustRawMessage(t, []map[string]any{
				{"type": "function_call", "call_id": "call_1", "name": "screenshot", "arguments": "{}"},
				{"type": "function_call_output", "call_id": "call_1", "output": imageOutput},
			}),
		})
		require.NoError(t, err)

		require.Len(t, got.Messages, 3)
		assert.Equal(t, dto.Message{Role: "tool", ToolCallId: "call_1", Content: "[image]"}, got.Messages[1])
		assert.Equal(t, "user", got.Messages[2].Role)
		parts := got.Messages[2].ParseContent()
		require.Len(t, parts, 1)
		require.NotNil(t, parts[0].GetImageMedia())
		assert.Equal(t, dataURL, parts[0].GetImageMedia().Url)
	})
}

func TestResponsesRequestToChatCompletionsRequestDeveloperRoleBecomesSystem(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, []map[string]any{
			{"role": "developer", "content": "be brief"},
			{"role": "user", "content": "hello"},
		}),
	})
	require.NoError(t, err)

	require.Len(t, got.Messages, 2)
	assert.Equal(t, dto.Message{Role: "system", Content: "be brief"}, got.Messages[0])
	assert.Equal(t, dto.Message{Role: "user", Content: "hello"}, got.Messages[1])
}

func TestResponsesRequestToChatCompletionsRequestDropsEmptyTurns(t *testing.T) {
	tests := []struct {
		name  string
		input []map[string]any
	}{
		{name: "null content", input: []map[string]any{{"role": "user", "content": nil}}},
		{name: "empty string content", input: []map[string]any{{"role": "user", "content": "   "}}},
		{name: "empty part array", input: []map[string]any{{"role": "user", "content": []any{}}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
				Model: "gpt-test",
				Input: mustRawMessage(t, []map[string]any{
					{"role": "user", "content": "before"},
					tt.input[0],
					{"role": "user", "content": "after"},
				}),
			})
			require.NoError(t, err)

			require.Len(t, got.Messages, 2)
			assert.Equal(t, "before", got.Messages[0].StringContent())
			assert.Equal(t, "after", got.Messages[1].StringContent())
		})
	}
}

func TestResponsesRequestToChatCompletionsRequestKeepsToolTurnOrder(t *testing.T) {
	t.Run("assistant text item merges into the tool message", func(t *testing.T) {
		got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
			Model: "gpt-test",
			Input: mustRawMessage(t, []map[string]any{
				{"role": "user", "content": "look it up"},
				{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "I will call."}}},
				{"type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": `{"q":"x"}`},
				{"type": "function_call_output", "call_id": "call_1", "output": "result"},
			}),
		})
		require.NoError(t, err)

		require.Len(t, got.Messages, 3)
		assert.Equal(t, "user", got.Messages[0].Role)
		assert.Equal(t, "assistant", got.Messages[1].Role)
		assert.Equal(t, "I will call.", got.Messages[1].StringContent())
		assert.Len(t, got.Messages[1].ParseToolCalls(), 1)
		assert.Equal(t, "tool", got.Messages[2].Role)
		assert.Equal(t, "call_1", got.Messages[2].ToolCallId)
	})

	t.Run("tool messages stay directly after their assistant", func(t *testing.T) {
		got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
			Model: "gpt-test",
			Input: mustRawMessage(t, []map[string]any{
				{"type": "function_call", "call_id": "call_1", "name": "a", "arguments": `{}`},
				{"type": "function_call", "call_id": "call_2", "name": "b", "arguments": `{}`},
				{"type": "function_call_output", "call_id": "call_1", "output": "one"},
				{"type": "function_call_output", "call_id": "call_2", "output": "two"},
				{"role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "done"}}},
			}),
		})
		require.NoError(t, err)

		require.Len(t, got.Messages, 4)
		assert.Equal(t, "assistant", got.Messages[0].Role)
		assert.Len(t, got.Messages[0].ParseToolCalls(), 2)
		assert.Equal(t, dto.Message{Role: "tool", ToolCallId: "call_1", Content: "one"}, got.Messages[1])
		assert.Equal(t, dto.Message{Role: "tool", ToolCallId: "call_2", Content: "two"}, got.Messages[2])
		assert.Equal(t, dto.Message{Role: "assistant", Content: "done"}, got.Messages[3])
	})
}

func TestResponsesRequestToChatCompletionsRequestKeepsFunctionToolsOnly(t *testing.T) {
	// A Codex request carries function tools and the hosted web_search tool
	// together. Chat Completions rejects a tools[] entry whose type is not
	// "function", and one rejected entry fails the whole request.
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, "hello"),
		Tools: mustRawMessage(t, []map[string]any{
			{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}},
			{"type": "web_search", "external_web_access": false},
		}),
	})
	require.NoError(t, err)

	require.Len(t, got.Tools, 1)
	assert.Equal(t, "function", got.Tools[0].Type)
	assert.Equal(t, "lookup", got.Tools[0].Function.Name)
	assert.Empty(t, got.Tools[0].Custom, "a non-function tool must not reach the upstream as a raw object")
}

func TestResponsesRequestToChatCompletionsRequestPreservesFunctionToolShape(t *testing.T) {
	// The function-only request converts exactly as before: same tool count,
	// same type, name, description, schema bytes and strict flag.
	got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, "hello"),
		Tools: mustRawMessage(t, []map[string]any{
			{
				"type":        "function",
				"name":        "lookup",
				"description": "Lookup data",
				"strict":      true,
				"parameters":  map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
			},
		}),
	})
	require.NoError(t, err)

	require.Len(t, got.Tools, 1)
	assert.Equal(t, "function", got.Tools[0].Type)
	assert.Equal(t, "lookup", got.Tools[0].Function.Name)
	assert.Equal(t, "Lookup data", got.Tools[0].Function.Description)
	assert.JSONEq(t, `{"type":"object","properties":{"q":{"type":"string"}}}`, string(got.Tools[0].Function.Parameters))
	require.NotNil(t, got.Tools[0].Function.Strict)
	assert.True(t, *got.Tools[0].Function.Strict)
}

// A Responses function tool carries strict on the tool object while Chat
// carries it inside function, so a conversion that only copies name,
// description and parameters silently drops the signal that makes Codex's
// tool arguments conform to its schema.
func TestResponsesRequestToChatCompletionsRequestCarriesFunctionStrict(t *testing.T) {
	tests := []struct {
		name       string
		tool       map[string]any
		wantStrict *bool
	}{
		{
			name:       "strict true is carried",
			tool:       map[string]any{"type": "function", "name": "lookup", "strict": true},
			wantStrict: lo.ToPtr(true),
		},
		{
			name:       "strict false is carried",
			tool:       map[string]any{"type": "function", "name": "lookup", "strict": false},
			wantStrict: lo.ToPtr(false),
		},
		{
			name:       "absent strict stays unset",
			tool:       map[string]any{"type": "function", "name": "lookup"},
			wantStrict: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
				Model: "gpt-test",
				Input: mustRawMessage(t, "hello"),
				Tools: mustRawMessage(t, []map[string]any{tt.tool}),
			})
			require.NoError(t, err)

			require.Len(t, got.Tools, 1)
			assert.Equal(t, tt.wantStrict, got.Tools[0].Function.Strict)

			encoded, err := kitutil.Marshal(got.Tools[0])
			require.NoError(t, err)
			if tt.wantStrict == nil {
				assert.False(t, gjson.GetBytes(encoded, "function.strict").Exists())
				return
			}
			assert.Equal(t, *tt.wantStrict, gjson.GetBytes(encoded, "function.strict").Bool())
		})
	}
}

func TestResponsesRequestToChatCompletionsRequestStripsHostedToolsWithDiagnostics(t *testing.T) {
	tests := []struct {
		name     string
		toolType string
		wantCode string
	}{
		{name: "web_search", toolType: "web_search", wantCode: "unsupported_hosted_tool"},
		{name: "web_search_2025_08_26", toolType: "web_search_2025_08_26", wantCode: "unsupported_hosted_tool"},
		{name: "web_search_preview", toolType: "web_search_preview", wantCode: "unsupported_hosted_tool"},
		// web_fetch and web_fetch_20250910 are Anthropic tool names, not
		// Responses hosted types, so a Responses request carrying one falls in
		// the unsupported-tool-type bucket rather than the hosted one.
		{name: "web_fetch", toolType: "web_fetch", wantCode: "unsupported_tool_type"},
		{name: "web_fetch_20250910", toolType: "web_fetch_20250910", wantCode: "unsupported_tool_type"},
		{name: "file_search", toolType: "file_search", wantCode: "unsupported_hosted_tool"},
		{name: "code_interpreter", toolType: "code_interpreter", wantCode: "unsupported_hosted_tool"},
		{name: "image_generation", toolType: "image_generation", wantCode: "unsupported_hosted_tool"},
		{name: "computer_use_preview", toolType: "computer_use_preview", wantCode: "unsupported_hosted_tool"},
		{name: "mcp", toolType: "mcp", wantCode: "unsupported_hosted_tool"},
		{name: "unknown type", toolType: "frobnicate", wantCode: "unsupported_tool_type"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, collector := convdiag.WithCollector(context.Background())
			got, err := ResponsesRequestToChatCompletionsRequest(ctx, &dto.OpenAIResponsesRequest{
				Model: "gpt-test",
				Input: mustRawMessage(t, "hello"),
				Tools: mustRawMessage(t, []map[string]any{
					{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}},
					{"type": tt.toolType},
				}),
			})
			require.NoError(t, err)

			require.Len(t, got.Tools, 1)
			assert.Equal(t, "lookup", got.Tools[0].Function.Name)

			diagnostics := collector.Diagnostics()
			require.Len(t, diagnostics, 1)
			assert.Equal(t, tt.wantCode, diagnostics[0].Code)
			assert.Equal(t, "tools[1]", diagnostics[0].Path)
			assert.Equal(t, types.ConversionDiagnosticWarning, diagnostics[0].Severity)
			assert.Contains(t, diagnostics[0].Message, tt.toolType)

			encoded, err := kitutil.Marshal(got)
			require.NoError(t, err)
			assert.Equal(t, 1.0, gjson.GetBytes(encoded, "tools.#").Float(), "only the function tool reaches the upstream")
		})
	}
}

func TestResponsesRequestToChatCompletionsRequestOmitsEmptyTools(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	got, err := ResponsesRequestToChatCompletionsRequest(ctx, &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, "hello"),
		Tools: mustRawMessage(t, []map[string]any{{"type": "web_search"}}),
	})
	require.NoError(t, err)

	assert.Nil(t, got.Tools)
	encoded, err := kitutil.Marshal(got)
	require.NoError(t, err)
	assert.False(t, gjson.GetBytes(encoded, "tools").Exists(), "an empty tools array must not be sent")

	diagnostics := collector.Diagnostics()
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "unsupported_hosted_tool", diagnostics[0].Code)
}

// A tool_choice that names a stripped tool, or requires a tool the request no
// longer carries, is rejected by Chat just as the stripped tool itself was.
func TestResponsesRequestToChatCompletionsRequestDropsUnsatisfiedToolChoice(t *testing.T) {
	tests := []struct {
		name       string
		tools      []map[string]any
		toolChoice any
		wantChoice any
		wantCode   string
	}{
		{
			name:       "named hosted tool",
			tools:      []map[string]any{{"type": "web_search"}},
			toolChoice: map[string]any{"type": "web_search"},
			wantChoice: nil,
			wantCode:   "tool_choice_without_tools",
		},
		{
			name:       "required without surviving tools",
			tools:      []map[string]any{{"type": "web_search"}},
			toolChoice: "required",
			wantChoice: nil,
			wantCode:   "tool_choice_without_tools",
		},
		{
			name:       "named surviving function",
			tools:      []map[string]any{{"type": "function", "name": "lookup"}, {"type": "web_search"}},
			toolChoice: map[string]any{"type": "function", "name": "lookup"},
			wantChoice: map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}},
		},
		{
			name:       "required with a surviving function",
			tools:      []map[string]any{{"type": "function", "name": "lookup"}, {"type": "web_search"}},
			toolChoice: "required",
			wantChoice: "required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, collector := convdiag.WithCollector(context.Background())
			got, err := ResponsesRequestToChatCompletionsRequest(ctx, &dto.OpenAIResponsesRequest{
				Model:      "gpt-test",
				Input:      mustRawMessage(t, "hello"),
				Tools:      mustRawMessage(t, tt.tools),
				ToolChoice: mustRawMessage(t, tt.toolChoice),
			})
			require.NoError(t, err)

			assert.Equal(t, tt.wantChoice, got.ToolChoice)
			codes := make([]string, 0, len(collector.Diagnostics()))
			for _, diagnostic := range collector.Diagnostics() {
				codes = append(codes, diagnostic.Code)
			}
			assert.Contains(t, codes, "unsupported_hosted_tool")
			if tt.wantCode == "" {
				assert.NotContains(t, codes, "tool_choice_without_tools")
				return
			}
			assert.Contains(t, codes, tt.wantCode)
		})
	}
}

// parallel_tool_calls goes with tool_choice when the last tool is stripped:
// Chat rejects both controls in a request without tools.
func TestResponsesRequestToChatCompletionsRequestDropsParallelToolCallsWithoutTools(t *testing.T) {
	tests := []struct {
		name     string
		tools    []map[string]any
		wantKept bool
	}{
		{
			name:  "every tool stripped",
			tools: []map[string]any{{"type": "web_search"}},
		},
		{
			name:     "a function survives",
			tools:    []map[string]any{{"type": "function", "name": "lookup"}, {"type": "web_search"}},
			wantKept: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
				Model:             "gpt-test",
				Input:             mustRawMessage(t, "hello"),
				Tools:             mustRawMessage(t, tt.tools),
				ParallelToolCalls: mustRawMessage(t, true),
			})
			require.NoError(t, err)
			if tt.wantKept {
				assert.True(t, lo.FromPtr(got.ParallelTooCalls))
				return
			}
			assert.Nil(t, got.ParallelTooCalls, "the upstream rejects this control without tools")
		})
	}
}

func mustRawMessage(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := kitutil.Marshal(value)
	require.NoError(t, err)
	return raw
}

// A field the client sent that the Chat converter cannot carry is the client's
// own invalid request: the marker lets the host answer 400 instead of the 500 a
// converter failure would get, and a request that passes must not carry it.
func TestResponsesRequestToChatCompletionsRequestMarksClientInputErrors(t *testing.T) {
	tests := []struct {
		name string
		req  *dto.OpenAIResponsesRequest
		want string
	}{
		{
			name: "previous response",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, "hi"), PreviousResponseID: "resp_1"},
			want: "previous_response_id",
		},
		{
			name: "conversation",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Conversation: mustRawMessage(t, "conv_1")},
			want: "conversation",
		},
		{
			name: "prompt",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Prompt: mustRawMessage(t, map[string]any{"id": "pmpt_1"})},
			want: "prompt",
		},
		{
			name: "context management",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", ContextManagement: mustRawMessage(t, map[string]any{"type": "auto"})},
			want: "context_management",
		},
		{
			name: "malformed instructions",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Instructions: json.RawMessage(`"a\q"`), Input: mustRawMessage(t, "hi")},
			want: "invalid instructions",
		},
		{
			name: "malformed input string",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: json.RawMessage(`"a\q"`)},
			want: "invalid input string",
		},
		{
			name: "unsupported input type",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, 123)},
			want: "unsupported responses input type",
		},
		{
			name: "malformed input array",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: json.RawMessage(`[1]`)},
			want: "invalid responses input array",
		},
		{
			name: "malformed tools",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, "hi"), Tools: mustRawMessage(t, map[string]any{"a": 1})},
			want: "invalid tools",
		},
		{
			name: "malformed tool entry",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, "hi"), Tools: json.RawMessage(`[123]`)},
			want: "invalid tools",
		},
		{
			name: "malformed tool choice",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, "hi"), ToolChoice: mustRawMessage(t, 123)},
			want: "invalid tool_choice",
		},
		{
			name: "malformed tool choice string",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, "hi"), ToolChoice: json.RawMessage(`"a\q"`)},
			want: "invalid tool_choice",
		},
		{
			name: "malformed text config",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, "hi"), Text: mustRawMessage(t, []any{1})},
			want: "invalid text config",
		},
		{
			name: "malformed frequency penalty",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, "hi"), FrequencyPenalty: json.RawMessage(`"not-a-number"`)},
			want: "frequency_penalty",
		},
		{
			name: "malformed presence penalty",
			req:  &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, "hi"), PresencePenalty: json.RawMessage(`"not-a-number"`)},
			want: "presence_penalty",
		},
		{
			name: "nameless function call",
			req: &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, []any{
				map[string]any{"type": "function_call", "call_id": "call_1", "arguments": "{}"},
			})},
			want: "function_call item is missing name",
		},
		{
			name: "nameless custom tool call",
			req: &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: mustRawMessage(t, []any{
				map[string]any{"type": "custom_tool_call", "call_id": "call_1", "input": "{}"},
			})},
			want: "custom_tool_call item is missing name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ResponsesRequestToChatCompletionsRequest(context.Background(), tt.req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.True(t, reasoning.IsClientError(err), "the client's own field is what the converter rejected")
		})
	}
}

func TestResponsesRequestToChatCompletionsRequestLeavesPassingRequestUnmarked(t *testing.T) {
	_, err := ResponsesRequestToChatCompletionsRequest(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gpt-test",
		Input: mustRawMessage(t, "hi"),
	})
	require.NoError(t, err)
}

// These three helpers are the Claude, Gemini and Chat converters' own decode
// steps for a Responses body, so they answer for a shape the conversion
// registry has already accepted. The marker is what the host reads as 400, and
// it is carried here rather than in toolconv because reachability differs by
// member and lane: the registry decodes tools, tool_choice and input before any
// converter runs, so those rejections surface from toolconv (see
// relayconvert/responses_client_input_error_test.go), while text is read only by
// the Gemini and Chat converters — the Anthropic one never reads it — after the
// registry let the body through. Each shape below is a well-formed JSON body the
// client can send.
func TestResponsesHelpersMarkClientInputErrors(t *testing.T) {
	tests := []struct {
		name string
		run  func() error
		want string
	}{
		{
			name: "stateful previous_response_id",
			run: func() error {
				return validateResponsesRequestChatUnsupportedFields(&dto.OpenAIResponsesRequest{PreviousResponseID: "resp_1"})
			},
			want: "does not support stateful fields: previous_response_id",
		},
		{
			name: "stateful conversation",
			run: func() error {
				return validateResponsesRequestChatUnsupportedFields(&dto.OpenAIResponsesRequest{Conversation: json.RawMessage(`"conv_1"`)})
			},
			want: "does not support stateful fields: conversation",
		},
		{
			name: "numeric tool_choice",
			run: func() error {
				_, err := responsesRequestToolChoiceToChat(json.RawMessage(`123`))
				return err
			},
			want: "invalid tool_choice",
		},
		{
			name: "truncated text config",
			run: func() error {
				_, err := responsesRequestTextToChatResponseFormat(json.RawMessage(`[1]`))
				return err
			},
			want: "invalid text config",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.True(t, reasoning.IsClientError(err))
		})
	}
}
