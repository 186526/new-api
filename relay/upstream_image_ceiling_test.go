package relay

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const upstreamImageCeilingTestChannel = 4242

// clearUpstreamImageCeilings empties the store between cases; it is a process
// singleton, so one case's learned value would otherwise reach the next. The
// store is purged after the case too, so a case that learns a value cannot
// reach the next one either.
func clearUpstreamImageCeilings(t *testing.T) {
	t.Helper()
	require.NoError(t, getUpstreamImageCeilingCache().Purge())
	t.Cleanup(func() { _ = getUpstreamImageCeilingCache().Purge() })
}

// upstreamImageCeilingRefusal is the refusal api.mistral.ai writes when a
// request carries two images more than the limit, translated the way the retry
// loop translates it before it reaches the store.
func upstreamImageCeilingRefusal(limit int) *types.NewAPIError {
	return TranslateUpstreamImageLimitError(types.NewOpenAIError(
		fmt.Errorf("Total number of images (%d) exceeds the maximum allowed of %d.", limit+2, limit),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
	))
}

// TestUpstreamImageCeilingReadsBothWordings covers the two measured refusals
// plus the shapes that name no ceiling.
func TestUpstreamImageCeilingReadsBothWordings(t *testing.T) {
	for _, tc := range []struct {
		name  string
		text  string
		limit int
	}{
		{
			name:  "mistral whole request",
			text:  "Total number of images (22) exceeds the maximum allowed of 20. Delete at least 2 images from the conversation and retry.",
			limit: 20,
		},
		{
			name:  "command code per turn",
			text:  "This turn adds 20 images (the images after the last assistant message); deepseek-v4.1-flash-dedicated takes at most 8 new images per turn. Images earlier in the conversation do not count.",
			limit: 8,
		},
		{
			name:  "ceiling without the count",
			text:  "Total number of images exceeds the maximum allowed of 8.",
			limit: 8,
		},
		{name: "no ceiling sentence", text: "All image URLs must have a media type.", limit: 0},
		{name: "count without the ceiling", text: "This turn adds 20 images.", limit: 0},
		{name: "per turn without an image", text: "takes at most 8 new tokens per turn", limit: 0},
		{name: "empty", text: "", limit: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.limit, upstreamImageCeiling(tc.text))
		})
	}
}

// TestRecordUpstreamImageCeilingRoundTrips stores the ceiling one translated
// refusal named and reads it back for the same channel and model.
func TestRecordUpstreamImageCeilingRoundTrips(t *testing.T) {
	clearUpstreamImageCeilings(t)
	model := "mistral-large-latest"
	assert.Zero(t, UpstreamImageCeiling(upstreamImageCeilingTestChannel, model), "nothing is learned before a refusal")

	RecordUpstreamImageCeiling(upstreamImageCeilingTestChannel, model, upstreamImageCeilingRefusal(20))
	assert.Equal(t, 20, UpstreamImageCeiling(upstreamImageCeilingTestChannel, model))
	assert.Zero(t, UpstreamImageCeiling(upstreamImageCeilingTestChannel, "another-model"), "the recall is per model")
	assert.Zero(t, UpstreamImageCeiling(7, model), "the recall is per channel")
}

// TestRecordUpstreamImageCeilingSkipsWhatNamesNoCeiling covers the writes that
// must not happen: a refusal of another kind, another status, a channel fault,
// an unkeyable pair.
func TestRecordUpstreamImageCeilingSkipsWhatNamesNoCeiling(t *testing.T) {
	clearUpstreamImageCeilings(t)
	model := "mistral-large-latest"

	translated := upstreamImageCeilingRefusal(20)
	tooManyRequests := types.NewOpenAIError(
		errors.New("Total number of images (22) exceeds the maximum allowed of 20."),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusTooManyRequests,
	)
	otherKind := types.NewOpenAIError(
		errors.New("All image URLs must have a media type."),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
	)
	channelFault := types.NewErrorWithStatusCode(
		errors.New("total number of images exceeds the maximum allowed of 20"),
		types.ErrorCodeChannelInvalidKey,
		http.StatusBadRequest,
	)

	RecordUpstreamImageCeiling(upstreamImageCeilingTestChannel, model, nil)
	RecordUpstreamImageCeiling(upstreamImageCeilingTestChannel, model, tooManyRequests)
	RecordUpstreamImageCeiling(upstreamImageCeilingTestChannel, model, otherKind)
	RecordUpstreamImageCeiling(upstreamImageCeilingTestChannel, model, channelFault)
	RecordUpstreamImageCeiling(0, model, translated)
	RecordUpstreamImageCeiling(upstreamImageCeilingTestChannel, "", translated)

	assert.Zero(t, UpstreamImageCeiling(upstreamImageCeilingTestChannel, model))

	RecordUpstreamImageCeiling(upstreamImageCeilingTestChannel, model, translated)
	assert.Equal(t, 20, UpstreamImageCeiling(upstreamImageCeilingTestChannel, model),
		"the translated refusal is the one that is learned from")
}

// TestUpstreamImageCeilingKey pins the shape the Redis entry carries.
func TestUpstreamImageCeilingKey(t *testing.T) {
	assert.Equal(t, "4242:mistral-large-latest", upstreamImageCeilingKey(4242, "mistral-large-latest"))
	assert.Equal(t, "new-api:upstream_image_ceiling:v1:4242:mistral-large-latest",
		getUpstreamImageCeilingCache().FullKey(upstreamImageCeilingKey(4242, "mistral-large-latest")))
	assert.Empty(t, upstreamImageCeilingKey(0, "mistral-large-latest"))
	assert.Empty(t, upstreamImageCeilingKey(4242, ""))
}
