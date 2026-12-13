package oaichat

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestChatCompletionsStreamToResponsesTerminalFollowsTheFinishReason pins what
// the converter itself decides. A chunk that carries a finish_reason sets the
// status the final event reports; a stream that never carries one leaves the
// state at the completed default it was created with, which is why the lane
// driving this converter has to decide that case itself instead of asking the
// finalizer.
func TestChatCompletionsStreamToResponsesTerminalFollowsTheFinishReason(t *testing.T) {
	for _, tc := range []struct {
		name         string
		finishReason string
		wantEvent    string
		wantStatus   string
		wantReason   string
	}{
		{
			name:         "stop completes",
			finishReason: "stop",
			wantEvent:    responsesEventCompleted,
			wantStatus:   `"completed"`,
		},
		{
			name:         "length is incomplete on max tokens",
			finishReason: "length",
			wantEvent:    responsesEventIncomplete,
			wantStatus:   `"incomplete"`,
			wantReason:   "max_output_tokens",
		},
		{
			name:         "content filter is incomplete on the policy",
			finishReason: "content_filter",
			wantEvent:    responsesEventIncomplete,
			wantStatus:   `"incomplete"`,
			wantReason:   "content_filter",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewChatToResponsesStreamState("resp_1", "gpt-test")

			var events []ChatToResponsesStreamEvent
			events = append(events, mustResponsesEventsFromChatChunk(t, state, &dto.ChatCompletionsStreamResponse{
				Choices: []dto.ChatCompletionsStreamResponseChoice{{
					Delta:        dto.ChatCompletionsStreamResponseChoiceDelta{Content: loStringPointer("hello")},
					FinishReason: loStringPointer(tc.finishReason),
				}},
			})...)
			events = append(events, FinalizeChatCompletionsStreamToResponses(state)...)

			terminal := events[len(events)-1]
			require.Equal(t, tc.wantEvent, terminal.Type)
			require.NotNil(t, terminal.Payload.Response)
			assert.Equal(t, tc.wantStatus, string(terminal.Payload.Response.Status))
			if tc.wantReason == "" {
				assert.Nil(t, terminal.Payload.Response.IncompleteDetails)
			} else {
				require.NotNil(t, terminal.Payload.Response.IncompleteDetails)
				assert.Equal(t, tc.wantReason, terminal.Payload.Response.IncompleteDetails.Reason)
			}
		})
	}
}

// TestChatCompletionsStreamToResponsesFinalizerReportsTheDefaultStatus pins the
// shape the lane must not hand back to the client when the upstream stopped
// early. The converter has no way to tell "the upstream finished" from "the
// upstream never said", so it reports the completed default for both; the lane
// reads the finish_reason itself and closes the second case with response.failed
// before it reaches this finalizer.
func TestChatCompletionsStreamToResponsesFinalizerReportsTheDefaultStatus(t *testing.T) {
	state := NewChatToResponsesStreamState("resp_1", "gpt-test")

	var events []ChatToResponsesStreamEvent
	events = append(events, mustResponsesEventsFromChatChunk(t, state, &dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{
			Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Content: loStringPointer("hello")},
		}},
	})...)
	events = append(events, FinalizeChatCompletionsStreamToResponses(state)...)

	terminal := events[len(events)-1]
	assert.Equal(t, responsesEventCompleted, terminal.Type,
		"no finish reason leaves the converter at its completed default")
	require.NotNil(t, terminal.Payload.Response)
	assert.Equal(t, `"completed"`, string(terminal.Payload.Response.Status))
	assert.Equal(t, "hello", terminal.Payload.Response.Output[0].Content[0].Text,
		"the partial answer is still what the converter collected")
}

func loStringPointer(value string) *string {
	return &value
}
