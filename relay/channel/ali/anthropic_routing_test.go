package ali

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The Anthropic-compatible endpoint serves model families, and a family names
// the start of a model id. The routing used strings.Contains, so any name that
// merely mentioned a family — a customer's own model, a proxy alias — was sent
// to /apps/anthropic/v1/messages and refused there, although every model of
// the channel can be called in compatible mode.
//
// Reverting to strings.Contains makes every "not a family" case below fail.
func TestAliAnthropicMessagesRoutingFollowsModelFamilies(t *testing.T) {
	t.Setenv(aliAnthropicMessagesModelsEnv, defaultAliAnthropicMessagesModels)

	tests := []struct {
		model string
		want  bool
	}{
		{model: "qwen-plus", want: true},
		{model: "qwen3.8-flash", want: true},
		{model: "Qwen3.8-Flash", want: true},
		{model: "qwen4-max", want: true},
		{model: " qwen-max ", want: true},
		{model: "Qwen/Qwen3-235B-A22B-Thinking-2507", want: true},
		{model: "deepseek-v4-pro", want: true},
		{model: "deepseek-v4.1-flash", want: true},
		{model: "kimi-k3.1-pro", want: true},
		{model: "glm-5.3", want: true},
		{model: "MiniMax-M2.5", want: true},

		// Names that mention a family without belonging to it are served in
		// compatible mode, where the channel can actually call them.
		{model: "acme-qwen-proxy", want: false},
		{model: "llama-4-scout", want: false},
		{model: "my-company-glm-assistant", want: false},
		{model: "deepseek-v3", want: false},
		{model: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			assert.Equal(t, tt.want, supportsAliAnthropicMessages(tt.model))
		})
	}
}

// An administrator may configure the families, and a family stays a prefix:
// configuring "qwen" must not let "vendor-qwen" through.
func TestAliAnthropicMessagesFamiliesAreConfigurable(t *testing.T) {
	t.Setenv(aliAnthropicMessagesModelsEnv, " custom-model , ")

	assert.True(t, supportsAliAnthropicMessages("custom-model-v2"))
	assert.True(t, supportsAliAnthropicMessages("custom-model"))
	assert.False(t, supportsAliAnthropicMessages("prefix-custom-model"), "a family is the start of the id")
	assert.False(t, supportsAliAnthropicMessages("qwen-plus"), "the configured list replaces the default")
}
