package baidu_v2

import (
	"testing"

	"github.com/QuantumNous/new-api/relay/channel/channeltest"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func TestUnsupportedEndpointsAnswerBadRequest(t *testing.T) {
	adaptor := &Adaptor{}
	cases := map[string]func() (any, error){
		"/v1/responses": func() (any, error) {
			return adaptor.ConvertOpenAIResponsesRequest(nil, nil, dto.OpenAIResponsesRequest{Model: "ernie-4.0-8k"})
		},
	}
	for endpoint, call := range cases {
		t.Run(endpoint, func(t *testing.T) {
			converted, err := call()
			channeltest.AssertUnsupportedEndpoint(t, converted, err)
		})
	}
}
