package mokaai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel/channeltest"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The relay converts an embedding request through ConvertEmbeddingRequest.
// It used to be `return request, nil`, which sent the OpenAI input shapes
// straight to Moka while the real mapping only ran on a path the embedding
// handler never takes.
func TestConvertEmbeddingRequestAppliesTheMokaMapping(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{name: "a single string becomes one entry", input: `"a cat"`, want: []string{"a cat"}},
		{name: "a string array keeps its order", input: `["a","b","c"]`, want: []string{"a", "b", "c"}},
		{name: "an empty array stays empty", input: `[]`, want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var request dto.EmbeddingRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"model":"m3e-large","input":`+tt.input+`}`, &request))

			converted, err := (&Adaptor{}).ConvertEmbeddingRequest(nil, nil, request)
			require.NoError(t, err)
			embedding, ok := converted.(*dto.EmbeddingRequest)
			require.True(t, ok, "converted request = %T", converted)
			assert.Equal(t, "m3e-large", embedding.Model)
			assert.Equal(t, tt.want, embedding.Input)
		})
	}
}

// The mapping must also run on the chat-shaped converter, because the channel
// test and the passthrough paths reach the adaptor through it.
func TestConvertOpenAIRequestMapsAnEmbeddingBody(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{Model: "m3e-base", Input: []any{"first", "second"}}
	info := &relaycommon.RelayInfo{RelayMode: constant.RelayModeEmbeddings}

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, request)
	require.NoError(t, err)
	embedding := converted.(*dto.EmbeddingRequest)
	assert.Equal(t, []string{"first", "second"}, embedding.Input)
}

// The embedding response used to carry a hardcoded model name, so the client
// read a Baidu embedding model back from a Moka channel.
func TestEmbeddingResponseKeepsTheUpstreamModel(t *testing.T) {
	response := &dto.EmbeddingResponse{
		Object: "list",
		Data:   []dto.EmbeddingResponseItem{{Object: "embedding", Index: 0, Embedding: []float64{0.5}}},
		Model:  "m3e-large",
	}
	converted := embeddingResponseMoka2OpenAI(response)
	assert.Equal(t, "m3e-large", converted.Model)
	assert.Equal(t, "list", converted.Object)
	require.Len(t, converted.Data, 1)
	assert.Equal(t, []float64{0.5}, converted.Data[0].Embedding)
}

// A chat request is refused with the endpoint refusal rather than converting
// into a body the upstream address cannot serve.
func TestChatRequestIsRefused(t *testing.T) {
	info := &relaycommon.RelayInfo{RelayMode: constant.RelayModeChatCompletions}
	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, &dto.GeneralOpenAIRequest{Model: "m3e-large"})
	channeltest.AssertUnsupportedEndpoint(t, converted, err)
}

// DoResponse used to fall through an empty default arm, returning a nil usage
// that the relay asserts on. It now names the endpoint instead.
func TestDoResponseRefusesAnUnconvertedMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{RelayMode: constant.RelayModeChatCompletions}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`{"choices":[]}`)),
	}

	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "an empty default arm returns a nil usage the caller asserts on")
	assert.Nil(t, usage)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeConvertRequestFailed, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr))
}

// The relay hands the upstream response to the handler and expects the handler
// to own the body. This refusal returns before any handler runs, so the adaptor
// closes the body itself; otherwise a retry loop over the channel strands one
// connection per attempt.
func TestDoResponseClosesTheBodyOnItsRefusal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{RelayMode: constant.RelayModeChatCompletions}
	tracked := &mockTrackingBody{Reader: strings.NewReader(`{"choices":[]}`)}
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: tracked}

	_, apiErr := (&Adaptor{}).DoResponse(c, resp, info)

	require.NotNil(t, apiErr)
	assert.True(t, tracked.closed, "the adaptor's own refusal must close the upstream body")
}

type mockTrackingBody struct {
	io.Reader
	closed bool
}

func (b *mockTrackingBody) Read(p []byte) (int, error) { return b.Reader.Read(p) }

func (b *mockTrackingBody) Close() error {
	b.closed = true
	return nil
}

// The endpoint follows the relay mode, so an embedding request for a model
// outside the m3e family is still addressed at the embedding endpoint.
func TestGetRequestURLFollowsTheRelayMode(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode: constant.RelayModeEmbeddings,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl:    "https://api.moka.ai",
			UpstreamModelName: "custom-embedding",
		},
	}
	url, err := (&Adaptor{}).GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://api.moka.ai/embeddings", url)

	info.RelayMode = constant.RelayModeChatCompletions
	_, err = (&Adaptor{}).GetRequestURL(info)
	assert.Error(t, err, "a mode the adaptor cannot convert must not be addressed")
}
