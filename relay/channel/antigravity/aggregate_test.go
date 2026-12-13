package antigravity

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// groundingCandidates is the shape both the merge tests and the non-stream
// lane read back: the per-candidate fields the merge must not drop.
type groundingCandidates struct {
	Candidates []struct {
		Content struct {
			Role  string `json:"role"`
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason  string `json:"finishReason"`
		Index         *int   `json:"index"`
		SafetyRatings []struct {
			Category    string `json:"category"`
			Probability string `json:"probability"`
		} `json:"safetyRatings"`
		GroundingMetadata *struct {
			WebSearchQueries   []string `json:"webSearchQueries"`
			ImageSearchQueries []string `json:"imageSearchQueries"`
			GroundingChunks    []struct {
				Web struct {
					URI string `json:"uri"`
				} `json:"web"`
			} `json:"groundingChunks"`
			GroundingSupports []struct {
				Segment struct {
					PartIndex  int    `json:"partIndex"`
					StartIndex int    `json:"startIndex"`
					EndIndex   int    `json:"endIndex"`
					Text       string `json:"text"`
				} `json:"segment"`
				GroundingChunkIndices []int `json:"groundingChunkIndices"`
			} `json:"groundingSupports"`
		} `json:"groundingMetadata"`
	} `json:"candidates"`
	PromptFeedback *struct {
		BlockReason   string `json:"blockReason"`
		SafetyRatings []struct {
			Category string `json:"category"`
		} `json:"safetyRatings"`
	} `json:"promptFeedback"`
	UsageMetadata *struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
		TotalTokenCount      int `json:"totalTokenCount"`
		PromptTokensDetails  []struct {
			Modality   string `json:"modality"`
			TokenCount int    `json:"tokenCount"`
		} `json:"promptTokensDetails"`
		CandidatesTokensDetails []struct {
			Modality   string `json:"modality"`
			TokenCount int    `json:"tokenCount"`
		} `json:"candidatesTokensDetails"`
	} `json:"usageMetadata"`
	ModelVersion string `json:"modelVersion"`
}

func decodeMerged(t *testing.T, merged []byte) groundingCandidates {
	t.Helper()
	var payload groundingCandidates
	require.NoError(t, json.Unmarshal(merged, &payload), "merged body is not valid json: %s", merged)
	return payload
}

// Grounding metadata is the citation list a non-streaming client reads. It
// arrives on later frames and used to be dropped by the merge entirely.
func TestMergeFramesKeepsGroundingMetadata(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"To"}]},"groundingMetadata":{"webSearchQueries":["weather tokyo"],"imageSearchQueries":["tokyo sky"],"groundingChunks":[{"web":{"uri":"https://a.example","title":"A"}}],"groundingSupports":[{"segment":{"partIndex":0,"startIndex":0,"endIndex":2,"text":"To"},"groundingChunkIndices":[0]}]}}]}`),
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"kyo"}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["weather tokyo","weather osaka"],"groundingChunks":[{"web":{"uri":"https://b.example","title":"B"}}],"groundingSupports":[{"segment":{"partIndex":0,"startIndex":0,"endIndex":5,"text":"Tokyo"},"groundingChunkIndices":[1]}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5},"modelVersion":"gemini-4-hydrogen"}`),
	}

	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	candidate := payload.Candidates[0]
	require.Len(t, candidate.Content.Parts, 1)
	assert.Equal(t, "Tokyo", candidate.Content.Parts[0].Text, "split text is joined")
	assert.Equal(t, "STOP", candidate.FinishReason)
	assert.Equal(t, "gemini-4-hydrogen", payload.ModelVersion)

	require.NotNil(t, candidate.GroundingMetadata, "groundingMetadata must survive the merge")
	grounding := candidate.GroundingMetadata
	assert.Equal(t, []string{"weather tokyo", "weather osaka"}, grounding.WebSearchQueries, "queries are a deduplicated union")
	assert.Equal(t, []string{"tokyo sky"}, grounding.ImageSearchQueries)
	require.Len(t, grounding.GroundingChunks, 2, "chunks accumulate across frames")
	assert.Equal(t, "https://a.example", grounding.GroundingChunks[0].Web.URI)
	assert.Equal(t, "https://b.example", grounding.GroundingChunks[1].Web.URI)
	require.Len(t, grounding.GroundingSupports, 2, "supports accumulate across frames")
	assert.Equal(t, []int{0}, grounding.GroundingSupports[0].GroundingChunkIndices)
	assert.Equal(t, []int{1}, grounding.GroundingSupports[1].GroundingChunkIndices,
		"chunk indices are cumulative across frames, the way the streaming lane reads them")
	assert.Equal(t, "Tokyo", grounding.GroundingSupports[1].Segment.Text)
}

// A request with n>1 gets one candidate per choice. The merge used to keep
// candidates[0] only, so every other choice disappeared from the answer.
func TestMergeFramesKeepsEveryCandidate(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"A"}]}},{"index":1,"content":{"role":"model","parts":[{"text":"X"}]}}]}`),
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"B"}]},"finishReason":"STOP","safetyRatings":[{"category":"HARM_CATEGORY_HARASSMENT","probability":"NEGLIGIBLE"}]},{"index":1,"content":{"parts":[{"text":"Y"}]},"finishReason":"MAX_TOKENS"}]}`),
	}

	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 2, "every candidate reaches the client")
	for position, want := range []struct {
		index     int
		text      string
		finish    string
		hasSafety bool
	}{
		{0, "AB", "STOP", true},
		{1, "XY", "MAX_TOKENS", false},
	} {
		candidate := payload.Candidates[position]
		require.NotNil(t, candidate.Index, "candidate %d keeps its index", want.index)
		assert.Equal(t, want.index, *candidate.Index)
		require.Len(t, candidate.Content.Parts, 1)
		assert.Equal(t, want.text, candidate.Content.Parts[0].Text, "candidate %d text", want.index)
		assert.Equal(t, want.finish, candidate.FinishReason, "candidate %d keeps its own finishReason", want.index)
		if want.hasSafety {
			require.Len(t, candidate.SafetyRatings, 1, "safetyRatings reach the client")
			assert.Equal(t, "HARM_CATEGORY_HARASSMENT", candidate.SafetyRatings[0].Category)
		}
	}
}

// Usage arrives in pieces: the prompt count on the first frame, the completion
// counts on the last. Taking the last frame whole dropped the prompt count.
func TestMergeFramesMergesSplitUsage(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"A"}]}}],"usageMetadata":{"promptTokenCount":3,"totalTokenCount":3,"promptTokensDetails":[{"modality":"TEXT","tokenCount":3}]}}`),
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"B"}]},"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":2,"thoughtsTokenCount":1,"totalTokenCount":6,"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":2}]}}`),
	}

	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.NotNil(t, payload.UsageMetadata)
	usage := payload.UsageMetadata
	assert.Equal(t, 3, usage.PromptTokenCount, "a later frame without the prompt count keeps it")
	assert.Equal(t, 2, usage.CandidatesTokenCount)
	assert.Equal(t, 1, usage.ThoughtsTokenCount)
	assert.Equal(t, 6, usage.TotalTokenCount)
	require.Len(t, usage.PromptTokensDetails, 1)
	assert.Equal(t, 3, usage.PromptTokensDetails[0].TokenCount)
	require.Len(t, usage.CandidatesTokensDetails, 1)
	assert.Equal(t, 2, usage.CandidatesTokensDetails[0].TokenCount)
}

// A blocked prompt is answered with promptFeedback and no candidates. The merge
// used to refuse it as an answer without content, so the client never read why
// the request was blocked.
func TestMergeFramesAcceptsAPromptFeedbackOnlyAnswer(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"promptFeedback":{"blockReason":"SAFETY","safetyRatings":[{"category":"HARM_CATEGORY_HATE_SPEECH","probability":"NEGLIGIBLE"}]},"usageMetadata":{"promptTokenCount":4,"totalTokenCount":4}}`),
	}

	merged, err := mergeFrames(frames)
	require.NoError(t, err, "a prompt block is a complete answer, not a broken stream")
	payload := decodeMerged(t, merged)
	require.NotNil(t, payload.PromptFeedback)
	assert.Equal(t, "SAFETY", payload.PromptFeedback.BlockReason)
	require.Len(t, payload.PromptFeedback.SafetyRatings, 1)
	assert.Empty(t, payload.Candidates)
	require.NotNil(t, payload.UsageMetadata)
	assert.Equal(t, 4, payload.UsageMetadata.PromptTokenCount)
}

// An answer with neither candidates nor a prompt block carries nothing the
// client can read, and that stays an error.
func TestMergeFramesRejectsAnEmptyAnswer(t *testing.T) {
	_, err := mergeFrames([][]byte{[]byte(`{"usageMetadata":{"promptTokenCount":4}}`)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no content parts")
}

// A corrupt frame is not the same as a frame that never arrived. Skipping it
// silently turned a damaged upstream answer into a shorter valid one.
func TestMergeFramesRejectsACorruptFrame(t *testing.T) {
	_, err := mergeFrames([][]byte{[]byte(`{"candidates":[{"content":{"parts":[{"text":"A"}]}}]}`), []byte(`not json`)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid")
	assert.Contains(t, err.Error(), "frame")

	_, err = mergeFrames([][]byte{[]byte(`[]`)})
	require.Error(t, err, "a frame that is not a JSON object is corrupt")
	assert.Contains(t, err.Error(), "frame")
}

// The same rule covers the SSE reader that feeds the non-stream merge.
func TestUnwrapResponseBodyRejectsACorruptFrame(t *testing.T) {
	body := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"A\"}]}}]}}\n\n" +
		"data: {\"response\":{\"candidates\":[\n\n"

	_, err := unwrapResponseBody([]byte(body))
	require.Error(t, err, "a corrupt frame must not be skipped")
	assert.Contains(t, err.Error(), "invalid")
	assert.Contains(t, err.Error(), "frame")
}

// The streaming reader cannot fail a Read for a frame mid-stream without
// cutting the frames after it, so it records the first failure, keeps delivering
// what it can read, and ends on that failure instead of a [DONE] once the
// upstream says the answer is complete.
func TestUnwrapReaderRecordsACorruptFrame(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"kept"}]}}]}}

data: {"response":{"candidates":[

data: [DONE]

`
	reader := newUnwrapReader(io.NopCloser(strings.NewReader(upstream)), nil)
	output, readErr := io.ReadAll(reader)
	require.Error(t, readErr, "the read ends on the refused frame")
	assert.Contains(t, readerErrText(readErr), "invalid")
	assert.Contains(t, readerErrText(readErr), "frame")
	assert.Contains(t, string(output), `"parts":[{"text":"kept"}]`, "the readable frame still reaches the client")
	assert.NotContains(t, string(output), "data: [DONE]", "a refused frame must not be reported as a complete answer")
	assert.Equal(t, 1, reader.parsedFrames(), "the readable frame is counted as delivered")
}

// The reviewer's replay of a frame that is an object but carries no response:
// the answer before it and the tail after it still reach the client, and the
// refused frame is not counted as delivered.
func TestUnwrapReaderClosesAnUndeliverableFrameWithoutLosingTheTail(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}]}}

data: {"response":42}

data: {"response":{"candidates":[{"content":{"parts":[{"text":"tail"}]},"finishReason":"STOP"}]}}

data: [DONE]

`
	reader := newUnwrapReader(io.NopCloser(strings.NewReader(upstream)), nil)
	output, readErr := io.ReadAll(reader)
	require.Error(t, readErr, "the read ends on the frame it refused")
	assert.Contains(t, readerErrText(readErr), "invalid")
	assert.Contains(t, readerErrText(readErr), "frame")
	body := string(output)
	assert.Contains(t, body, `"hello"`, "the frame before the refusal reaches the client")
	assert.Contains(t, body, `"tail"`, "the frame after the refusal reaches the client")
	assert.NotContains(t, body, "data: [DONE]", "a stream that lost a frame is not reported as complete")
	assert.Equal(t, 2, reader.parsedFrames(), "only the frames handed to the client are counted")
}

func readerErrText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// The reviewer's first replay: the whole answer is one unreadable frame and a
// [DONE]. It must be refused before the handler writes anything, so the client
// never reads a start chunk, a fabricated stop and a success marker for an
// answer that never existed.
func TestStreamLaneRefusesACorruptFirstFrame(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[

data: [DONE]

`
	setStreamingTimeout(t)
	body := &recordingBody{reader: strings.NewReader(upstream)}
	adaptor, c, recorder, info, resp := newStreamResponse(t, body)

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "a stream whose only frame is unreadable produced nothing")
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Empty(t, recorder.Body.String(), "no chunk is written when the answer never started")
	assert.Equal(t, 1, body.closeCount(), "DoResponse owns the body it consumed")
}

// A stream whose first frame names a failure is refused before anything is
// written, exactly like one whose first frame cannot be parsed. The earlier
// code treated a null or a response.failed envelope as a missing member and
// started the stream on it, so the client read a 200, a stop and [DONE].
func TestStreamLaneRefusesAFirstFrameThatStatesAFailure(t *testing.T) {
	for name, upstream := range map[string]string{
		"null frame":      "data: null\n\ndata: [DONE]\n\n",
		"scalar frame":    "data: 42\n\ndata: [DONE]\n\n",
		"response.failed": "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"boom\"}}}\n\n",
		"error envelope":  "data: {\"error\":{\"code\":429,\"message\":\"quota exhausted\"}}\n\n",
		"failed response": "data: {\"response\":{\"status\":\"failed\"}}\n\n",
		"response is 42":  "data: {\"response\":42}\n\ndata: [DONE]\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			setStreamingTimeout(t)
			body := &recordingBody{reader: strings.NewReader(upstream)}
			adaptor, c, recorder, info, resp := newStreamResponse(t, body)

			_, apiErr := adaptor.DoResponse(c, resp, info)
			require.NotNil(t, apiErr, "a stream that never stated a deliverable frame produced nothing")
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
			assert.Empty(t, recorder.Body.String(), "no chunk is written when the answer never started")
			assert.Equal(t, 1, body.closeCount(), "DoResponse owns the body it consumed")
		})
	}
}

// The reviewer's second replay: a frame arrives, then one cannot be read, then
// the tail concludes the answer. Everything the client could read was delivered,
// so the answer is billed for it and not refunded. The failure is still a
// failure: the client reads exactly one error frame carrying the reason, the
// stream is marked failed, and the consume log records the request as an error.
// The terminal the shared handler fabricates for a stream that never concluded —
// a stop chunk of its own plus a [DONE] before the error — is suppressed. The
// tail chunk's own finish_reason is the upstream's conclusion, so it stays, and
// the [DONE] the chat format needs is written after the error instead.
func TestStreamLaneBillsAnAnswerThatLostAFrame(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":8,"totalTokenCount":28}}}

data: {"response":{"candidates":[

data: {"response":{"candidates":[{"content":{"parts":[{"text":"tail"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":8,"totalTokenCount":28}}}

data: [DONE]

`
	setStreamingTimeout(t)
	billing := &billingReplay{quota: 100}
	adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(upstream)))
	info.Billing = billing

	usage, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr, "the delivered answer is billed, not reported as a failed request")
	require.NotNil(t, usage, "the usage of a delivered answer must reach the settlement path")
	body := recorder.Body.String()
	assert.Contains(t, body, "partial", "the frame before the corruption reaches the client")
	assert.Contains(t, body, "tail", "the text after the corruption reaches the client")
	assert.Equal(t, 1, strings.Count(body, `"finish_reason":"stop"`),
		"the upstream's own conclusion is delivered once; the handler adds no second one")
	assert.Equal(t, 1, countErrorFrames(body), "the client reads exactly one error frame")
	assert.Contains(t, body, "invalid frame", "the error frame names the corruption")
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"), "one terminal closes the failed stream")
	assertErrorFrameIsLast(t, body, "data: [DONE]")
	assert.False(t, billing.refunded, "a delivered answer is not refunded")
	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.ResponseFailed(), "the stream is marked failed so the consume log reads error")
	assert.True(t, info.StreamStatus.HasErrors(), "the recorded failure is what makes the stream an error")
}

// An answer that ends without [DONE] used to lose its recorded error on EOF, so
// a stream that broke and then hung up settled as a clean answer. The error is
// kept there too, exactly as it is when [DONE] follows.
func TestStreamLaneKeepsTheErrorOfAStreamThatEndsWithoutDone(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":8,"totalTokenCount":28}}}

data: {"response":{"candidates":[

`
	setStreamingTimeout(t)
	billing := &billingReplay{quota: 100}
	adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(upstream)))
	info.Billing = billing

	usage, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr, "the delivered answer settles instead of being refunded")
	require.NotNil(t, usage)
	assert.Contains(t, recorder.Body.String(), "partial")
	assert.Equal(t, 1, countErrorFrames(recorder.Body.String()), "the error is reported once, not dropped on EOF")
	assert.False(t, billing.refunded)
	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.ResponseFailed())
}

// A stream that never concluded still has to be billed for the text it
// delivered, and the adaptor must not report the request as failed: the
// reservation would go down the refund path for an answer the client read. The
// terminal chunk the Gemini handler adds on such a stream is its own existing
// behaviour for every truncated Gemini answer, not something this lane decides.
func TestStreamLaneBillsATruncatedAnswer(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}]}}

data: {"response":{"candidates":[

data: [DONE]

`
	setStreamingTimeout(t)
	billing := &billingReplay{quota: 100}
	adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(upstream)))
	info.Billing = billing

	usage, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr, "the delivered text is billed, not refunded")
	require.NotNil(t, usage, "the usage of a delivered answer reaches the settlement path")
	assert.False(t, billing.refunded, "a delivered answer is not refunded")
	assert.Contains(t, recorder.Body.String(), "partial")
	assert.Equal(t, 1, countErrorFrames(recorder.Body.String()))
}

// An {"error":…} envelope after frames is reported as the one error frame of
// the stream: the answer it cut short was delivered and is billed, the message
// reaches the caller, and the envelope itself is never forwarded as a data
// frame of the answer.
func TestStreamLaneBillsAnAnswerBeforeAnErrorEnvelope(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}]}}

data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}

data: [DONE]

`
	setStreamingTimeout(t)
	billing := &billingReplay{quota: 100}
	adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(upstream)))
	info.Billing = billing

	usage, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr, "the frames before the envelope were delivered and are billed")
	require.NotNil(t, usage, "the usage of the delivered answer reaches the settlement path")
	assert.False(t, billing.refunded)
	body := recorder.Body.String()
	assert.Contains(t, body, "partial", "the frame before the refusal reaches the client")
	assert.Equal(t, 1, countErrorFrames(body), "the envelope is reported as exactly one error frame")
	assert.Contains(t, body, "quota exhausted", "the upstream message reaches the caller")
	assert.NotContains(t, body, `"code":429`, "the envelope itself is not forwarded as a frame of the answer")
}

// A stream whose first data frame is [DONE] and nothing else is an empty
// completion the upstream stated itself, not a broken stream. The reader
// forwards that single marker and the shared handler closes the answer; the
// look-ahead must not turn it into the 502 an upstream that wrote no frame gets.
func TestUnwrapReaderForwardsTheOnlyDoneOfAnEmptyCompletion(t *testing.T) {
	reader := newUnwrapReader(io.NopCloser(strings.NewReader("data: [DONE]\n\n")), nil)
	output, err := io.ReadAll(reader)
	require.NoError(t, err, "an upstream that stated an empty completion did not fail")
	assert.Equal(t, "data: [DONE]\n\n", string(output), "the upstream's own terminal marker is forwarded once")
	assert.Equal(t, 0, reader.parsedFrames(), "no answer frame was delivered")
}

// The stream lane keeps the empty completion: the client reads one completed
// terminal chunk and one [DONE]. The settlement that follows it is the relay
// handler's, and the replay of that path lives in relay/antigravity_nonstream_test.go.
func TestStreamLaneAnswersAnEmptyCompletion(t *testing.T) {
	setStreamingTimeout(t)
	adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader("data: [DONE]\n\n")))

	usage, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr, "an empty completion the upstream stated is not a failed request")
	require.NotNil(t, usage)
	mapped, ok := usage.(*dto.Usage)
	require.True(t, ok, "the stream lane reports the usage of the answer")
	assert.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"), "the client reads exactly one terminal marker")
	assert.Equal(t, 1, strings.Count(body, `"finish_reason":"stop"`), "the answer is closed once, as a completed one")
	assert.Zero(t, mapped.TotalTokens, "the upstream reported no usage")
}

// The upstream accepted the request and closed without writing one data frame.
// The look-ahead refuses it before the handler writes anything, so the client
// never reads a fabricated stop and the reservation is not settled as a
// successful empty answer.
func TestStreamLaneRefusesAStreamThatWroteNoFrame(t *testing.T) {
	for name, upstream := range map[string]string{
		"no bytes":        "",
		"framing only":    "\n\n\n",
		"comment only":    ": keepalive\n\n",
		"blank data line": "data:\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			setStreamingTimeout(t)
			billing := &billingReplay{quota: 100}
			body := &recordingBody{reader: strings.NewReader(upstream)}
			adaptor, c, recorder, info, resp := newStreamResponse(t, body)
			info.Billing = billing

			usage, apiErr := adaptor.DoResponse(c, resp, info)
			require.NotNil(t, apiErr, "a stream that wrote no frame produced nothing")
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
			assert.Nil(t, usage)
			assert.Empty(t, recorder.Body.String(), "no fabricated terminal reaches the client")
			assert.Zero(t, billing.settleCalls, "nothing was answered, so nothing settles")
			assert.Equal(t, 1, body.closeCount(), "DoResponse owns the body it consumed")
		})
	}
}

// countErrorFrames counts the error frames a stream body carries. The error
// frame of every format this lane serves starts with `data: {"error"`.
func countErrorFrames(body string) int {
	return strings.Count(body, `data: {"error"`)
}

// assertErrorFrameIsLast requires that the error frame is the last frame the
// client reads. A protocol terminal that closes a failed stream may follow it —
// the [DONE] of the chat format — and nothing else may: every argument names a
// terminal the format writes as the last frame, and the frame before it is the
// error.
func assertErrorFrameIsLast(t *testing.T, body string, trailingTerminals ...string) {
	t.Helper()
	errorAt := strings.LastIndex(body, `data: {"error"`)
	require.GreaterOrEqual(t, errorAt, 0, "the failed stream writes an error frame: %s", body)
	rest := strings.TrimSpace(body[errorAt:])
	for _, terminal := range trailingTerminals {
		rest = strings.TrimSpace(strings.TrimSuffix(rest, terminal))
	}
	assert.NotContains(t, rest, "\n\n",
		"no frame follows the error frame except the protocol terminal, got %q", rest)
}

// A prompt block reaches the chat lane as the 400 the controller already maps
// promptFeedback to, instead of failing the merge first.
func TestNonStreamPromptFeedbackReportsBlocked(t *testing.T) {
	const upstream = `data: {"response":{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":4,"totalTokenCount":4}}}`

	adaptor := &Adaptor{}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    false,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr, "the chat lane answers a prompt block itself")
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "prompt_blocked")
	assert.Contains(t, recorder.Body.String(), "SAFETY")
}

// everyCandidateNeedsAFinishReason is finding 2: a candidate that never named
// a conclusion is a truncated answer, even when a sibling candidate did finish.
// The merge used to accept the whole answer as soon as one candidate had a
// reason, so the truncated choice reached the client as a completed one.
func TestMergeFramesRequiresAFinishReasonPerCandidate(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"A"}]},"finishReason":"STOP"},{"index":1,"content":{"parts":[{"text":"X"}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.Error(t, err, "candidate 1 has no conclusion")
	assert.Nil(t, merged)
	assert.Contains(t, err.Error(), "finishReason")
}

// FINISH_REASON_UNSPECIFIED is what the provider writes when it means "not
// finished". It is not a conclusion either.
func TestMergeFramesRejectsUnspecifiedFinishReason(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"A"}]},"finishReason":"FINISH_REASON_UNSPECIFIED"}]}`),
	}
	_, err := mergeFrames(frames)
	require.Error(t, err, "FINISH_REASON_UNSPECIFIED is not a conclusion")
	assert.Contains(t, err.Error(), "finishReason")
}

// A filter terminal is a complete answer with no text. The merge used to refuse
// it as "no content parts", so the content_filter mapping below never ran.
func TestMergeFramesAcceptsAFilteredCandidateWithoutParts(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"SAFETY","safetyRatings":[{"category":"HARM_CATEGORY_HATE_SPEECH","probability":"HIGH"}]}],"usageMetadata":{"promptTokenCount":4,"totalTokenCount":4}}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err, "a filtered answer is complete, not empty")
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	assert.Equal(t, "SAFETY", payload.Candidates[0].FinishReason)
	require.Len(t, payload.Candidates[0].SafetyRatings, 1, "the safety ratings reach the client")
	assert.Empty(t, payload.Candidates[0].Content.Parts)
	require.NotNil(t, payload.UsageMetadata, "a filtered answer still carries its usage")
	assert.Equal(t, 4, payload.UsageMetadata.PromptTokenCount)
}

// A candidate with no parts and an ordinary terminal is still an empty answer.
func TestMergeFramesRejectsAnEmptyCandidateWithAnOrdinaryTerminal(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"parts":[]},"finishReason":"STOP"}]}`),
	}
	_, err := mergeFrames(frames)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no content parts")
}

// A member of the wrong JSON type used to be dropped as if it were absent, so
// the answer looked complete and billed no search.
func TestMergeFramesRejectsAMemberOfTheWrongType(t *testing.T) {
	for name, frames := range map[string][][]byte{
		"webSearchQueries is a string": {
			[]byte(`{"candidates":[{"content":{"parts":[{"text":"A"}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":"weather tokyo"}}]}`),
		},
		"groundingChunks is an object": {
			[]byte(`{"candidates":[{"content":{"parts":[{"text":"A"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":{"web":{"uri":"https://a.example"}}}}]}`),
		},
		"groundingSupports is a string": {
			[]byte(`{"candidates":[{"content":{"parts":[{"text":"A"}]},"finishReason":"STOP","groundingMetadata":{"groundingSupports":"none"}}]}`),
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := mergeFrames(frames)
			require.Error(t, err, "a member of the wrong type is a corrupt frame, not an absent one")
			assert.Contains(t, err.Error(), "invalid")
			assert.Contains(t, err.Error(), "frame")
		})
	}
}

// The rest of the swallow-on-error branches: a finishReason that is not a
// string, a role that is not a string, a candidate index that is not a number,
// and a candidate that is not an object.
func TestMergeFramesRejectsAMalformedCandidateShape(t *testing.T) {
	for name, frame := range map[string]string{
		"finishReason is a number":   `{"candidates":[{"content":{"parts":[{"text":"A"}]},"finishReason":7}]}`,
		"role is a number":           `{"candidates":[{"content":{"role":7,"parts":[{"text":"A"}]},"finishReason":"STOP"}]}`,
		"index is a string":          `{"candidates":[{"index":"zero","content":{"parts":[{"text":"A"}]},"finishReason":"STOP"}]}`,
		"candidate is not an object": `{"candidates":[null]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := mergeFrames([][]byte{[]byte(frame)})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid")
			assert.Contains(t, err.Error(), "frame")
		})
	}
}

// response:null is not a missing envelope: it states that the frame carries no
// response, so the frames after it must not be merged as if nothing happened.
func TestMergeFramesRejectsANullResponseEnvelope(t *testing.T) {
	_, err := unwrapResponseBody([]byte("data: {\"response\":null}\n\ndata: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"tail\"}]},\"finishReason\":\"STOP\"}]}}\n\n"))
	require.Error(t, err, "a null response envelope is a corrupt frame")
	assert.Contains(t, err.Error(), "invalid")
	assert.Contains(t, err.Error(), "frame")
}

// A segment index names a position in the candidate's parts, so the parts must
// keep the boundaries the index was written against. Joining adjacent text
// moved every later part and the citation was dropped.
func TestMergeFramesKeepsEachTextPartIndexable(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"one"},{"text":"two"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://two.example"}}],"groundingSupports":[{"segment":{"partIndex":1,"startIndex":0,"endIndex":3,"text":"two"},"groundingChunkIndices":[0]}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	parts := payload.Candidates[0].Content.Parts
	require.Len(t, parts, 2, "each text part keeps its own position")
	assert.Equal(t, "one", parts[0].Text)
	assert.Equal(t, "two", parts[1].Text)
	require.NotNil(t, payload.Candidates[0].GroundingMetadata)
	require.Len(t, payload.Candidates[0].GroundingMetadata.GroundingSupports, 1)
	assert.Equal(t, 1, payload.Candidates[0].GroundingMetadata.GroundingSupports[0].Segment.PartIndex)
}
