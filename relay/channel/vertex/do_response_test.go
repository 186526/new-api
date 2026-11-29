package vertex

import (
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// DoResponse used to end in a bare return: an adaptor whose RequestMode was
// never selected answered nil,nil, and the caller's usage.(*dto.Usage) then
// panicked on the nil interface. Every mode is reachable through Init, so the
// only way to arrive here is an uninitialised adaptor; say so instead.
func TestDoResponseWithoutRequestModeAnswersAnError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		OriginModelName: "gemini-2.5-pro",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-2.5-pro",
		},
	}
	resp := &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: http.Header{}}

	usage, err := (&Adaptor{}).DoResponse(c, resp, info)

	assert.Nil(t, usage, "a nil usage is what the caller's type assertion panics on")
	require.NotNil(t, err, "an unselected request mode must not answer success")
	assert.Equal(t, http.StatusInternalServerError, err.StatusCode)
	assert.Equal(t, types.ErrorCodeInvalidApiType, err.GetErrorCode())
	assert.Contains(t, err.Error(), "no request mode selected")
}

// Init is what keeps the error unreachable for real traffic: each upstream
// model name resolves to a concrete mode.
func TestDoResponseReachesAHandlerForEveryInitialisedMode(t *testing.T) {
	for model, want := range map[string]int{
		"claude-sonnet-4-5":        RequestModeClaude,
		"gemini-2.5-pro":           RequestModeGemini,
		"meta-llama-3.1-405b-maas": RequestModeOpenSource,
	} {
		t.Run(model, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				OriginModelName: model,
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: model},
			}
			adaptor := &Adaptor{}
			adaptor.Init(info)
			assert.Equal(t, want, adaptor.RequestMode)
		})
	}
}
