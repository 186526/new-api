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
// cutting the frames after it, so it records the first failure and keeps
// delivering what it can read; DoResponse reports the error afterwards.
func TestUnwrapReaderRecordsACorruptFrame(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"kept"}]}}]}}

data: {"response":{"candidates":[

data: [DONE]

`
	reader := newUnwrapReader(io.NopCloser(strings.NewReader(upstream)))
	output, readErr := io.ReadAll(reader)
	require.NoError(t, readErr, "the scan continues past a corrupt frame")
	assert.Contains(t, string(output), `"parts":[{"text":"kept"}]`, "the readable frame still reaches the client")
	assert.Contains(t, string(output), "data: [DONE]", "the reader ends normally")
	require.Error(t, reader.err, "the corrupt frame is recorded")
	assert.Contains(t, reader.err.Error(), "invalid")
	assert.Contains(t, reader.err.Error(), "frame")
}

// The publisher of the recorded error is DoResponse, with the code and status
// the non-stream lane uses for the same corruption.
func TestStreamLaneReportsACorruptFrame(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"kept"}]}}]}}

data: {"response":{"candidates":[

data: [DONE]

`
	setStreamingTimeout(t)
	adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(upstream)))

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "a corrupt frame must surface after the readable frames")
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Contains(t, recorder.Body.String(), "kept", "the frames before the corruption still reach the client")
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
