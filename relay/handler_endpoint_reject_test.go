package relay

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingAdaptor is the adaptor the four inbound text handlers resolve while
// the tests in this file run. It counts the conversion each handler reaches and
// answers it with a body of the same format, which is what a real converter
// returns for a request it serves. DoRequest is never expected: a counting
// conversion means the handler asked the adaptor to convert, and that is the
// whole question these tests ask.
type countingAdaptor struct {
	conversions map[string]int
}

func newCountingAdaptor(t *testing.T) *countingAdaptor {
	t.Helper()
	adaptor := &countingAdaptor{conversions: make(map[string]int)}
	previous := adaptorFor
	adaptorFor = func(int) relaychannel.Adaptor { return adaptor }
	t.Cleanup(func() { adaptorFor = previous })
	return adaptor
}

func (adaptor *countingAdaptor) count(conversion string) int {
	return adaptor.conversions[conversion]
}

func (adaptor *countingAdaptor) Init(*relaycommon.RelayInfo) {}

func (adaptor *countingAdaptor) GetRequestURL(*relaycommon.RelayInfo) (string, error) {
	return "https://upstream.invalid/v1/convert", nil
}

func (adaptor *countingAdaptor) SetupRequestHeader(*gin.Context, *http.Header, *relaycommon.RelayInfo) error {
	return nil
}

func (adaptor *countingAdaptor) ConvertOpenAIRequest(*gin.Context, *relaycommon.RelayInfo, *dto.GeneralOpenAIRequest) (any, error) {
	adaptor.conversions["openai"]++
	return &dto.GeneralOpenAIRequest{}, nil
}

func (adaptor *countingAdaptor) ConvertRerankRequest(*gin.Context, int, dto.RerankRequest) (any, error) {
	return nil, fmt.Errorf("not implemented")
}

func (adaptor *countingAdaptor) ConvertEmbeddingRequest(*gin.Context, *relaycommon.RelayInfo, dto.EmbeddingRequest) (any, error) {
	return nil, fmt.Errorf("not implemented")
}

func (adaptor *countingAdaptor) ConvertAudioRequest(*gin.Context, *relaycommon.RelayInfo, dto.AudioRequest) (io.Reader, error) {
	return nil, fmt.Errorf("not implemented")
}

func (adaptor *countingAdaptor) ConvertImageRequest(*gin.Context, *relaycommon.RelayInfo, dto.ImageRequest) (any, error) {
	return nil, fmt.Errorf("not implemented")
}

func (adaptor *countingAdaptor) ConvertOpenAIResponsesRequest(*gin.Context, *relaycommon.RelayInfo, dto.OpenAIResponsesRequest) (any, error) {
	adaptor.conversions["responses"]++
	return &dto.OpenAIResponsesRequest{}, nil
}

func (adaptor *countingAdaptor) ConvertClaudeRequest(*gin.Context, *relaycommon.RelayInfo, *dto.ClaudeRequest) (any, error) {
	adaptor.conversions["claude"]++
	return &dto.ClaudeRequest{}, nil
}

func (adaptor *countingAdaptor) ConvertGeminiRequest(*gin.Context, *relaycommon.RelayInfo, *dto.GeminiChatRequest) (any, error) {
	adaptor.conversions["gemini"]++
	return &dto.GeminiChatRequest{}, nil
}

func (adaptor *countingAdaptor) DoRequest(*gin.Context, *relaycommon.RelayInfo, io.Reader) (any, error) {
	return nil, fmt.Errorf("the fixture adaptor does not reach the upstream")
}

func (adaptor *countingAdaptor) DoResponse(*gin.Context, *http.Response, *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	return nil, types.NewError(fmt.Errorf("the fixture adaptor does not reach the upstream"), types.ErrorCodeDoRequestFailed)
}

func (adaptor *countingAdaptor) GetModelList() []string { return nil }

func (adaptor *countingAdaptor) GetChannelName() string { return "counting" }

var _ relaychannel.Adaptor = (*countingAdaptor)(nil)

// inboundCall is the request one handler takes: the protocol it receives, the
// conversion the gate stands in front of, and the handler itself.
type inboundCall struct {
	protocol   string
	conversion string
	handler    func(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError
}

var inboundCalls = []inboundCall{
	{
		protocol:   "chat",
		conversion: "openai",
		handler: func(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
			return TextHelper(c, info)
		},
	},
	{
		protocol:   "responses",
		conversion: "responses",
		handler: func(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
			_, _, _, apiErr := PrepareResponsesRequest(c, info, info.Request.(*dto.OpenAIResponsesRequest))
			return apiErr
		},
	},
	{
		protocol:   "claude",
		conversion: "claude",
		handler: func(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
			return ClaudeHelper(c, info)
		},
	},
	{
		protocol:   "gemini",
		conversion: "gemini",
		handler: func(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
			return GeminiHelper(c, info)
		},
	},
}

// newInboundRequest builds the gin context and relay info a handler reads for a
// request of the call's protocol on the given channel type. Pass-through is off
// because only the converting branch of a handler sits behind the gate.
func newInboundRequest(t *testing.T, call inboundCall, channelType int) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelId, 1)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://upstream.invalid")
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "fixture-model")

	var request dto.Request
	switch call.protocol {
	case "chat":
		request = &dto.GeneralOpenAIRequest{Model: "fixture-model", Messages: []dto.Message{{Role: "user", Content: "ping"}}}
	case "responses":
		request = &dto.OpenAIResponsesRequest{Model: "fixture-model", Input: []byte(`"ping"`)}
	case "claude":
		request = &dto.ClaudeRequest{Model: "fixture-model", MaxTokens: common.GetPointer(uint(64)), Messages: []dto.ClaudeMessage{{Role: "user", Content: "ping"}}}
	case "gemini":
		request = &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}}}
	}

	var relayInfo *relaycommon.RelayInfo
	switch call.protocol {
	case "chat":
		relayInfo = relaycommon.GenRelayInfoOpenAI(c, request)
	case "responses":
		relayInfo = relaycommon.GenRelayInfoResponses(c, request.(*dto.OpenAIResponsesRequest))
	case "claude":
		relayInfo = relaycommon.GenRelayInfoClaude(c, request)
	case "gemini":
		relayInfo = relaycommon.GenRelayInfoGemini(c, request)
	}
	relayInfo.RequestURLPath = c.Request.URL.Path
	relayInfo.InitChannelMeta(c)
	return c, relayInfo
}

// TestInboundHandlersRejectAChannelThatDoesNotServeTheProtocol covers the
// channels with no native relay format: MokaAI serves embeddings only, and the
// task relay serves Kling. The protocol bridge has nothing to convert to and
// from on such a channel, so an inbound text protocol is refused with a 400 that
// skips retries and never reaches the converter. Reaching it and discarding the
// body would still run the channel's conversion, which is what the gate exists
// to prevent.
func TestInboundHandlersRejectAChannelThatDoesNotServeTheProtocol(t *testing.T) {
	for _, tc := range []struct {
		channelType int
		protocols   map[string]bool
	}{
		{channelType: constant.ChannelTypeMokaAI, protocols: map[string]bool{"chat": true, "responses": true, "claude": true, "gemini": true}},
		{channelType: constant.ChannelTypeKling, protocols: map[string]bool{"chat": true, "responses": true, "claude": true, "gemini": true}},
	} {
		for _, call := range inboundCalls {
			if !tc.protocols[call.protocol] {
				continue
			}
			adaptor := newCountingAdaptor(t)
			c, info := newInboundRequest(t, call, tc.channelType)

			apiErr := call.handler(c, info)

			require.NotNil(t, apiErr, "%s on channel type %d must be refused", call.protocol, tc.channelType)
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			assert.True(t, types.IsSkipRetryError(apiErr), "another channel must not be asked to serve the same body")
			assert.Equal(t, 0, adaptor.count(call.conversion),
				"%s on channel type %d must not reach the converter", call.protocol, tc.channelType)
		}
	}
}

// TestInboundHandlersBridgeEveryDirectionTheAdaptorDoesNotServe covers one
// channel per native format and asserts the two halves of the gate: a direction
// the adaptor already converts keeps that conversion, and every other direction
// is accepted instead of refused.
func TestInboundHandlersBridgeEveryDirectionTheAdaptorDoesNotServe(t *testing.T) {
	for _, tc := range []struct {
		channelType int
		// bridged lists the inbound protocols the adaptor has no converter for,
		// so the handler must accept the request without calling the converter.
		bridged []string
	}{
		{channelType: constant.ChannelTypeOpenAI},
		{channelType: constant.ChannelTypeCodex, bridged: []string{"chat", "claude", "gemini"}},
		{channelType: constant.ChannelTypeMoonshot, bridged: []string{"gemini"}},
		{channelType: constant.ChannelTypeAws, bridged: []string{"responses", "gemini"}},
		{channelType: constant.ChannelTypeVertexAi, bridged: []string{"responses"}},
	} {
		for _, call := range inboundCalls {
			adaptor := newCountingAdaptor(t)
			c, info := newInboundRequest(t, call, tc.channelType)

			apiErr := call.handler(c, info)

			// The counting adaptor errors from DoRequest, so every case ends with
			// a non-nil apiErr once the request is accepted. Whether the bridge
			// took the direction is still visible in which converter ran, so the
			// count is asserted for every case, error or not; only the refusal
			// check needs a nil-or-error branch.
			if slices.Contains(tc.bridged, call.protocol) {
				assert.Equal(t, 0, adaptor.count(call.conversion),
					"%s on channel type %d must be converted by the bridge, not the inbound converter",
					call.protocol, tc.channelType)
			} else {
				assert.Equal(t, 1, adaptor.count(call.conversion),
					"%s on channel type %d must keep its own conversion", call.protocol, tc.channelType)
			}
			if apiErr != nil {
				assert.NotEqual(t, types.ErrorCodeInvalidRequest, apiErr.GetErrorCode(),
					"%s must not be refused as an unsupported endpoint on channel type %d",
					call.protocol, tc.channelType)
				assert.NotEqual(t, http.StatusBadRequest, apiErr.StatusCode,
					"%s must not be refused with a 400 on channel type %d", call.protocol, tc.channelType)
			}
		}
	}
}

// TestInboundHandlersRefuseTheBridgedDirectionWithTheSwitchOff covers the
// rollback: switching the protocol bridge off must return the handler to the
// adaptor's own endpoints. Moonshot answers Gemini with "not implemented", so
// the request is refused with the original 400 before any converter runs, just
// as it was before the bridge existed.
func TestInboundHandlersRefuseTheBridgedDirectionWithTheSwitchOff(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.ProtocolBridgeEnabled
	settings.ProtocolBridgeEnabled = false
	t.Cleanup(func() { settings.ProtocolBridgeEnabled = previous })

	for _, call := range inboundCalls {
		if call.protocol != "gemini" {
			continue
		}
		adaptor := newCountingAdaptor(t)
		c, info := newInboundRequest(t, call, constant.ChannelTypeMoonshot)

		apiErr := call.handler(c, info)

		require.NotNil(t, apiErr, "with the bridge off Moonshot cannot serve Gemini")
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		assert.True(t, types.IsSkipRetryError(apiErr))
		assert.Equal(t, 0, adaptor.count(call.conversion),
			"the refused direction must not reach the converter")
	}
}
