package aws

import (
	"testing"

	"github.com/QuantumNous/new-api/relay/channel/channeltest"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func TestUnsupportedEndpointsAnswerBadRequest(t *testing.T) {
	adaptor := &Adaptor{}
	cases := map[string]func() (any, error){
		"/v1/responses": func() (any, error) {
			return adaptor.ConvertOpenAIResponsesRequest(nil, nil, dto.OpenAIResponsesRequest{Model: "anthropic.claude-sonnet-4"})
		},
		"/v1/rerank": func() (any, error) {
			return adaptor.ConvertRerankRequest(nil, 0, dto.RerankRequest{Model: "anthropic.claude-sonnet-4"})
		},
		"/v1beta/models": func() (any, error) {
			return adaptor.ConvertGeminiRequest(nil, nil, &dto.GeminiChatRequest{})
		},
		"/v1/embeddings": func() (any, error) {
			return adaptor.ConvertEmbeddingRequest(nil, nil, dto.EmbeddingRequest{Model: "anthropic.claude-sonnet-4"})
		},
		"/v1/images": func() (any, error) {
			return adaptor.ConvertImageRequest(nil, nil, dto.ImageRequest{Model: "anthropic.claude-sonnet-4"})
		},
	}
	for endpoint, call := range cases {
		t.Run(endpoint, func(t *testing.T) {
			converted, err := call()
			channeltest.AssertUnsupportedEndpoint(t, converted, err)
		})
	}
}

// ConvertAudioRequest answers an io.Reader, so it cannot go through the shared
// map above. Its refusal must still carry the same 400 and skip-retry shape.
func TestUnsupportedAudioEndpointAnswersBadRequest(t *testing.T) {
	body, err := (&Adaptor{}).ConvertAudioRequest(nil, nil, dto.AudioRequest{Model: "anthropic.claude-sonnet-4"})
	if body != nil {
		t.Errorf("converted body = %v, want nil", body)
	}
	channeltest.AssertUnsupportedEndpoint(t, nil, err)
}
