package antigravity

import (
	"io"
	"net/http"
	"strings"
	"testing"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// corruptMidStreamUpstream is the replay that raised the ordering finding: a
// frame of the answer, a frame the merge refuses, and the upstream's own [DONE].
// Every format this lane serves reads the same upstream; the client's format
// decides what the shared handler would write around the refusal.
const corruptMidStreamUpstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}}

data: {"response":{"candidates":[

data: [DONE]

`

// TestStreamTerminalIsTheOneErrorFrame pins the byte order a client reads from a
// stream that broke after part of the answer was delivered. The reader marks
// the stream failed the moment it refuses the frame, so the shared Gemini
// handler skips every closing frame of the client's format: no finish_reason
// chunk, no [DONE] before the error, no message_stop, no response.completed.
// The one error frame this lane writes is the last frame of the answer (a Chat
// stream keeps its [DONE] after it, because the format cannot end without one).
func TestStreamTerminalIsTheOneErrorFrame(t *testing.T) {
	t.Run("chat", func(t *testing.T) {
		setStreamingTimeout(t)
		adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(corruptMidStreamUpstream)))
		info.Billing = &billingReplay{quota: 100}

		usage, apiErr := adaptor.DoResponse(c, resp, info)
		require.Nil(t, apiErr, "the delivered answer settles instead of being refunded")
		require.NotNil(t, usage)
		body := recorder.Body.String()

		assert.Contains(t, body, `"content":"hello"`, "the frame before the corruption reaches the client")
		assert.NotContains(t, body, `"finish_reason":"stop"`,
			"the shared handler's closing chunk is not written for a stream that already failed")
		assert.Equal(t, 1, countErrorFrames(body), "the client reads exactly one error frame")
		assert.Equal(t, 1, strings.Count(body, "data: [DONE]"), "exactly one [DONE] closes the stream")
		assertErrorFrameIsLast(t, body, "data: [DONE]")
		assert.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"),
			"the [DONE] the format requires follows the error frame and ends the stream")
	})

	t.Run("claude", func(t *testing.T) {
		setStreamingTimeout(t)
		adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(corruptMidStreamUpstream)))
		info.Billing = &billingReplay{quota: 100}
		info.RelayFormat = types.RelayFormatClaude

		usage, apiErr := adaptor.DoResponse(c, resp, info)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		body := recorder.Body.String()

		assert.Contains(t, body, "hello", "the frame before the corruption reaches the client")
		assert.Equal(t, 1, strings.Count(body, "event: error"), "the client reads exactly one error event")
		assert.Equal(t, 0, strings.Count(body, "event: message_stop"),
			"a client cannot stop on message_stop before it reads the error")
		assert.Equal(t, 0, strings.Count(body, `"stop_reason"`),
			"no message_delta states a stop reason after the stream failed")
		assert.True(t, strings.HasSuffix(strings.TrimSpace(body), "}"), "the error event is the last frame")
		assert.True(t, strings.HasPrefix(body[strings.LastIndex(body, "event: "):], "event: error"),
			"the last event of a failed stream is the error")
	})

	t.Run("responses", func(t *testing.T) {
		setStreamingTimeout(t)
		adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(corruptMidStreamUpstream)))
		info.Billing = &billingReplay{quota: 100}
		info.RelayFormat = types.RelayFormatOpenAIResponses
		info.RelayMode = relayconstant.RelayModeResponses

		usage, apiErr := adaptor.DoResponse(c, resp, info)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		body := recorder.Body.String()

		assert.Equal(t, 1, strings.Count(body, `"type":"response.failed"`), "the client reads one failure event")
		assert.Equal(t, 0, strings.Count(body, `"type":"response.completed"`),
			"no success terminal follows the failure")
		assert.True(t, strings.HasSuffix(strings.TrimSpace(body), "}"), "the failure event is the last frame")
		assert.True(t, strings.Contains(body[strings.LastIndex(body, "event: "):], "response.failed"),
			"the last event of a failed stream is its failure")
		assert.Contains(t, body, "invalid frame", "the failure event names the corruption")
	})
}

// A concluding frame the upstream itself wrote is content, not a closing frame
// the handler fabricated: the tail text and its finish reason reach the client,
// and the error frame still follows them as the last frame of the answer. The
// fabricated terminal the shared handler would add is absent, so the client
// reads one conclusion, one error and one [DONE].
func TestStreamKeepsTheUpstreamsOwnConclusionAndStillEndsOnTheError(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}}

data: {"response":{"candidates":[

data: {"response":{"candidates":[{"content":{"parts":[{"text":"tail"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":6,"totalTokenCount":16}}}

data: [DONE]

`
	setStreamingTimeout(t)
	adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(upstream)))
	info.Billing = &billingReplay{quota: 100}

	usage, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	body := recorder.Body.String()

	assert.Contains(t, body, `"content":"hello"`)
	assert.Contains(t, body, `"content":"tail"`, "the text after the corruption reaches the client")
	assert.Equal(t, 1, strings.Count(body, `"finish_reason":"stop"`),
		"only the upstream's own concluding frame states the reason; the handler adds no second one")
	assert.Equal(t, 1, countErrorFrames(body))
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"))
	assertErrorFrameIsLast(t, body, "data: [DONE]")
	assert.Less(t, strings.Index(body, `"finish_reason":"stop"`), strings.Index(body, `data: {"error"`),
		"the upstream's conclusion precedes the error that follows it")
}

// TestMergeFramesScopesPositionsToTheFrame covers the reviewer's shape: a frame
// that delivered two text parts, then a frame whose first part is a thought.
// The two frames no longer line up at position 0, so the text at position 1
// starts its own part instead of continuing the text the previous frame left
// there, and the citation naming position 1 follows the part it quotes.
func TestMergeFramesScopesPositionsToTheFrame(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"A"},{"text":"B"}]}}]}`),
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"think","thought":true},{"text":"b"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://b.example"}}],"groundingSupports":[{"segment":{"partIndex":1,"startIndex":0,"endIndex":1,"text":"b"},"groundingChunkIndices":[0]}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	parts := payload.Candidates[0].Content.Parts
	require.Len(t, parts, 4, "A, B, think and b stay four parts")
	assert.Equal(t, "A", parts[0].Text)
	assert.Equal(t, "B", parts[1].Text, "the text of the second frame does not join the text of the first")
	assert.Equal(t, "think", parts[2].Text)
	assert.Equal(t, "b", parts[3].Text)
	require.NotNil(t, payload.Candidates[0].GroundingMetadata)
	require.Len(t, payload.Candidates[0].GroundingMetadata.GroundingSupports, 1)
	assert.Equal(t, 3, payload.Candidates[0].GroundingMetadata.GroundingSupports[0].Segment.PartIndex,
		"the citation follows the part it quotes")

	// The part order is what makes the citation index meaningful, so it is
	// asserted on the bytes a client reads as well.
	assert.Less(t, strings.Index(string(merged), `"text":"B"`), strings.Index(string(merged), `"thought":true`),
		"the first frame's parts stay before the second frame's")
}

// TestStreamHealthyAnswerCrossesTheHandlerUnchanged is the other half of the
// rule: an answer that did not break keeps the terminal of its format. The
// failure mark is only written when a frame is refused, so a healthy stream
// must read exactly what the shared handler wrote.
func TestStreamHealthyAnswerCrossesTheHandlerUnchanged(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"complete"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1,"totalTokenCount":6}}}

data: [DONE]

`
	setStreamingTimeout(t)
	adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(upstream)))
	info.Billing = &billingReplay{quota: 100}

	usage, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	body := recorder.Body.String()
	assert.Contains(t, body, `"content":"complete"`)
	assert.Contains(t, body, `"finish_reason":"stop"`, "a healthy stream keeps its conclusion")
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"))
	assert.Equal(t, 0, countErrorFrames(body), "a healthy stream writes no error frame")
	assert.NotContains(t, body, "\n\n\n", "the handler adds no blank line of its own")
	assert.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"), "the stream ends on its one terminal")
}

// An upstream that answers 200 and writes only blank data lines and a comment
// states no answer at all. It must take the 502 path — as an upstream that
// wrote nothing does — and not settle as an empty completion.
func TestStreamRefusesAnUpstreamThatWroteOnlyFraming(t *testing.T) {
	const upstream = ": keepalive\n\ndata:\n\ndata:   \n\n"
	setStreamingTimeout(t)
	body := &recordingBody{reader: strings.NewReader(upstream)}
	adaptor, c, recorder, info, resp := newStreamResponse(t, body)

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "a stream that stated no frame produced nothing")
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Empty(t, recorder.Body.String(), "no chunk is written when the answer never started")
	assert.Equal(t, 1, body.closeCount(), "DoResponse owns the body it consumed")
}
