package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relay/channel/antigravity"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/image_compress"
	"github.com/186526/new-api/setting/image_compression_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// TestRequestShapeDoesNotSurviveARetry drives one RelayInfo through two
// attempts of one request. The first attempt records a plan; the reset between
// attempts must clear it, because the second attempt here classifies nothing (it
// stands for a rejection that runs before the handler, such as the channel image
// ceiling). Publishing the first attempt's plan on the second attempt's consume
// log would state a classification the attempt never made.
func TestRequestShapeDoesNotSurviveARetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: imageLimitTestModel}

	RecordRequestShape(info, RequestShapeFacts{Bridged: true, Serialized: true})
	first := model.NewLogOther()
	service.AppendRelayLogAdminInfo(ctx, info, first)
	firstAdmin, ok := first.Snapshot()["admin_info"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, firstAdmin, "request_shape", "the attempt that recorded a shape publishes it")

	ResetRequestAttemptObservations(info)

	second := model.NewLogOther()
	service.AppendRelayLogAdminInfo(ctx, info, second)
	secondAdmin, ok := second.Snapshot()["admin_info"].(map[string]any)
	require.True(t, ok)
	require.NotContains(t, secondAdmin, "request_shape", "an attempt that classified nothing publishes no shape")
	require.NotContains(t, second.JSONString(), "request_shape")
}

// TestRequestConversionChainDoesNotSurviveARetry drives one RelayInfo through
// two attempts of one request, published the way the consume log is built. The
// first attempt's handler converted the request twice and recorded both hops;
// the second stands for a rejection that runs before any handler, so its chain
// must be the inbound seed alone instead of the previous attempt's hops. The
// first attempt still publishes its chain, so the test cannot pass by publishing
// nothing at all.
func TestRequestConversionChainDoesNotSurviveARetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		OriginModelName: imageLimitTestModel,
		RelayFormat:     types.RelayFormatOpenAI,
		// The first attempt's handler attached the channel it was routed to;
		// the consume log reads that meta, so the retry starts with it too.
		ChannelMeta: &relaycommon.ChannelMeta{},
	}
	info.InitRequestConversionChain()

	relaycommon.AppendRequestConversionFromRequest(info, &dto.ClaudeRequest{})
	relaycommon.AppendRequestConversionFromRequest(info, &dto.OpenAIResponsesRequest{})
	first := service.GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()
	require.Equal(t, []string{"OpenAI Compatible", "Claude Messages", "OpenAI Responses"}, first["request_conversion"],
		"the attempt that converted the request publishes its chain")

	ResetRequestAttemptObservations(info)

	second := service.GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()
	require.Equal(t, []string{"OpenAI Compatible"}, second["request_conversion"],
		"a retry rejected before its handler publishes the inbound format, not the previous attempt's hops")

	// The retry that does reach a handler appends its own hops on top of the
	// seed instead of repeating the inbound format the previous attempt's chain
	// already carried.
	relaycommon.AppendRequestConversionFromRequest(info, &dto.ClaudeRequest{})
	third := service.GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()
	require.Equal(t, []string{"OpenAI Compatible", "Claude Messages"}, third["request_conversion"],
		"a handler that runs after the reset still reports the conversion it made")
}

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
	publishEvictionSettings(t, evict, keepNewest, 20)
}

// publishEvictionSettings is evictionSettings with the global eviction ceiling
// under the caller's control, so a case can leave it at zero and make the
// target follow the upstream.
func publishEvictionSettings(t *testing.T, evict bool, keepNewest, maxImages int) {
	t.Helper()
	previous := image_compression_setting.Get()
	t.Cleanup(func() { image_compression_setting.Publish(previous) })
	settings := image_compression_setting.Defaults()
	settings.Enabled = false
	settings.EvictEnabled = evict
	settings.EvictMaxImages = maxImages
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
	require.Equal(t, image_compress.RenderEvictPlaceholder(image_compress.DefaultEvictPlaceholder, imageData("0")), first[1].Text,
		"the first image became the placeholder; a chat image has no tool path, so it takes the re-attach wording")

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

// TestEvictionFollowsTheUpstreamCeiling covers a zero evict_max_images with no
// channel limit, which is the production case: nothing is learned yet, so the
// first request carries its images and the upstream refuses it. The refusal
// names 20, and the next request of the same channel and model is evicted down
// to 20 instead of being sent again.
func TestEvictionFollowsTheUpstreamCeiling(t *testing.T) {
	publishEvictionSettings(t, true, 2, 0)
	clearUpstreamImageCeilings(t)
	channel := upstreamImageCeilingTestChannel

	request, raw := evictionChatBody(t, 22, "look")
	ctx := evictionContext(t, raw, dto.ChannelSettings{})
	common.SetContextKey(ctx, constant.ContextKeyChannelId, channel)
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	require.Nil(t, apiErr, "no target is known yet, so the request keeps its images")
	require.Nil(t, info.ImageCompression, "nothing was evicted and compression is off")
	require.Equal(t, 22, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request))
	require.Zero(t, UpstreamImageCeiling(channel, imageLimitTestModel))
	restore()

	RecordUpstreamImageCeiling(channel, imageLimitTestModel, upstreamImageCeilingRefusal(20))
	require.Equal(t, 20, UpstreamImageCeiling(channel, imageLimitTestModel))

	// The same request, sent again after the refusal: the learned ceiling now
	// drives the pass, and the body goes out within it.
	followUp := NewRequestPreprocessing(info)
	defer followUp.Close()
	restore, apiErr = followUp.ApplyForAttempt(ctx, info)
	defer restore()
	require.Nil(t, apiErr)
	require.NotNil(t, info.ImageCompression)
	require.Greater(t, info.ImageCompression.Evicted, 0)
	require.Equal(t, 12, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request),
		"22 images are retired down to the low watermark of 20")
}

// TestEvictionKeepsAChannelLimitOverTheLearnedCeiling covers the precedence: a
// channel that configures its own limit is not moved by what the upstream wrote
// last time.
func TestEvictionKeepsAChannelLimitOverTheLearnedCeiling(t *testing.T) {
	publishEvictionSettings(t, true, 2, 0)
	clearUpstreamImageCeilings(t)
	channel := upstreamImageCeilingTestChannel
	RecordUpstreamImageCeiling(channel, imageLimitTestModel, upstreamImageCeilingRefusal(8))

	request, raw := evictionChatBody(t, 22, "look")
	ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 20})
	common.SetContextKey(ctx, constant.ContextKeyChannelId, channel)
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.Nil(t, apiErr)
	require.NotNil(t, info.ImageCompression)
	require.Equal(t, 12, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request),
		"the channel limit of 20 decides, not the learned ceiling of 8")
}

// TestEvictionKeepsANonZeroGlobalCeilingOverTheLearnedCeiling keeps the setting
// meaningful after the store exists: an operator who measured a limit of their
// own is not overridden by what the upstream last said.
func TestEvictionKeepsANonZeroGlobalCeilingOverTheLearnedCeiling(t *testing.T) {
	publishEvictionSettings(t, true, 2, 20)
	clearUpstreamImageCeilings(t)
	channel := upstreamImageCeilingTestChannel
	RecordUpstreamImageCeiling(channel, imageLimitTestModel, upstreamImageCeilingRefusal(8))

	request, raw := evictionChatBody(t, 22, "look")
	ctx := evictionContext(t, raw, dto.ChannelSettings{})
	common.SetContextKey(ctx, constant.ContextKeyChannelId, channel)
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	restore, apiErr := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.Nil(t, apiErr)
	require.NotNil(t, info.ImageCompression)
	require.Equal(t, 12, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request),
		"the global ceiling of 20 decides, not the learned ceiling of 8")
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
	require.Equal(t, image_compress.RenderEvictPlaceholder(image_compress.DefaultEvictPlaceholder, imageData("0")),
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

// TestEvictionCarriesTheFingerprintAcrossARetry covers the second attempt of one
// request. beforeEach attempt the relay runs ResetRequestAttemptObservations and
// then ApplyForAttempt again, and prepare runs only on the first attempt, so the
// retry reinstalls the stored evicted body with no pass of its own. The carried
// fingerprint must therefore be re-attached next to that install: without it the
// adaptor derives the cascade from the stored body and reads the placeholder as
// the conversation's opening text.
func TestEvictionCarriesTheFingerprintAcrossARetry(t *testing.T) {
	evictionSettings(t, true, 2)
	request, raw := evictionChatBody(t, 22, "")
	ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 20})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()

	for attempt := 1; attempt <= 2; attempt++ {
		ResetRequestAttemptObservations(info)
		restore, apiErr := processing.ApplyForAttempt(ctx, info)
		require.Nil(t, apiErr, "attempt %d", attempt)
		require.True(t, processing.prepared, "attempt %d", attempt)
		require.NotNil(t, info.ConversationFingerprint, "attempt %d carries the fingerprint", attempt)
		require.Empty(t, *info.ConversationFingerprint, "attempt %d carries the image-only opening turn", attempt)
		require.Equal(t, image_compress.RenderEvictPlaceholder(image_compress.DefaultEvictPlaceholder, imageData("0")),
			info.Request.(*dto.GeneralOpenAIRequest).Messages[0].ParseContent()[0].Text, "attempt %d", attempt)
		require.Equal(t, 12, relaycommon.RequestImageCount(types.RelayFormatOpenAI, info.Request), "attempt %d", attempt)
		restore()
		require.Nil(t, info.ConversationFingerprint, "attempt %d restores the fingerprint", attempt)
	}
}

// TestConversationFingerprintMatchesTheAdaptor pins the carried value to the one
// the Antigravity adaptor derives, by construction: deriveFingerprint converts
// the request with the real converter and walks the result with the adaptor's
// own function, so the two must agree for every inbound shape. The trailing
// cases are the shapes inspection got wrong — a markdown data URL, a roleless
// Responses item — and they are fixed here by construction rather than by
// teaching the fallback reader a new shape.
func responsesInput(t *testing.T, items []any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(items)
	require.NoError(t, err)
	return raw
}

func preprocessingPNG(t *testing.T, width, height int) string {
	t.Helper()
	var source bytes.Buffer
	require.NoError(t, png.Encode(&source, image.NewRGBA(image.Rect(0, 0, width, height))))
	return base64.StdEncoding.EncodeToString(source.Bytes())
}

func TestConversationFingerprintMatchesTheAdaptor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	markdownImage := "![shot](data:image/png;base64," + preprocessingPNG(t, 1, 1) + ")"
	texted := func(text string) map[string]any {
		return map[string]any{"type": "text", "text": text}
	}
	image := map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,aW1hZ2U="}}
	cases := []struct {
		name    string
		format  types.RelayFormat
		request dto.Request
		want    string
	}{
		{
			name:   "chat text then a text-less user turn",
			format: types.RelayFormatOpenAI,
			want:   "follow up",
			request: &dto.GeneralOpenAIRequest{Messages: []dto.Message{
				{Role: "user", Content: []any{image}},
				{Role: "assistant", Content: "working"},
				{Role: "user", Content: []any{texted("follow up")}},
			}},
		},
		{
			name:   "chat every user turn text-less",
			format: types.RelayFormatOpenAI,
			want:   "",
			request: &dto.GeneralOpenAIRequest{Messages: []dto.Message{
				{Role: "user", Content: []any{image}},
				{Role: "user", Content: []any{image}},
			}},
		},
		{
			name:   "chat opening text",
			format: types.RelayFormatOpenAI,
			want:   "open the pod bay doors",
			request: &dto.GeneralOpenAIRequest{Messages: []dto.Message{
				{Role: "system", Content: "system prompt"},
				{Role: "user", Content: "open the pod bay doors"},
			}},
		},
		{
			name:   "responses image turn then text turn",
			format: types.RelayFormatOpenAIResponses,
			want:   "follow up",
			request: &dto.OpenAIResponsesRequest{Model: "gemini-4-neon-medium", Input: responsesInput(t, []any{
				map[string]any{"role": "user", "content": []any{
					map[string]any{"type": "input_image", "image_url": "data:image/png;base64,aW1hZ2U="},
				}},
				map[string]any{"role": "user", "content": []any{
					map[string]any{"type": "input_text", "text": "follow up"},
				}},
			})},
		},
		{
			name:   "claude image turn then text turn",
			format: types.RelayFormatClaude,
			want:   "follow up",
			request: &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
				{Role: "user", Content: []any{map[string]any{"type": "image", "source": map[string]any{
					"type": "base64", "media_type": "image/png", "data": "aW1hZ2U=",
				}}}},
				{Role: "assistant", Content: "seen"},
				{Role: "user", Content: []any{map[string]any{"type": "text", "text": "follow up"}}},
			}},
		},
		{
			name:   "claude string content opening turn",
			format: types.RelayFormatClaude,
			want:   "opening words",
			request: &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
				{Role: "user", Content: "opening words"},
				{Role: "assistant", Content: "ok"},
				{Role: "user", Content: []any{map[string]any{"type": "text", "text": "follow up"}}},
			}},
		},
		{
			name:   "responses roleless message item",
			format: types.RelayFormatOpenAIResponses,
			want:   "roleless words",
			request: &dto.OpenAIResponsesRequest{Model: "gemini-4-neon-medium", Input: responsesInput(t, []any{
				map[string]any{"type": "message", "content": []any{
					map[string]any{"type": "input_text", "text": "roleless words"},
				}},
				map[string]any{"role": "user", "content": []any{
					map[string]any{"type": "input_text", "text": "follow up"},
				}},
			})},
		},
		{
			name:   "gemini image turn then text turn",
			format: types.RelayFormatGemini,
			want:   "follow up",
			request: &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{
				{Role: "user", Parts: []dto.GeminiPart{{InlineData: &dto.GeminiInlineData{MimeType: "image/png", Data: "aW1hZ2U="}}}},
				{Role: "model", Parts: []dto.GeminiPart{{Text: "seen"}}},
				{Role: "user", Parts: []dto.GeminiPart{{Text: "follow up"}}},
			}},
		},
		{
			// A data URL inside markdown text becomes inlineData with no text, so
			// the opening turn carries nothing to read and the walk continues to
			// the next user turn. The fallback reader would return the markdown.
			name:   "chat markdown data url opening turn",
			format: types.RelayFormatOpenAI,
			want:   "follow up",
			request: &dto.GeneralOpenAIRequest{Messages: []dto.Message{
				{Role: "user", Content: markdownImage},
				{Role: "user", Content: []any{texted("follow up")}},
			}},
		},
		{
			name:   "claude markdown data url opening turn",
			format: types.RelayFormatClaude,
			want:   "follow up",
			request: &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
				{Role: "user", Content: markdownImage},
				{Role: "assistant", Content: "seen"},
				{Role: "user", Content: []any{map[string]any{"type": "text", "text": "follow up"}}},
			}},
		},
		{
			// A roleless item without a type is sent upstream as a user turn by
			// the converter, so the adaptor reads its text. The fallback reader
			// only treats a roleless item as user when it is a message.
			name:   "responses roleless item without a type",
			format: types.RelayFormatOpenAIResponses,
			want:   "roleless words",
			request: &dto.OpenAIResponsesRequest{Model: "gemini-4-neon-medium", Input: responsesInput(t, []any{
				map[string]any{"content": []any{
					map[string]any{"type": "input_text", "text": "roleless words"},
				}},
				map[string]any{"role": "user", "content": []any{
					map[string]any{"type": "input_text", "text": "follow up"},
				}},
			})},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := antigravityEvictionInfo(testCase.request, testCase.format, ctx)
			require.Nil(t, info.ChannelMeta, "the prepass runs before the handler attaches ChannelMeta")
			carried := deriveFingerprint(ctx, info, testCase.format)
			require.NotNil(t, carried)
			require.Equal(t, testCase.want, *carried, "the carried value is what the adaptor reads")
			require.Equal(t, adaptorFingerprint(t, ctx, info, testCase.request, testCase.format), *carried,
				"the carried value must equal the value the adaptor derives from the converted request")
		})
	}
}

// antigravityEvictionInfo is the session an eviction pass sees on an Antigravity
// channel: the distributor has published the channel in the gin context and the
// handler has not attached ChannelMeta yet. deriveFingerprint must convert from
// that shape, which is why the context keys are set rather than ChannelMeta.
func antigravityEvictionInfo(request dto.Request, format types.RelayFormat, ctx *gin.Context) *relaycommon.RelayInfo {
	info := evictionInfo(request)
	info.RelayFormat = format
	setChannelContext(ctx, constant.ChannelTypeAntigravity, 1, imageLimitTestModel)
	return info
}

// setChannelContext fills what SetupContextForSelectedChannel publishes for the
// selected channel before the attempt loop.
func setChannelContext(ctx *gin.Context, channelType, channelID int, modelName string) {
	common.SetContextKey(ctx, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(ctx, constant.ContextKeyChannelId, channelID)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, modelName)
}

// TestDeriveFingerprintConvertsWithoutChannelMeta pins the production order: the
// prepass sees only the distributor's context keys, with ChannelMeta still nil.
// Channel identity therefore has to come from the context, and a gate that read
// ChannelMeta would leave the carried value on the by-shape reader and fail
// here. The request opens with a markdown data URL, which the two readers
// disagree on: the fallback returns the markdown text, the conversion returns
// the next user turn's text. The reference conversion runs afterwards with
// ChannelMeta attached as the handler does it.
func TestDeriveFingerprintConvertsWithoutChannelMeta(t *testing.T) {
	gin.SetMode(gin.TestMode)
	markdownImage := "![shot](data:image/png;base64," + preprocessingPNG(t, 1, 1) + ")"
	request := &dto.GeneralOpenAIRequest{Messages: []dto.Message{
		{Role: "user", Content: markdownImage},
		{Role: "user", Content: []any{map[string]any{"type": "text", "text": "follow up"}}},
	}}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := antigravityEvictionInfo(request, types.RelayFormatOpenAI, ctx)
	require.Nil(t, info.ChannelMeta)
	require.Equal(t, markdownImage, conversationFingerprint(info.RelayFormat, request),
		"the fallback reader returns the markdown, so a gate that does not convert is visible below")

	carried := deriveFingerprint(ctx, info, info.RelayFormat)
	require.NotNil(t, carried)
	require.Equal(t, "follow up", *carried,
		"the conversion the gate now reaches skips the image-only opening turn")

	// The handler path: ChannelMeta is attached from the same context keys.
	info.InitChannelMeta(ctx)
	require.Equal(t, constant.ChannelTypeAntigravity, info.GetChannelType())
	require.Equal(t, checkpointFingerprint(t, ctx, info, request), *carried,
		"the prepass value must equal what the adaptor derives after InitChannelMeta")
}

func checkpointFingerprint(t *testing.T, ctx *gin.Context, info *relaycommon.RelayInfo, request dto.Request) string {
	t.Helper()
	result, err := relayconvert.ConvertRequest(ctx, info, types.RelayFormatGemini, request)
	require.NoError(t, err)
	converted, ok := result.Value.(*dto.GeminiChatRequest)
	require.True(t, ok)
	return antigravity.ConversationFingerprint(converted)
}

// adaptorFingerprint is the value the Antigravity adaptor derives from the
// request: the real converter's output, walked by the adaptor's own function.
func adaptorFingerprint(t *testing.T, ctx *gin.Context, info *relaycommon.RelayInfo, request dto.Request, format types.RelayFormat) string {
	t.Helper()
	if format == types.RelayFormatGemini {
		return antigravity.ConversationFingerprint(request.(*dto.GeminiChatRequest))
	}
	// The adaptor converts with the session's own RelayInfo, so the reference
	// value is computed the same way rather than through the derivation's
	// standalone copy of it.
	result, err := relayconvert.ConvertRequest(ctx, info, types.RelayFormatGemini, request)
	require.NoError(t, err)
	converted, ok := result.Value.(*dto.GeminiChatRequest)
	require.True(t, ok)
	return antigravity.ConversationFingerprint(converted)
}

func TestImageCompressionObservationIsNotAccumulatedOnRetry(t *testing.T) {
	settings := image_compression_setting.Defaults()
	settings.Enabled = true
	settings.MinDimension, settings.MaxDimension = 256, 256
	settings.TargetFormat = "png"
	body := `{"model":"gpt-test","input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,` + preprocessingPNG(t, 640, 480) + `"}]}]}`
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	request := &dto.OpenAIResponsesRequest{}
	require.NoError(t, common.UnmarshalBodyReusable(ctx, request))
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, OriginModelName: "gpt-test", Request: request}
	processing := &RequestPreprocessing{settings: settings}
	defer processing.Close()

	restore, err := processing.ApplyForAttempt(ctx, info)
	require.Nil(t, err)
	require.Equal(t, "compressed", info.ImageCompression.Reason)
	require.Equal(t, 1, info.ImageCompression.Processed)
	require.NotNil(t, info.ImageCompression.Preprocessing)
	info.ImageCompression.ObserveHTTPBody(ctx.Request, types.RelayFormatOpenAIResponses)
	require.NotNil(t, info.ImageCompression.OutboundCompressed)
	require.Equal(t, 1, *info.ImageCompression.OutboundCompressed)
	first := info.RequestObservation().Image
	require.Equal(t, "compressed", first.Reason)
	restore()

	ResetRequestAttemptObservations(info)
	restore, err = processing.ApplyForAttempt(ctx, info)
	require.Nil(t, err)
	defer restore()
	second := info.RequestObservation().Image
	require.Equal(t, "retained", second.Reason)
	require.Zero(t, second.Processed)
	require.Zero(t, second.SavedBytes)
	require.Zero(t, second.ElapsedMS)
	require.Zero(t, second.Skipped)
	require.Zero(t, second.Failed)
	require.Equal(t, first.Preprocessing, second.Preprocessing)
	require.Equal(t, 1, second.Preprocessing.Processed)
	require.NotNil(t, second.OutboundCompressed)
	require.Equal(t, *first.OutboundCompressed, *second.OutboundCompressed)
	require.NotNil(t, second.OutboundSavedBytes)
	require.Equal(t, *first.OutboundSavedBytes, *second.OutboundSavedBytes)
	require.Equal(t, "observed", second.OutboundStatus)
	info.ImageCompression.ObserveHTTPBody(ctx.Request, types.RelayFormatOpenAIResponses)
	carried := info.RequestObservation().Image
	require.Equal(t, *first.OutboundCompressed, *carried.OutboundCompressed)
	require.Equal(t, *first.OutboundSavedBytes, *carried.OutboundSavedBytes)
}

func TestImagePreprocessingRetryWithoutCompressionKeepsCountsEmpty(t *testing.T) {
	settings := image_compression_setting.Defaults()
	settings.Enabled = true
	body := `{"model":"gpt-test","input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]}]}`
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	request := &dto.OpenAIResponsesRequest{}
	require.NoError(t, common.UnmarshalBodyReusable(ctx, request))
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, OriginModelName: "gpt-test", Request: request}
	processing := &RequestPreprocessing{settings: settings}
	defer processing.Close()

	restore, err := processing.ApplyForAttempt(ctx, info)
	require.Nil(t, err)
	require.Equal(t, "retained", info.RequestObservation().Image.Reason)
	info.ImageCompression.ObserveHTTPBody(ctx.Request, types.RelayFormatOpenAIResponses)
	require.Nil(t, info.ImageCompression.OutboundCompressed)
	restore()

	ResetRequestAttemptObservations(info)
	restore, err = processing.ApplyForAttempt(ctx, info)
	require.Nil(t, err)
	defer restore()
	final := info.RequestObservation().Image
	require.Equal(t, "retained", final.Reason)
	require.Nil(t, final.OutboundCompressed)
	require.Nil(t, final.OutboundSavedBytes)
	require.Empty(t, final.OutboundStatus)
}
