package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/image_compress"
	"github.com/QuantumNous/new-api/setting/image_compression_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestImagePreprocessingSurvivesRetryToPassthrough(t *testing.T) {
	work := &relaycommon.ImageCompressionWork{Processed: 1, SavedBytes: 456}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses,
		Request:     &dto.OpenAIResponsesRequest{},
		ImageCompression: &relaycommon.ImageCompressionMeta{
			Preprocessing: work, Reason: "compressed", OutboundStatus: "observed",
			OutboundCompressed: common.GetPointer(1), OutboundSavedBytes: common.GetPointer(456),
		},
		AutoReasoning: &relaycommon.AutoReasoningMeta{
			Scale: 3, Reason: "applied", OutboundStatus: "observed",
			OutboundFields: map[string]any{"reasoning.effort": "high"},
		},
	}
	ResetRequestAttemptObservations(info)
	reset := info.RequestObservation()
	require.Equal(t, work, reset.Image.Preprocessing)
	require.Empty(t, reset.Image.Reason)
	require.Empty(t, reset.Image.OutboundStatus)
	require.Nil(t, reset.Image.OutboundCompressed)
	require.Equal(t, 3, reset.AutoScale)
	require.Empty(t, reset.AutoReason)
	require.Empty(t, reset.AutoOutboundFields)

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
	settings := image_compression_setting.Defaults()
	settings.Enabled = true
	processing := &RequestPreprocessing{settings: settings, prepared: true, meta: relaycommon.ImageCompressionMeta{Preprocessing: work}}
	restore, err := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.Nil(t, err)
	final := info.RequestObservation()
	require.Equal(t, "passthrough", final.Image.Reason)
	require.Equal(t, work, final.Image.Preprocessing)
	require.Nil(t, final.Image.OutboundCompressed)
	require.Nil(t, final.Image.OutboundSavedBytes)
}

// evictionSettings publishes request-policy settings with eviction switched as
// the test asks and compression off, so an evicted body is not also compressed.
func evictionSettings(t *testing.T, evict bool, keepNewest int) {
	t.Helper()
	previous := image_compression_setting.Get()
	t.Cleanup(func() { image_compression_setting.Publish(previous) })
	settings := image_compression_setting.Defaults()
	settings.Enabled = false
	settings.EvictEnabled = evict
	settings.EvictMaxImages = 20
	settings.EvictKeepNewest = keepNewest
	settings.EvictLowWatermarkPercent = 60
	image_compression_setting.Publish(settings)
}

// evictionChatBody builds a chat completions body whose single user turn opens
// with an optional text part followed by the given number of images.
func evictionChatBody(t *testing.T, images int, opening string) (*dto.GeneralOpenAIRequest, string) {
	t.Helper()
	parts := make([]any, 0, images+1)
	if opening != "" {
		parts = append(parts, map[string]any{"type": "text", "text": opening})
	}
	for index := 0; index < images; index++ {
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": imageData(strconv.Itoa(index))},
		})
	}
	raw, err := common.Marshal(map[string]any{
		"model":    imageLimitTestModel,
		"messages": []any{map[string]any{"role": "user", "content": parts}},
	})
	require.NoError(t, err)
	request := &dto.GeneralOpenAIRequest{}
	require.NoError(t, common.Unmarshal(raw, request))
	return request, string(raw)
}

// evictionContext serves one body through the storage the relay reads, with the
// channel context the distributor fills for the selected channel. The stored
// body is what the request already parsed from, which the tests set apart only
// where they mean to exercise an unreadable body.
func evictionInfo(request dto.Request) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		RelayMode:       relayconstant.RelayModeChatCompletions,
		Request:         request,
		OriginModelName: imageLimitTestModel,
	}
}

func evictionContext(t *testing.T, body string, channel dto.ChannelSettings) *gin.Context {
	t.Helper()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	storage, err := common.CreateBodyStorage([]byte(body))
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	ctx.Set(common.KeyBodyStorage, storage)
	ctx.Request.Body = io.NopCloser(storage)
	common.SetContextKey(ctx, constant.ContextKeyChannelSetting, channel)
	common.SetContextKey(ctx, constant.ContextKeyChannelId, 1)
	common.SetContextKey(ctx, constant.ContextKeyChannelName, "mistral")
	return ctx
}

// TestEvictionRetiresTheEarliestImagesOverTheCeiling is the measured case: a
// channel limited to 20 images receives a conversation carrying 22. The pass
// retires the earliest images down to the 60% low watermark and keeps the
// newest, so the request goes out instead of being refused.
func TestEvictionRetiresTheEarliestImagesOverTheCeiling(t *testing.T) {
	evictionSettings(t, true, 2)
	request, raw := evictionChatBody(t, 22, "look")
	ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 20})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	require.Nil(t, apiErr, "the evicted body fits the ceiling")
	require.NotNil(t, info.ImageCompression)
	require.Equal(t, 10, info.ImageCompression.Evicted, "22 images retired down to the low watermark of 12")
	require.Equal(t, "compressed", info.ImageCompression.Reason)
	require.Zero(t, info.ImageCompression.Processed, "no payload was rewritten, only images were retired")
	require.Equal(t, 12, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request))
	require.NotNil(t, info.ConversationFingerprint)
	require.Equal(t, "look", *info.ConversationFingerprint)

	first := info.Request.(*dto.GeneralOpenAIRequest).Messages[0].ParseContent()
	require.Equal(t, image_compress.DefaultEvictPlaceholder, first[1].Text, "the first image became the placeholder")

	restore()
	require.Equal(t, 22, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request),
		"restoring the attempt puts the client's body back for the next channel")
	require.Nil(t, info.ConversationFingerprint)
	require.Equal(t, "look", info.Request.(*dto.GeneralOpenAIRequest).Messages[0].ParseContent()[0].Text)
}

// TestEvictionOffKeepsTheRefusal covers the switch: with eviction off the same
// request keeps the refusal the ceiling made before eviction existed.
func TestEvictionOffKeepsTheRefusal(t *testing.T) {
	evictionSettings(t, false, 2)
	request, raw := evictionChatBody(t, 22, "look")
	ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 20})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.Contains(t, apiErr.Error(), "Total number of images (22) exceeds the maximum allowed of 20")
	require.Nil(t, info.ImageCompression)
	require.Nil(t, info.ConversationFingerprint)
}

// TestEvictionClampsKeepNewestToTheCeiling covers a keep_newest above the
// channel limit. Kept as configured the pass would have nothing to retire and
// the request would be refused; clamped to the limit it retires the images over
// the limit and the request goes out.
func TestEvictionClampsKeepNewestToTheCeiling(t *testing.T) {
	evictionSettings(t, true, 30)
	request, raw := evictionChatBody(t, 22, "look")
	ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 20})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.Nil(t, apiErr)
	require.Equal(t, 2, info.ImageCompression.Evicted)
	require.Equal(t, 20, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request))
}

// TestEvictionKeepsTheRefusalWhenTheBodyCannotBeRewritten covers the fallback:
// the request parsed into 22 images but the stored body is not a JSON object,
// so no image can be located and nothing is installed. The ceiling reads the
// baseline and refuses exactly as it did before eviction existed.
func TestEvictionKeepsTheRefusalWhenTheBodyCannotBeRewritten(t *testing.T) {
	evictionSettings(t, true, 2)
	request, _ := evictionChatBody(t, 22, "look")
	ctx := evictionContext(t, `{"model":`, dto.ChannelSettings{MaxImagesPerRequest: 20})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "Total number of images (22) exceeds the maximum allowed of 20")
	require.Nil(t, info.ConversationFingerprint)
}

// TestEvictionLeavesAPassthroughBodyAlone covers the channel that forwards the
// client's bytes unchanged: nothing may be rewritten, and the ceiling refuses as
// it did before.
func TestEvictionLeavesAPassthroughBodyAlone(t *testing.T) {
	evictionSettings(t, true, 2)
	request, raw := evictionChatBody(t, 22, "look")
	ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 20, PassThroughBodyEnabled: true})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "exceeds the maximum allowed of 20")
	require.Nil(t, info.ConversationFingerprint)
	require.Equal(t, 22, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request))
}

// TestEvictionFallsBackToTheGlobalCeiling covers a channel that sets no limit:
// the eviction ceiling from the request policies applies instead.
func TestEvictionFallsBackToTheGlobalCeiling(t *testing.T) {
	evictionSettings(t, true, 2)
	request, raw := evictionChatBody(t, 22, "look")
	ctx := evictionContext(t, raw, dto.ChannelSettings{})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.Nil(t, apiErr)
	require.Greater(t, info.ImageCompression.Evicted, 0)
	require.LessOrEqual(t, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request), 20)
}

// TestEvictionCarriesAnImageOnlyOpeningTurn covers the cascade risk: the
// conversation opens with images and no text, so eviction turns the first part
// into the placeholder. The carried fingerprint is the empty opening text of the
// client's body, not the placeholder the adaptor would otherwise read.
func TestEvictionCarriesAnImageOnlyOpeningTurn(t *testing.T) {
	evictionSettings(t, true, 2)
	request, raw := evictionChatBody(t, 22, "")
	ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 20})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.Nil(t, apiErr)
	require.NotNil(t, info.ConversationFingerprint)
	require.Empty(t, *info.ConversationFingerprint, "an image-only opening turn carries no text to key a cascade on")
	require.Equal(t, image_compress.DefaultEvictPlaceholder,
		info.Request.(*dto.GeneralOpenAIRequest).Messages[0].ParseContent()[0].Text)
}

// TestEvictionDoesNotRewriteARequestWithinTheCeiling keeps a fitting request
// byte-identical: no fingerprint is carried, so the adaptor derives the cascade
// from the request exactly as it does today.
func TestEvictionDoesNotRewriteARequestWithinTheCeiling(t *testing.T) {
	evictionSettings(t, true, 2)
	request, raw := evictionChatBody(t, 20, "look")
	ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 20})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.Nil(t, apiErr)
	require.Nil(t, info.ConversationFingerprint)
	require.Equal(t, 20, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request))
}
