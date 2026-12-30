package relay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/pkg/hookjs"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/image_compress"
	"github.com/186526/new-api/setting/image_compression_setting"
	"github.com/gin-gonic/gin"
)

type RequestPreprocessing struct {
	settings  image_compression_setting.Settings
	prepared  bool
	policyKey *imagePolicyKey
	storage   common.BodyStorage
	meta      relaycommon.ImageCompressionMeta
	failure   *types.NewAPIError
	// fingerprint is the opening user text read from the body the client sent,
	// stored when eviction rewrites the body. prepare fills it once, and every
	// install of the stored body re-attaches it, because prepare runs only on
	// the first attempt with a given policy. A nil
	// field means no attempt has rewritten the body yet.
	fingerprint *string
}

func NewRequestPreprocessing(info *relaycommon.RelayInfo) *RequestPreprocessing {
	helper.PrepareAutoReasoning(info)
	return &RequestPreprocessing{settings: image_compression_setting.Get()}
}

func (processing *RequestPreprocessing) Close() {
	if processing.storage != nil {
		_ = processing.storage.Close()
	}
}

// ResetRequestAttemptObservations clears previous attempt observations,
// including when selection or an image ceiling rejects this attempt before
// conversion. The shape probe is one of them: it describes the body one attempt
// built, and the RelayInfo is reused by every attempt of a request, so a stale
// plan would otherwise be published for an attempt that classified nothing.
// The conversion chain is another, and it is user-visible in the consume log: a
// handler rewrites it, so an attempt rejected before its handler runs would
// publish the previous attempt's hops. It is re-seeded with the inbound format,
// exactly as GenRelayInfo seeded it for the first attempt.
func ResetRequestAttemptObservations(info *relaycommon.RelayInfo) {
	if previous := info.ImageCompression; previous != nil && previous.Preprocessing != nil {
		info.ImageCompression = &relaycommon.ImageCompressionMeta{Preprocessing: previous.Preprocessing}
	} else {
		info.ImageCompression = nil
	}
	info.AutoReasoning.ResetAttempt()
	info.RequestShape = relaycommon.RequestShape{}
	info.RequestConversionChain = nil
	info.InitRequestConversionChain()
}

// ApplyForAttempt checks the selected channel's ceiling on the baseline before
// installing the outbound representation. Restore before selecting another channel.
//
// Image eviction runs before the ceiling, because it is what lowers the count
// the ceiling reads. The evicted body is installed once, together with the
// compressed body, and the ceiling then re-counts exactly what the upstream
// receives; a body the pass could not fit keeps the refusal it would have had.
func (processing *RequestPreprocessing) ApplyForAttempt(c *gin.Context, info *relaycommon.RelayInfo) (func(), *types.NewAPIError) {
	restore := func() {}
	settings, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	mapping := common.GetContextKeyString(c, constant.ContextKeyChannelModelMapping)
	channelID := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	channelName := common.GetContextKeyString(c, constant.ContextKeyChannelName)
	checkCeiling := func() *types.NewAPIError {
		return CheckRequestImageLimitForModels(info.Request, info.RelayFormat, settings, mapping, channelID, channelName, info.OriginModelName)
	}
	if !processing.settings.Enabled && !processing.settings.EvictEnabled {
		return restore, checkCeiling()
	}
	reason, evictLimit, policy := processing.plan(c, info, settings, mapping, channelID)
	if reason != "" {
		if processing.settings.Enabled {
			info.ImageCompression = &relaycommon.ImageCompressionMeta{Preprocessing: processing.meta.Preprocessing, Reason: reason}
		}
		return restore, checkCeiling()
	}
	evicts := evictLimit > 0 && relaycommon.RequestImageCount(info.RelayFormat, info.Request) > evictLimit
	if policy != nil && processing.settings.EvictEnabled && hookjs.Enabled("imageEviction") {
		evicts = true
	}
	if !processing.settings.Enabled && !evicts {
		return restore, checkCeiling()
	}
	processing.selectPolicy(policy)
	attempt := &relaycommon.ImageCompressionMeta{Preprocessing: processing.meta.Preprocessing}
	info.ImageCompression = attempt
	if !evicts {
		if err := checkCeiling(); err != nil {
			return restore, err
		}
	}
	previousFingerprint := info.ConversationFingerprint
	installRestore := func() {}
	firstPreparation := !processing.prepared
	if firstPreparation {
		processing.prepared = true
		processing.prepare(c, info, evictLimit, policy)
		// The outbound observation runs after this call returns and writes
		// through info.ImageCompression, so the attempt that compressed
		// observes into the preparation itself; a retry copies the figures
		// below from there.
		attempt = &processing.meta
		info.ImageCompression = attempt
	}
	if processing.failure == nil && processing.storage != nil {
		installRestore = processing.install(c, info)
		// Retries with the same policy may reinstall the stored
		// body without calling prepare, so the fingerprint is re-attached here, next
		// to every install, rather than being left to the pass that read it.
		info.ConversationFingerprint = processing.fingerprint
	}
	restore = func() {
		installRestore()
		info.ConversationFingerprint = previousFingerprint
	}
	if firstPreparation {
		*attempt = processing.meta
	} else {
		// The body is compressed once per policy; every later attempt
		// reinstalls that same body. Only the attempt that ran the pass reports
		// its own counts, so this one keeps the inherited Preprocessing, zeroes
		// its figures and reads "retained": the outbound observation credits
		// nothing unless the attempt compressed, which keeps one compression
		// from being logged once per retry. The figures the first attempt did
		// observe are carried along, because request-level metrics sample the
		// final attempt and would otherwise lose them.
		attempt.Reason = "retained"
		attempt.OutboundStatus = processing.meta.OutboundStatus
		attempt.OutboundCompressed = processing.meta.OutboundCompressed
		attempt.OutboundSavedBytes = processing.meta.OutboundSavedBytes
	}
	// The ceiling counts the body the upstream will receive. After an install
	// that is the evicted and compressed body; a pass that produced nothing to
	// install leaves the baseline, which keeps its refusal.
	if evicts && processing.failure == nil {
		if err := checkCeiling(); err != nil {
			restore()
			return func() {}, err
		}
	}
	return restore, processing.failure
}

// plan names why a request keeps its body untouched, or returns an empty reason
// and the image limit eviction works towards when the body may be rewritten. A
// channel image limit wins over the global eviction ceiling, so an operator who
// measured one model's limit does not have to raise the global one to match.
//
// A zero evict_max_images means the target follows the upstream: the channel's
// own limit was consulted first, and what is left is the ceiling the upstream
// wrote the last time it refused this channel and model. A pair the upstream has
// never refused gets no target, so nothing is evicted until it names one.
func (processing *RequestPreprocessing) plan(c *gin.Context, info *relaycommon.RelayInfo, settings dto.ChannelSettings, mapping string, channelID int) (string, int, *image_compress.Policy) {
	if !supportsImageCompression(info) || !common.IsJSONMediaType(common.MediaTypeOf(c.GetHeader("Content-Type"))) {
		return "unsupported", 0, nil
	}
	if helper.RequestPassesThrough(c, info, settings) {
		return "passthrough", 0, nil
	}
	names, err := UpstreamModelNames(settings, mapping, info.OriginModelName)
	if err != nil || !processing.appliesTo(channelID, names...) {
		return "excluded", 0, nil
	}
	limit := settings.ImageLimitForModel(names...)
	evictLimit := 0
	if processing.settings.EvictEnabled {
		evictLimit = limit
		if evictLimit <= 0 {
			evictLimit = processing.settings.EvictMaxImages
		}
		if evictLimit <= 0 {
			evictLimit = UpstreamImageCeiling(channelID, info.OriginModelName)
		}
	}
	if !(processing.settings.Enabled && hookjs.Enabled("imageCompression") || processing.settings.EvictEnabled && hookjs.Enabled("imageEviction")) {
		return "", evictLimit, nil
	}
	if info.RequestPolicyFrozen() {
		return "", evictLimit, nil
	}
	mapped := info.OriginModelName
	if len(names) > 0 {
		mapped = names[len(names)-1]
	}
	return "", evictLimit, &image_compress.Policy{
		Context: c, Model: info.OriginModelName, MappedModel: mapped, ChannelID: channelID,
		Group: info.UsingGroup, Limit: max(evictLimit, limit), Config: processing.settings,
	}
}

type imagePolicyKey struct {
	channel, limit int
	group, model   string
	epoch          uint64
}

// A retry may change the image budget or the selected script. Only a body
// prepared for the same policy can be reused. The caller has restored the
// original request before entering this attempt.
func (processing *RequestPreprocessing) selectPolicy(policy *image_compress.Policy) {
	if policy == nil && processing.policyKey == nil {
		return
	}
	var key *imagePolicyKey
	if policy != nil {
		key = &imagePolicyKey{policy.ChannelID, policy.Limit, policy.Group, policy.MappedModel, hookjs.Epoch()}
		if processing.policyKey != nil && *key == *processing.policyKey {
			return
		}
	}
	processing.Close()
	*processing = RequestPreprocessing{settings: processing.settings, policyKey: key}
}

// appliesTo reports whether the request-policy scope covers this channel and
// model. Eviction runs with compression switched off, so the scope is read as if
// the feature were on: the channel and model filters decide, not the switch.
func (processing *RequestPreprocessing) appliesTo(channelID int, names ...string) bool {
	scoped := processing.settings
	scoped.Enabled = true
	return scoped.Applies(channelID, names...)
}

func supportsImageCompression(info *relaycommon.RelayInfo) bool {
	switch info.Request.(type) {
	case *dto.GeneralOpenAIRequest:
		return info.RelayMode == relayconstant.RelayModeChatCompletions
	case *dto.OpenAIResponsesRequest, *dto.ClaudeRequest, *dto.GeminiChatRequest:
		return true
	default:
		return false
	}
}

// prepare produces the body one attempt sends: the baseline with the earliest
// images replaced by placeholders when evictLimit is positive and the request
// carries more images than that, then the compression pass over the result.
// Everything derived from the baseline — the conversation fingerprint the
// Antigravity adaptor keys its cascade on and the evidence the outbound
// observer matches against — is read from raw, before either rewrite.
func (processing *RequestPreprocessing) prepare(c *gin.Context, info *relaycommon.RelayInfo, evictLimit int, policy *image_compress.Policy) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		processing.fail(c, err)
		return
	}
	raw, err := storage.Bytes()
	if err != nil {
		processing.fail(c, err)
		return
	}
	format := info.RelayFormat
	original, evicted := raw, 0
	if evictLimit > 0 || policy != nil && processing.settings.EvictEnabled && hookjs.Enabled("imageEviction") {
		evictedBody, stats, err := policy.Evict(c.Request.Context(), processing.evictSettings(evictLimit), format, raw)
		switch {
		case err == nil:
			evicted = stats.Retired
		case errors.Is(err, image_compress.ErrEvictData), errors.Is(err, image_compress.ErrEvictFormat):
			// The body cannot be read as this format. Leave it whole and let the
			// ceiling refuse it, which is what happened before eviction existed.
		default:
			processing.fail(c, err)
			return
		}
		if len(evictedBody) != 0 {
			original = evictedBody
		}
	}
	body, stats, err := policy.Rewrite(c.Request.Context(), processing.settings, format, original, service.DownloadCompressionImage)
	processing.meta = relaycommon.ImageCompressionMeta{
		Processed: stats.Processed, SavedBytes: stats.Saved, ElapsedMS: stats.Elapsed, Skipped: stats.Skipped, Failed: stats.Failed, Evicted: evicted,
	}
	// The work record is what the dashboard reads for compression runs; an
	// eviction-only pass must not count as one, or it would report a run whose
	// processed count is zero.
	if processing.settings.Enabled {
		processing.meta.Preprocessing = &relaycommon.ImageCompressionWork{
			Processed: stats.Processed, SavedBytes: stats.Saved, ElapsedMS: stats.Elapsed, Skipped: stats.Skipped, Failed: stats.Failed,
		}
	}
	if err != nil {
		processing.fail(c, err)
		return
	}
	if evicted > 0 {
		// An evicted image that opened the conversation is no longer text the
		// adaptor can read, so the fingerprint is carried from the baseline. It
		// is stored on the pass, not on this attempt, so a retry that reinstalls
		// the same body re-attaches it.
		processing.fingerprint = deriveFingerprint(c, info, format)
	}
	switch {
	case len(body) != 0:
		processing.storage, err = common.CreateBodyStorage(body)
		if err != nil {
			processing.fail(c, err)
			return
		}
		processing.meta.Reason = "compressed"
		processing.meta.TrackOutboundImages(raw, body, format)
	case evicted > 0:
		processing.storage, err = common.CreateBodyStorage(original)
		if err != nil {
			processing.fail(c, err)
			return
		}
		processing.meta.Reason = "compressed"
	case stats.Failed > 0:
		processing.meta.Reason = "failed"
	default:
		processing.meta.Reason = "retained"
	}
}

// evictSettings shapes one eviction pass. KeepNewest above the limit would ask
// for more images to stay than the upstream accepts and make the pass retire
// nothing, so the target is clamped to the limit: the pass then keeps the
// newest images up to the limit instead of sending the refusal unchanged.
func (processing *RequestPreprocessing) evictSettings(limit int) image_compress.EvictSettings {
	return image_compress.EvictSettings{
		Limit:        limit,
		KeepNewest:   min(processing.settings.EvictKeepNewest, limit),
		LowWatermark: processing.settings.EvictLowWatermarkPercent,
		Placeholder:  processing.evictPlaceholder(),
	}
}

func (processing *RequestPreprocessing) evictPlaceholder() string {
	if processing.settings.EvictPlaceholder != "" {
		return processing.settings.EvictPlaceholder
	}
	return image_compress.DefaultEvictPlaceholder
}

func (processing *RequestPreprocessing) fail(c *gin.Context, err error) {
	if errors.Is(err, hookjs.ErrRejected) {
		processing.meta.Reason = "hook_rejected"
		processing.failure = types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgGatewayRequestRejected)), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		return
	}
	processing.meta.Reason = "failed"
	if errors.Is(err, image_compress.ErrImageLimit) || errors.Is(err, context.DeadlineExceeded) {
		processing.meta.Reason = "budget"
	}
	processing.meta.Processed, processing.meta.SavedBytes = 0, 0
	if processing.settings.FailurePolicy != "reject_request" {
		return
	}
	status := http.StatusBadRequest
	if errors.Is(err, image_compress.ErrImageLimit) {
		status = http.StatusRequestEntityTooLarge
	}
	processing.failure = types.NewErrorWithStatusCode(errors.New("request image compression failed"), types.ErrorCodeInvalidRequest, status, types.ErrOptionWithSkipRetry())
}

func (processing *RequestPreprocessing) install(c *gin.Context, info *relaycommon.RelayInfo) func() {
	baseline, _ := c.Get(common.KeyBodyStorage)
	// The client body stays reachable while this rewritten one is installed:
	// GetRequestBody may never have run, so the release anchor is kept here too.
	if baseline != nil {
		c.Set(common.KeyRawBodyStorage, baseline)
	}
	legacy, _ := c.Get(common.KeyRequestBody)
	body, length, getBody := c.Request.Body, c.Request.ContentLength, c.Request.GetBody
	headers := c.Request.Header
	request := info.Request
	restore := func() {
		c.Set(common.KeyBodyStorage, baseline)
		c.Set(common.KeyRequestBody, legacy)
		c.Request.Body, c.Request.ContentLength, c.Request.GetBody = body, length, getBody
		c.Request.Header = headers
		info.Request = request
	}
	c.Set(common.KeyBodyStorage, processing.storage)
	c.Set(common.KeyRequestBody, nil)
	c.Request.Body = io.NopCloser(processing.storage)
	c.Request.ContentLength = processing.storage.Size()
	c.Request.GetBody = processing.storage.NewReader
	c.Request.Header = headers.Clone()
	c.Request.Header.Set("Content-Length", strconv.FormatInt(c.Request.ContentLength, 10))
	rewritten, err := helper.GetAndValidateRequest(c, info.RelayFormat)
	if err != nil {
		restore()
		processing.fail(c, err)
		_ = processing.storage.Close()
		processing.storage = nil
		return func() {}
	}
	if original, ok := request.(*dto.OpenAIResponsesRequest); ok {
		// WebSocket normalization clears these HTTP fields before conversion.
		updated := rewritten.(*dto.OpenAIResponsesRequest)
		updated.Stream, updated.StreamOptions = original.Stream, original.StreamOptions
	}
	info.Request = rewritten
	return restore
}
