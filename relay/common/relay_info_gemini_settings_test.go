package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
)

func TestRelayInfoConvOptionsUsesNormalizedGeminiSafetySettings(t *testing.T) {
	settings := model_setting.GetGeminiSettings()
	original := settings.SafetySettings
	t.Cleanup(func() {
		settings.SafetySettings = original
	})
	settings.SafetySettings = map[string]string{
		"HARM_CATEGORY_HATE_SPEECH":       "",
		"HARM_CATEGORY_DANGEROUS_CONTENT": "BLOCK_ONLY_HIGH",
	}

	options := (&RelayInfo{}).ConvOptions()

	assert.Equal(t, "OFF", options.Gemini.SafetySetting("HARM_CATEGORY_HATE_SPEECH"))
	assert.Equal(t, "BLOCK_ONLY_HIGH", options.Gemini.SafetySetting("HARM_CATEGORY_DANGEROUS_CONTENT"))
}

func TestRelayInfoConvOptionsReplaysReasoningAsThoughtOnlyForAntigravity(t *testing.T) {
	tests := []struct {
		name        string
		channelType int
		want        bool
	}{
		{name: "Antigravity", channelType: constant.ChannelTypeAntigravity, want: true},
		{name: "Gemini", channelType: constant.ChannelTypeGemini, want: false},
		{name: "Vertex AI", channelType: constant.ChannelTypeVertexAi, want: false},
		{name: "other channel", channelType: constant.ChannelTypeAdvancedCustom, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &RelayInfo{ChannelMeta: &ChannelMeta{ChannelType: tt.channelType}}

			assert.Equal(t, tt.want, info.ConvOptions().Gemini.ReplayReasoningAsThought)
		})
	}
}

func TestRelayInfoConvOptionsGeminiJSONSchemaSupport(t *testing.T) {
	settings := model_setting.GetGeminiSettings()
	original := settings.VersionSettings
	t.Cleanup(func() {
		settings.VersionSettings = original
	})
	const v1Model = "gemini-2.5-pro"
	settings.VersionSettings = map[string]string{"default": "v1beta", v1Model: "v1"}

	tests := []struct {
		name        string
		channelType int
		model       string
		want        bool
	}{
		{name: "Gemini on the default version", channelType: constant.ChannelTypeGemini, model: "gemini-3.7-flash", want: true},
		{name: "Gemini on v1", channelType: constant.ChannelTypeGemini, model: v1Model, want: false},
		{name: "Antigravity with a public v1 model setting", channelType: constant.ChannelTypeAntigravity, model: v1Model, want: true},
		{name: "Vertex AI", channelType: constant.ChannelTypeVertexAi, model: v1Model, want: true},
		{name: "other channel on v1", channelType: constant.ChannelTypeAdvancedCustom, model: v1Model, want: false},
		{name: "other channel on the default version", channelType: constant.ChannelTypeAdvancedCustom, model: "gemini-3.7-flash", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &RelayInfo{ChannelMeta: &ChannelMeta{ChannelType: tt.channelType}}

			assert.Equal(t, tt.want, info.ConvOptions().Gemini.SupportsJSONSchemaModel(tt.model))
		})
	}
}
