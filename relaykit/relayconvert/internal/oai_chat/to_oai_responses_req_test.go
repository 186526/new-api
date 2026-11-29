package oaichat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatCompletionsRequestToResponsesRequestInstructionsAndTools(t *testing.T) {
	req := &dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(1),
		Messages: []dto.Message{
			{Role: "system", Content: "system rules"},
			{Role: "developer", Content: "developer rules"},
			{Role: "user", Content: []any{
				map[string]any{"type": "text", "text": "look"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/a.png"}},
			}},
			assistantMessageWithTool("partial text", "call_1", "lookup", `{"q":"x"}`),
			{Role: "tool", ToolCallId: "call_1", Content: "tool result"},
		},
	}

	got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, "gpt-test", got.Model)
	assert.Equal(t, `"system rules\n\ndeveloper rules"`, string(got.Instructions))
	assert.Equal(t, "input_image", gjson.GetBytes(got.Input, "0.content.1.type").String())
	assert.Equal(t, "function_call", gjson.GetBytes(got.Input, "2.type").String())
	assert.Equal(t, "call_1", gjson.GetBytes(got.Input, "2.call_id").String())
	assert.Equal(t, "function_call_output", gjson.GetBytes(got.Input, "3.type").String())
}

func TestChatCompletionsRequestToResponsesRequestImageDetail(t *testing.T) {
	tests := []struct {
		name     string
		imageURL any
		want     string
	}{
		{name: "object without detail defaults to auto", imageURL: map[string]any{"url": "https://example.test/a.png"}, want: "auto"},
		{name: "low detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "low"}, want: "low"},
		{name: "high detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "high"}, want: "high"},
		{name: "auto detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "auto"}, want: "auto"},
		{name: "original detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "original"}, want: "original"},
		{name: "unknown detail falls back to auto", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "bogus"}, want: "auto"},
		{name: "plain string url defaults to auto", imageURL: "https://example.test/a.png", want: "auto"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model: "gpt-test",
				Messages: []dto.Message{{Role: "user", Content: []any{
					map[string]any{"type": "image_url", "image_url": tt.imageURL},
				}}},
			})
			require.NoError(t, err)

			assert.Equal(t, "input_image", gjson.GetBytes(got.Input, "0.content.0.type").String())
			assert.Equal(t, tt.want, gjson.GetBytes(got.Input, "0.content.0.detail").String())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestPreservesPromptCacheKey(t *testing.T) {
	t.Run("present", func(t *testing.T) {
		key := "session-\"quoted\"\\path\n世界"
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model:          "gpt-test",
			Messages:       []dto.Message{{Role: "user", Content: "hello"}},
			PromptCacheKey: key,
		})
		require.NoError(t, err)

		keyRaw, err := kitutil.Marshal(key)
		require.NoError(t, err)
		assert.Equal(t, keyRaw, []byte(got.PromptCacheKey))

		encoded, err := kitutil.Marshal(got)
		require.NoError(t, err)
		assert.Equal(t, key, gjson.GetBytes(encoded, "prompt_cache_key").String())
	})

	t.Run("absent", func(t *testing.T) {
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model:    "gpt-test",
			Messages: []dto.Message{{Role: "user", Content: "hello"}},
		})
		require.NoError(t, err)

		encoded, err := kitutil.Marshal(got)
		require.NoError(t, err)
		assert.False(t, gjson.GetBytes(encoded, "prompt_cache_key").Exists())
	})
}

func TestChatCompletionsRequestToResponsesRequestPreservesQwenThinkingBudget(t *testing.T) {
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
			req := &dto.GeneralOpenAIRequest{
				Model:          "qwen-plus",
				EnableThinking: json.RawMessage(`true`),
				ThinkingBudget: tt.budget,
				Messages: []dto.Message{
					{Role: "user", Content: "hello"},
				},
			}

			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), req)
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

func TestChatCompletionsRequestToResponsesRequestRejectsMultipleChoices(t *testing.T) {
	_, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(2),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "n>1")
}

func TestChatCompletionsRequestToResponsesRequestPreservesPenalties(t *testing.T) {
	tests := []struct {
		name          string
		frequency     *float64
		frequencyWant json.RawMessage
		presence      *float64
		presenceWant  json.RawMessage
	}{
		{
			name:          "positive values",
			frequency:     lo.ToPtr(0.5),
			frequencyWant: json.RawMessage(`0.5`),
			presence:      lo.ToPtr(1.5),
			presenceWant:  json.RawMessage(`1.5`),
		},
		{
			name:          "explicit zero values",
			frequency:     lo.ToPtr(0.0),
			frequencyWant: json.RawMessage(`0`),
			presence:      lo.ToPtr(0.0),
			presenceWant:  json.RawMessage(`0`),
		},
		{
			name:      "unset stays nil",
			frequency: nil,
			presence:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model:            "gpt-test",
				Messages:         []dto.Message{{Role: "user", Content: "hello"}},
				FrequencyPenalty: tt.frequency,
				PresencePenalty:  tt.presence,
			})
			require.NoError(t, err)

			assert.Equal(t, tt.frequencyWant, got.FrequencyPenalty)
			assert.Equal(t, tt.presenceWant, got.PresencePenalty)
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestCarriesServiceTierAndVerbosity(t *testing.T) {
	tests := []struct {
		name          string
		serviceTier   json.RawMessage
		wantTier      string
		wantTierShown bool
	}{
		{
			name:          "string tier is forwarded, it decides the billing tier",
			serviceTier:   json.RawMessage(`"priority"`),
			wantTier:      "priority",
			wantTierShown: true,
		},
		{
			name:        "absent tier stays absent",
			serviceTier: nil,
		},
		{
			name:        "null tier stays absent",
			serviceTier: json.RawMessage(`null`),
		},
		{
			name:        "empty string stays absent",
			serviceTier: json.RawMessage(`""`),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model:       "gpt-test",
				Messages:    []dto.Message{{Role: "user", Content: "hello"}},
				ServiceTier: tt.serviceTier,
			})
			require.NoError(t, err)

			assert.Equal(t, tt.wantTier, got.ServiceTier)
			encoded, err := kitutil.Marshal(got)
			require.NoError(t, err)
			assert.Equal(t, tt.wantTierShown, gjson.GetBytes(encoded, "service_tier").Exists())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestNestsVerbosityInText(t *testing.T) {
	t.Run("verbosity rides beside format", func(t *testing.T) {
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model:          "gpt-test",
			Messages:       []dto.Message{{Role: "user", Content: "hello"}},
			Verbosity:      json.RawMessage(`"low"`),
			ResponseFormat: &dto.ResponseFormat{Type: "json_object"},
		})
		require.NoError(t, err)

		assert.Equal(t, "json_object", gjson.GetBytes(got.Text, "format.type").String())
		assert.Equal(t, "low", gjson.GetBytes(got.Text, "verbosity").String())
	})

	t.Run("verbosity alone still produces a text object", func(t *testing.T) {
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model:     "gpt-test",
			Messages:  []dto.Message{{Role: "user", Content: "hello"}},
			Verbosity: json.RawMessage(`"high"`),
		})
		require.NoError(t, err)

		assert.Equal(t, "high", gjson.GetBytes(got.Text, "verbosity").String())
		assert.False(t, gjson.GetBytes(got.Text, "format").Exists())
	})
}

func TestChatCompletionsRequestToResponsesRequestOmitsEmptyAssistantTurn(t *testing.T) {
	t.Run("tool-only assistant turn keeps its calls and no message item", func(t *testing.T) {
		msg := dto.Message{Role: "assistant"}
		msg.SetToolCalls([]dto.ToolCallRequest{{
			ID:       "call_1",
			Type:     "function",
			Function: dto.FunctionRequest{Name: "lookup", Arguments: `{"q":"x"}`},
		}})

		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model: "gpt-test",
			Messages: []dto.Message{
				{Role: "user", Content: "look it up"},
				msg,
				{Role: "tool", ToolCallId: "call_1", Content: "result"},
			},
		})
		require.NoError(t, err)

		input := gjson.ParseBytes(got.Input)
		require.Equal(t, int64(3), input.Get("#").Int(), "input = %s", string(got.Input))
		assert.Equal(t, "user", input.Get("0.role").String())
		assert.Equal(t, "function_call", input.Get("1.type").String())
		assert.Equal(t, "call_1", input.Get("1.call_id").String())
		assert.Equal(t, "function_call_output", input.Get("2.type").String())
	})

	t.Run("empty non-assistant turn still reaches the input", func(t *testing.T) {
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model:    "gpt-test",
			Messages: []dto.Message{{Role: "user", Content: nil}},
		})
		require.NoError(t, err)

		assert.Equal(t, "user", gjson.GetBytes(got.Input, "0.role").String())
		assert.Equal(t, "", gjson.GetBytes(got.Input, "0.content").String())
	})
}

func TestChatCompletionsRequestToResponsesRequestCarriesForwardedFields(t *testing.T) {
	topLogProbs := 3
	req := &dto.GeneralOpenAIRequest{
		Model:                "gpt-test",
		Messages:             []dto.Message{{Role: "user", Content: "hi"}},
		TopLogProbs:          &topLogProbs,
		SafetyIdentifier:     json.RawMessage(`"user-42"`),
		PromptCacheOptions:   json.RawMessage(`{"mode":"explicit"}`),
		PromptCacheRetention: json.RawMessage(`"24h"`),
		// include_usage is Chat-only and must not reach the Responses body.
		StreamOptions: &dto.StreamOptions{IncludeUsage: true, IncludeObfuscation: true},
	}

	got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), req)
	require.NoError(t, err)

	require.NotNil(t, got.TopLogProbs)
	assert.Equal(t, 3, *got.TopLogProbs)
	assert.JSONEq(t, `"user-42"`, string(got.SafetyIdentifier))
	assert.JSONEq(t, `{"mode":"explicit"}`, string(got.PromptCacheOptions))
	assert.JSONEq(t, `"24h"`, string(got.PromptCacheRetention))

	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "include_usage")
	assert.Contains(t, string(encoded), `"include_obfuscation":true`)
}

func TestChatCompletionsRequestToResponsesRequestDropsEmptyStreamOptions(t *testing.T) {
	got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
		Model:    "gpt-test",
		Messages: []dto.Message{{Role: "user", Content: "hi"}},
		// The relay synthesizes exactly this when ForceStreamOption is on.
		StreamOptions: &dto.StreamOptions{IncludeUsage: true},
	})
	require.NoError(t, err)

	assert.Nil(t, got.StreamOptions)
	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "stream_options")
}

func assistantMessageWithTool(content string, id string, name string, args string) dto.Message {
	msg := dto.Message{Role: "assistant", Content: content}
	msg.SetToolCalls([]dto.ToolCallRequest{
		{
			ID:   id,
			Type: "function",
			Function: dto.FunctionRequest{
				Name:      name,
				Arguments: args,
			},
		},
	})
	return msg
}
