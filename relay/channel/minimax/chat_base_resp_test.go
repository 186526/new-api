package minimax

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	rootconstant "github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MiniMax reports a refused chat completion in an HTTP 200 body's
// base_resp.status_code. Reverting checkChatBaseResp makes every case below
// answer 200 with the relay's empty answer instead of the upstream failure.
func TestChatFailureCarriedInHTTP200(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		isStream    bool
		wantStatus  int
		wantSkip    bool
		wantCode    string
		wantMessage string
	}{
		{
			name:        "auth failure is retryable",
			body:        `{"base_resp":{"status_code":1004,"status_msg":"login fail"}}`,
			wantStatus:  http.StatusBadGateway,
			wantCode:    "1004",
			wantMessage: "login fail",
		},
		{
			name:       "insufficient balance is retryable",
			body:       `{"base_resp":{"status_code":1008,"status_msg":"insufficient balance"}}`,
			wantStatus: http.StatusBadGateway,
			wantCode:   "1008",
		},
		{
			name:        "invalid parameters are the request's own fault",
			body:        `{"base_resp":{"status_code":2013,"status_msg":"invalid params"}}`,
			wantStatus:  http.StatusBadRequest,
			wantSkip:    true,
			wantCode:    "2013",
			wantMessage: "invalid params",
		},
		{
			name:       "token limit is the request's own fault",
			body:       `{"base_resp":{"status_code":1039,"status_msg":"token limit"}}`,
			wantStatus: http.StatusBadRequest,
			wantSkip:   true,
			wantCode:   "1039",
		},
		{
			name:       "invalid output content is the request's own fault",
			body:       `{"base_resp":{"status_code":1027,"status_msg":"invalid output"}}`,
			wantStatus: http.StatusBadRequest,
			wantSkip:   true,
			wantCode:   "1027",
		},
		{
			name:       "a refusal in a stream is framed as one data event",
			body:       "data: {\"base_resp\":{\"status_code\":1002,\"status_msg\":\"rate limited\"}}\n\n",
			isStream:   true,
			wantStatus: http.StatusBadGateway,
			wantCode:   "1002",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiErr := checkChatBaseResp(newResponse(tt.body), tt.isStream)
			require.NotNil(t, apiErr, "a base_resp failure must not be read as a successful answer")
			assert.Equal(t, tt.wantStatus, apiErr.StatusCode)
			assert.Equal(t, tt.wantSkip, types.IsSkipRetryError(apiErr))
			assert.Equal(t, tt.wantCode, string(apiErr.GetErrorCode()))
			if tt.wantMessage != "" {
				assert.Contains(t, apiErr.Error(), tt.wantMessage)
			}
		})
	}
}

// A successful answer, a request without base_resp and a body that is not the
// MiniMax envelope all pass through with every byte intact.
func TestChatSuccessKeepsTheAnswer(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
	}{
		{name: "success", body: `{"choices":[{"message":{"content":"hi"}}],"base_resp":{"status_code":0,"status_msg":""}}`},
		{name: "no base_resp", body: `{"choices":[{"message":{"content":"hi"}}]}`},
		{name: "not json", body: `not the envelope`},
	} {
		for _, isStream := range []bool{false, true} {
			t.Run(tt.name, func(t *testing.T) {
				resp := newResponse(tt.body)
				require.Nil(t, checkChatBaseResp(resp, isStream))
				replayed, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				assert.Equal(t, tt.body, string(replayed), "the answer must reach the handler unchanged")
			})
		}
	}
}

// The first event of a healthy stream routinely carries a large text delta:
// MiniMax escapes the text as JSON and the same DoResponse serves Anthropic
// bodies. A probe bounded by bufio's default 4 KiB line buffer answered such a
// stream with 500 read_response_body_failed.
func TestChatProbeReadsAFirstEventLargerThanTheLineBuffer(t *testing.T) {
	delta := strings.Repeat("a", 8<<10)
	body := `data: {"base_resp":{"status_code":0},"choices":[{"delta":{"content":"` + delta + `"}}]}` + "\n\n" +
		"data: [DONE]\n\n"
	require.Greater(t, len(body)-len("data: [DONE]\n\n"), 4<<10, "the first event must cross bufio's 4 KiB line buffer")

	resp := newResponse(body)
	require.Nil(t, checkChatBaseResp(resp, true), "a first event past the line buffer is not a read failure")
	replayed, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, body, string(replayed), "the answer must reach the handler unchanged")
}

// The probe of a stream stops at the end of the first event, so a long answer
// still reaches the handler whole and unread.
func TestChatSuccessKeepsTheRestOfTheStream(t *testing.T) {
	const body = "data: {\"base_resp\":{\"status_code\":0},\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"b\"}}]}\n\ndata: [DONE]\n\n"
	resp := newResponse(body)
	require.Nil(t, checkChatBaseResp(resp, true))
	replayed, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, body, string(replayed))
}

func TestDoResponseRejectsTheFailureItWouldHaveDropped(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayMode: constant.RelayModeChatCompletions,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       rootconstant.ChannelTypeMiniMax,
			UpstreamModelName: "MiniMax-M3.1-Flash",
		},
	}
	resp := newResponse(`{"base_resp":{"status_code":2013,"status_msg":"invalid params"}}`)
	resp.StatusCode = http.StatusOK

	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "the rejection must reach the client instead of an empty 200")
	assert.Nil(t, usage)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Empty(t, recorder.Body.String())
}

func newResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// trackingBody records whether the adaptor closed the upstream body.
type trackingBody struct {
	io.Reader
	closed bool
}

func (b *trackingBody) Read(p []byte) (int, error) { return b.Reader.Read(p) }

func (b *trackingBody) Close() error {
	b.closed = true
	return nil
}

// The relay hands the upstream response to the handler and expects the handler
// to own the body. A refusal the adaptor answers itself returns before the
// OpenAI or Claude handler runs, so the adaptor must close the body on those
// paths; otherwise every refused request on the channel strands a connection.
func TestDoResponseClosesTheBodyOnItsOwnRefusals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name string
		body string
	}{
		{name: "refusal in a JSON answer", body: `{"base_resp":{"status_code":2013,"status_msg":"invalid params"}}`},
		{name: "refusal in a stream", body: "data: {\"base_resp\":{\"status_code\":1002,\"status_msg\":\"rate limited\"}}\n\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

			info := &relaycommon.RelayInfo{
				RelayMode: constant.RelayModeChatCompletions,
				IsStream:  strings.HasPrefix(tt.body, "data:"),
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       rootconstant.ChannelTypeMiniMax,
					UpstreamModelName: "MiniMax-M3.1-Flash",
				},
			}
			tracked := &trackingBody{Reader: strings.NewReader(tt.body)}
			resp := &http.Response{StatusCode: http.StatusOK, Body: tracked}

			_, apiErr := (&Adaptor{}).DoResponse(c, resp, info)

			require.NotNil(t, apiErr, "this path must refuse the answer")
			assert.True(t, tracked.closed, "the adaptor's own refusal must close the upstream body")
		})
	}
}

// A body that fails mid-read is also owned by the adaptor once it decides the
// answer is unreadable.
func TestDoResponseClosesTheBodyWhenTheProbeFails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayMode: constant.RelayModeChatCompletions,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       rootconstant.ChannelTypeMiniMax,
			UpstreamModelName: "MiniMax-M3.1-Flash",
		},
	}
	tracked := &trackingBody{Reader: failingReader{}}
	resp := &http.Response{StatusCode: http.StatusOK, Body: tracked}

	_, apiErr := (&Adaptor{}).DoResponse(c, resp, info)

	require.NotNil(t, apiErr)
	assert.True(t, tracked.closed, "a body the adaptor cannot read is still the adaptor's to close")
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("upstream reset") }
