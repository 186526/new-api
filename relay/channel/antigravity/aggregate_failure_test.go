package antigravity

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A frame the lane cannot deliver states nothing the client can read. Frames
// that name a failure — a top-level error, a response.failed envelope, a
// response whose own status is failed — must end the answer as an error rather
// than be merged into it as if the answer continued.
func TestUnwrapFrameRejectsFramesThatStateNoDeliverableAnswer(t *testing.T) {
	for name, payload := range map[string]string{
		"null":                        `null`,
		"array":                       `[]`,
		"scalar":                      `42`,
		"string":                      `"x"`,
		"response is a number":        `{"response":42}`,
		"response is null":            `{"response":null}`,
		"top-level error":             `{"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}`,
		"response.failed with error":  `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"boom"}}}`,
		"response.failed without":     `{"type":"response.failed"}`,
		"error envelope type":         `{"type":"error","error":{}}`,
		"response carries an error":   `{"response":{"error":{"code":500,"message":"boom"}}}`,
		"response status is failed":   `{"response":{"status":"failed"}}`,
		"response carries a failure":  `{"response":{"status":"failed","candidates":[]}}`,
		"error envelope with a blank": `{"type":"response.failed","error":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			frame, err := unwrapFrame([]byte(payload))
			require.Error(t, err, "the frame must be refused: %s", payload)
			assert.Nil(t, frame)
		})
	}
}

// The frames the lane does deliver keep working: a bare Gemini response, a
// wrapped one, and one that only carries a prompt block.
func TestUnwrapFrameKeepsDeliverableFrames(t *testing.T) {
	t.Run("bare response", func(t *testing.T) {
		frame, err := unwrapFrame([]byte(`{"candidates":[{"content":{"parts":[{"text":"A"}]},"finishReason":"STOP"}]}`))
		require.NoError(t, err)
		assert.Contains(t, string(frame), "candidates")
	})
	t.Run("wrapped response", func(t *testing.T) {
		frame, err := unwrapFrame([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"A"}]},"finishReason":"STOP"}]},"traceId":"t1"}`))
		require.NoError(t, err)
		assert.Contains(t, string(frame), "candidates")
	})
	t.Run("prompt feedback", func(t *testing.T) {
		frame, err := unwrapFrame([]byte(`{"traceId":"t1","response":{"promptFeedback":{"blockReason":"SAFETY"}}}`))
		require.NoError(t, err)
		assert.Contains(t, string(frame), "promptFeedback")
	})
}

// A failure named by a frame is the upstream's sentence, so the reason the
// client reads is the one the envelope wrote.
func TestUnwrapFrameKeepsTheUpstreamFailureMessage(t *testing.T) {
	_, err := unwrapFrame([]byte(`{"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "quota exhausted")

	_, err = unwrapFrame([]byte(`{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"boom"}}}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}

// A candidate that ended on whitespace named no conclusion any more than one
// that wrote nothing, and a sibling that did finish does not vouch for it.
func TestMergeFramesRejectsABlankFinishReason(t *testing.T) {
	_, err := mergeFrames([][]byte{[]byte(`{"candidates":[{"content":{"parts":[{"text":"A"}]},"finishReason":"   "}]}`)})
	require.Error(t, err, "a blank finishReason is not a conclusion")
	assert.Contains(t, err.Error(), "finishReason")
}

// An empty ordinary candidate is an empty choice even when a sibling answered:
// the client would read content:"" with finish_reason:"stop" as a real choice.
func TestMergeFramesRejectsAnEmptyCandidateBesideAnAnsweredOne(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"A"}]},"finishReason":"STOP"},{"index":1,"content":{"parts":[]},"finishReason":"STOP"}]}`),
	}
	_, err := mergeFrames(frames)
	require.Error(t, err, "candidate 1 answered nothing")
	assert.Contains(t, err.Error(), "no content parts")
}

// The nine filter terminals stay complete answers with no text, even beside a
// sibling that answered.
func TestMergeFramesKeepsFilterTerminalsBesideAnAnsweredCandidate(t *testing.T) {
	for _, reason := range []string{"SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "OTHER", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION"} {
		t.Run(reason, func(t *testing.T) {
			frames := [][]byte{
				[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"A"}]},"finishReason":"STOP"},{"index":1,"content":{"parts":[]},"finishReason":"` + reason + `"}]}`),
			}
			merged, err := mergeFrames(frames)
			require.NoError(t, err, "a filtered sibling is a complete refusal")
			payload := decodeMerged(t, merged)
			require.Len(t, payload.Candidates, 2)
			assert.Equal(t, reason, payload.Candidates[1].FinishReason)
		})
	}
}

// The reviewer's double-candidate replay: a thought with a signature, then two
// text parts in one frame. The second frame's positions are its own, so position
// 1 must start a new part rather than continue the "alpha" position 0 just
// delivered, and the citation naming position 1 must follow the part it quotes.
func TestMergeFramesMapsCitationsOfASecondFrameToItsOwnParts(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"thinking","thought":true,"thoughtSignature":"sig"}]}}]}`),
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"alpha"},{"text":"beta"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://beta.example"}}],"groundingSupports":[{"segment":{"partIndex":1,"startIndex":0,"endIndex":4,"text":"beta"},"groundingChunkIndices":[0]}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	parts := payload.Candidates[0].Content.Parts
	require.Len(t, parts, 3, "thought, alpha and beta stay three parts")
	assert.Equal(t, "thinking", parts[0].Text)
	assert.Equal(t, "alpha", parts[1].Text)
	assert.Equal(t, "beta", parts[2].Text, "position 1 starts its own part")
	require.NotNil(t, payload.Candidates[0].GroundingMetadata)
	require.Len(t, payload.Candidates[0].GroundingMetadata.GroundingSupports, 1)
	assert.Equal(t, 2, payload.Candidates[0].GroundingMetadata.GroundingSupports[0].Segment.PartIndex,
		"the citation follows the part it quotes")
}

// The reverse replay: text first, then a thought and a second text in one frame.
// Position 1 of that frame is the second text, so the citation naming it must
// become part 2 rather than point at the thought.
func TestMergeFramesMapsCitationsWhenAFrameSwitchesToText(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"one"}]}}]}`),
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"thinking","thought":true},{"text":"two"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://two.example"}}],"groundingSupports":[{"segment":{"partIndex":1,"startIndex":0,"endIndex":3,"text":"two"},"groundingChunkIndices":[0]}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	parts := payload.Candidates[0].Content.Parts
	require.Len(t, parts, 3)
	assert.Equal(t, "one", parts[0].Text)
	assert.Equal(t, "thinking", parts[1].Text)
	assert.Equal(t, "two", parts[2].Text)
	require.NotNil(t, payload.Candidates[0].GroundingMetadata)
	require.Len(t, payload.Candidates[0].GroundingMetadata.GroundingSupports, 1)
	assert.Equal(t, 2, payload.Candidates[0].GroundingMetadata.GroundingSupports[0].Segment.PartIndex)
}

// A frame that continues position 0 keeps its citation on that part.
func TestMergeFramesKeepsACitationOnAContinuedPart(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"pong"}]}}]}`),
		[]byte(`{"candidates":[{"content":{"parts":[{"text":" from the docs"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://docs.example"}}],"groundingSupports":[{"segment":{"partIndex":0,"startIndex":0,"endIndex":4,"text":"pong"},"groundingChunkIndices":[0]}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	require.Len(t, payload.Candidates[0].Content.Parts, 1)
	assert.Equal(t, "pong from the docs", payload.Candidates[0].Content.Parts[0].Text)
	require.NotNil(t, payload.Candidates[0].GroundingMetadata)
	require.Len(t, payload.Candidates[0].GroundingMetadata.GroundingSupports, 1)
	assert.Equal(t, 0, payload.Candidates[0].GroundingMetadata.GroundingSupports[0].Segment.PartIndex)
}

// A frame with no parts states no positions of its own, so a citation that
// arrives with it keeps the position the upstream wrote.
func TestMergeFramesLeavesACitationOfAFootlessFrameAlone(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"one"},{"text":"two"}]},"groundingMetadata":{"groundingSupports":[{"segment":{"partIndex":1,"startIndex":0,"endIndex":3,"text":"two"},"groundingChunkIndices":[0]}]}}]}`),
		[]byte(`{"candidates":[{"finishReason":"STOP","groundingMetadata":{"groundingSupports":[{"segment":{"partIndex":0,"startIndex":4,"endIndex":8,"text":"onetwo"},"groundingChunkIndices":[0]}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	require.NotNil(t, payload.Candidates[0].GroundingMetadata)
	supports := payload.Candidates[0].GroundingMetadata.GroundingSupports
	require.Len(t, supports, 2)
	assert.Equal(t, 1, supports[0].Segment.PartIndex)
	assert.Equal(t, 0, supports[1].Segment.PartIndex, "a frame without parts leaves its citation as written")
}

// Each candidate maps its own positions: two choices writing different parts in
// the same frame do not share a position table. Candidate 0 continues the one
// part it had and adds a second one, while candidate 1 continues both parts it
// already had, so the same position number resolves against each candidate's own
// table.
func TestMergeFramesMapsCitationsPerCandidate(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"A0"}]}},{"index":1,"content":{"parts":[{"text":"B0"},{"text":"B1"}]}}]}`),
		[]byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"A1"},{"text":"A2"}]},"finishReason":"STOP","groundingMetadata":{"groundingSupports":[{"segment":{"partIndex":1,"startIndex":0,"endIndex":2,"text":"A2"},"groundingChunkIndices":[0]}]}},{"index":1,"content":{"parts":[{"text":"b0"},{"text":"b1"}]},"finishReason":"STOP","groundingMetadata":{"groundingSupports":[{"segment":{"partIndex":1,"startIndex":0,"endIndex":4,"text":"B1b1"},"groundingChunkIndices":[0]}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 2)

	first := payload.Candidates[0]
	require.Len(t, first.Content.Parts, 2)
	assert.Equal(t, "A0A1", first.Content.Parts[0].Text)
	assert.Equal(t, "A2", first.Content.Parts[1].Text)
	require.NotNil(t, first.GroundingMetadata)
	assert.Equal(t, 1, first.GroundingMetadata.GroundingSupports[0].Segment.PartIndex, "position 1 is candidate 0's own second part")

	second := payload.Candidates[1]
	require.Len(t, second.Content.Parts, 2)
	assert.Equal(t, "B0b0", second.Content.Parts[0].Text)
	assert.Equal(t, "B1b1", second.Content.Parts[1].Text, "candidate 1 continues the part its own position 1 delivered")
	require.NotNil(t, second.GroundingMetadata)
	assert.Equal(t, 1, second.GroundingMetadata.GroundingSupports[0].Segment.PartIndex)
}

// A thought continues a thought and keeps the newest signature, which a caller
// that sends the thought back needs.
func TestMergeFramesKeepsTheNewestThoughtSignature(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"t1","thought":true,"thoughtSignature":"s1"}]}}]}`),
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"t2","thought":true,"thoughtSignature":"s2"}]},"finishReason":"STOP"}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	require.Len(t, payload.Candidates[0].Content.Parts, 1)
	assert.Equal(t, "t1t2", payload.Candidates[0].Content.Parts[0].Text)
	assert.Contains(t, string(merged), `"thoughtSignature":"s2"`)
}
