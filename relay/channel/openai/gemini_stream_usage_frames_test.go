package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// A Gemini client reads its counts from usageMetadata, and a chat upstream
// reports them in the same chunk that ends the answer — or in one last chunk
// with no choices. These tests drive the real OaiStreamHandler and read the
// bytes it wrote, because the frame count the client sees is what regressed:
// each empty chunk after the terminal frame once became another usage event.

const geminiUsageStreamModel = "gemini-2.5-flash"

func geminiUsageStreamText(text string) string {
	return `data: {"id":"c1","model":"` + geminiUsageStreamModel + `","choices":[{"index":0,"delta":{"content":"` + text + `"}}]}` + "\n\n"
}

// geminiUsageStreamFinish is the chunk that ends the answer. It carries usage
// when the upstream reports the totals in the same chunk as the finish reason.
func geminiUsageStreamFinish(usage string) string {
	if usage == "" {
		return `data: {"id":"c1","model":"` + geminiUsageStreamModel + `","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	}
	return `data: {"id":"c1","model":"` + geminiUsageStreamModel + `","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":` + usage + `}` + "\n\n"
}

// geminiUsageStreamEmpty is a chunk carrying no choices and no usage.
func geminiUsageStreamEmpty() string {
	return `data: {"id":"c1","model":"` + geminiUsageStreamModel + `","choices":[]}` + "\n\n"
}

func geminiUsageStreamDone() string { return "data: [DONE]\n\n" }

// runGeminiUsageStream feeds an event stream to the real handler with the
// conversion state a Gemini client's request leaves behind, and returns the
// frames the client actually received.
func runGeminiUsageStream(t *testing.T, stream string) ([]string, *types.NewAPIError) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/"+geminiUsageStreamModel+":streamGenerateContent", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatGemini,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: geminiUsageStreamModel},
	}
	info.SetEstimatePromptTokens(20)

	_, apiErr := OaiStreamHandler(c, info, resp)

	frames := make([]string, 0, 4)
	for line := range strings.SplitSeq(recorder.Body.String(), "\n") {
		payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		frames = append(frames, payload)
	}
	return frames, apiErr
}

// The counts reach the client once, on the frame that ends the answer, and the
// empty chunk the upstream sends afterwards adds no frame of its own. Before
// the emitted guard, that empty chunk produced a second usage-only event, so a
// client counting events saw the answer end twice.
func TestGeminiStreamEndsOnOneUsageFrame(t *testing.T) {
	for _, trailing := range []int{0, 1, 3} {
		name := "no empty chunk"
		if trailing > 0 {
			name = "empty chunks: " + strings.Repeat("one,", trailing)
		}
		t.Run(name, func(t *testing.T) {
			stream := geminiUsageStreamText("hi") +
				geminiUsageStreamFinish(`{"prompt_tokens":6,"completion_tokens":100,"total_tokens":106}`) +
				strings.Repeat(geminiUsageStreamEmpty(), trailing) +
				geminiUsageStreamDone()

			frames, apiErr := runGeminiUsageStream(t, stream)
			require.Nil(t, apiErr)

			require.Len(t, frames, 2, "the client reads the text frame and one terminal frame:\n%s", strings.Join(frames, "\n"))
			terminal := gjson.Parse(frames[len(frames)-1])
			assert.Equal(t, "STOP", terminal.Get("candidates.0.finishReason").String())
			assert.Equal(t, int64(6), terminal.Get("usageMetadata.promptTokenCount").Int())
			assert.Equal(t, int64(100), terminal.Get("usageMetadata.candidatesTokenCount").Int())
			assert.Equal(t, int64(106), terminal.Get("usageMetadata.totalTokenCount").Int())
			assert.Zero(t, gjson.Parse(frames[0]).Get("usageMetadata.totalTokenCount").Int(),
				"the text frame reports no counts, and the estimate stands in for none of them")
		})
	}
}

// A usage-only tail chunk is how some upstreams report the totals. It becomes
// the last event, and the finalize pass adds nothing after it.
func TestGeminiStreamCarriesUsageFromATailChunkOnce(t *testing.T) {
	stream := geminiUsageStreamText("hi") +
		geminiUsageStreamFinish("") +
		`data: {"id":"c1","model":"` + geminiUsageStreamModel + `","choices":[],"usage":{"prompt_tokens":6,"completion_tokens":100,"total_tokens":106}}` + "\n\n" +
		geminiUsageStreamDone()

	frames, apiErr := runGeminiUsageStream(t, stream)
	require.Nil(t, apiErr)

	require.Len(t, frames, 3, "text frame, terminal frame, and the one usage event:\n%s", strings.Join(frames, "\n"))
	usageFrame := gjson.Parse(frames[len(frames)-1])
	assert.Empty(t, usageFrame.Get("candidates").Array(), "the usage event carries no candidate")
	assert.Equal(t, int64(6), usageFrame.Get("usageMetadata.promptTokenCount").Int())
	assert.Equal(t, int64(100), usageFrame.Get("usageMetadata.candidatesTokenCount").Int())
	assert.Equal(t, int64(106), usageFrame.Get("usageMetadata.totalTokenCount").Int())
}

// When the upstream never reports usage, the handler still settles the request
// with its own estimate. That estimate is not the converter's: the handler
// passes it through SetUsage, which is the path M120 owns. What this pins is
// that the converter does not add a usage event for it — the client reads the
// text frame and the terminal frame, and nothing after them.
func TestGeminiStreamDoesNotEmitAnExtraUsageFrameForAnEstimate(t *testing.T) {
	stream := geminiUsageStreamText("hi") +
		geminiUsageStreamFinish("") +
		geminiUsageStreamEmpty() +
		geminiUsageStreamDone()

	frames, apiErr := runGeminiUsageStream(t, stream)
	require.Nil(t, apiErr)

	require.Len(t, frames, 3, "text, terminal, and the handler's own usage event:\n%s", strings.Join(frames, "\n"))
	// The estimate the handler passes through SetUsage (relay/channel/openai/
	// relay-openai.go builds it when the stream carried no usage) still lands on
	// the terminal frame. M120 owns that source; this test only pins that the
	// converter's empty-chunk branch adds no frame of its own.
	terminal := gjson.Parse(frames[1])
	assert.Equal(t, "STOP", terminal.Get("candidates.0.finishReason").String())
	last := gjson.Parse(frames[2])
	assert.Equal(t, int64(20), last.Get("usageMetadata.totalTokenCount").Int(),
		"the estimate is the handler's, marked by being on its own usage event")
}

// An upstream may send the frame that ends the answer with one total and then
// correct it in a chunk with no choices. The correction has to reach the client:
// otherwise it reads the earlier numbers, and when the finish frame carried none
// at all it never reads any.
func TestGeminiStreamCarriesACorrectedTotalAfterTheAnswerEnded(t *testing.T) {
	cases := []struct {
		name  string
		usage string
	}{
		{name: "finish frame carries an earlier total", usage: `{"prompt_tokens":6,"completion_tokens":50,"total_tokens":56}`},
		{name: "finish frame carries zero counts", usage: `{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream := geminiUsageStreamText("hi") +
				geminiUsageStreamFinish(tc.usage) +
				`data: {"id":"c1","model":"` + geminiUsageStreamModel + `","choices":[],"usage":{"prompt_tokens":6,"completion_tokens":100,"total_tokens":106}}` + "\n\n" +
				geminiUsageStreamDone()

			frames, apiErr := runGeminiUsageStream(t, stream)
			require.Nil(t, apiErr)

			require.Len(t, frames, 3, "text, terminal, and the corrected usage event:\n%s", strings.Join(frames, "\n"))
			correction := gjson.Parse(frames[len(frames)-1])
			assert.Empty(t, correction.Get("candidates").Array())
			assert.Equal(t, int64(6), correction.Get("usageMetadata.promptTokenCount").Int())
			assert.Equal(t, int64(100), correction.Get("usageMetadata.candidatesTokenCount").Int())
			assert.Equal(t, int64(106), correction.Get("usageMetadata.totalTokenCount").Int())
		})
	}
}
