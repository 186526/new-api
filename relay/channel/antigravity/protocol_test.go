package antigravity

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/relay/channel/channeltest"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// The Antigravity channel serves the Claude and Responses protocols by
// converting them to Gemini, so those two methods must never answer with the
// unsupported-endpoint refusal. A channel without a configured key fails at the
// credential step instead, which is a plain error with no NewAPIError in it.
func TestClaudeAndResponsesAreNotAnsweredWithTheEndpointRefusal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
	adaptor := &Adaptor{}

	cases := map[string]func() (any, error){
		"/v1/messages": func() (any, error) {
			return adaptor.ConvertClaudeRequest(c, info, &dto.ClaudeRequest{Model: "claude-sonnet-5-5"})
		},
		"/v1/responses": func() (any, error) {
			return adaptor.ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{Model: "claude-sonnet-5-5"})
		},
	}
	for endpoint, call := range cases {
		t.Run(endpoint, func(t *testing.T) {
			converted, err := call()
			if converted != nil {
				t.Errorf("converted = %v, want nil: no key is configured", converted)
			}
			if err == nil {
				t.Fatal("error = nil, want the credential failure")
			}
			var apiErr *types.NewAPIError
			if errors.As(err, &apiErr) {
				channeltest.AssertNotUnsupportedEndpoint(t, apiErr)
				return
			}
			if got, want := err.Error(), "antigravity channel: empty oauth key"; got != want {
				t.Errorf("error = %q, want the credential failure %q", got, want)
			}
		})
	}
}
