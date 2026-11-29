package tencent

import (
	"testing"

	"github.com/QuantumNous/new-api/relay/channel/channeltest"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func TestUnsupportedEndpointsAnswerBadRequest(t *testing.T) {
	adaptor := &Adaptor{}
	cases := map[string]func() (any, error){
		"/v1/messages": func() (any, error) {
			return adaptor.ConvertClaudeRequest(nil, nil, &dto.ClaudeRequest{Model: "hunyuan-lite"})
		},
		"/v1/responses": func() (any, error) {
			return adaptor.ConvertOpenAIResponsesRequest(nil, nil, dto.OpenAIResponsesRequest{Model: "hunyuan-lite"})
		},
		"/v1/rerank": func() (any, error) {
			return adaptor.ConvertRerankRequest(nil, 0, dto.RerankRequest{Model: "hunyuan-lite"})
		},
	}
	for endpoint, call := range cases {
		t.Run(endpoint, func(t *testing.T) {
			converted, err := call()
			channeltest.AssertUnsupportedEndpoint(t, converted, err)
		})
	}
}
