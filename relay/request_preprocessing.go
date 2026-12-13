package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel/antigravity"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/image_compress"
	"github.com/QuantumNous/new-api/setting/image_compression_setting"
	"github.com/gin-gonic/gin"
)

type RequestPreprocessing struct {
	settings image_compression_setting.Settings
	prepared bool
	storage  common.BodyStorage
	meta     relaycommon.ImageCompressionMeta
	failure  *types.NewAPIError
	// fingerprint is the opening user text read from the body the client sent,
	// stored when eviction rewritten the body. prepare fills it once, and every
	// install of the stored body re-attaches it, because prepare runs only on
	// the first attempt while a retry reinstalls the same stored body. A nil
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
	reason, evictLimit := processing.plan(c, info, settings, mapping, channelID)
	if reason != "" {
		if processing.settings.Enabled {
			info.ImageCompression = &relaycommon.ImageCompressionMeta{Preprocessing: processing.meta.Preprocessing, Reason: reason}
		}
		return restore, checkCeiling()
	}
	evicts := evictLimit > 0 && relaycommon.RequestImageCount(info.RelayFormat, info.Request) > evictLimit
	if !processing.settings.Enabled && !evicts {
		return restore, checkCeiling()
	}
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
		processing.prepare(c, info, evictLimit)
		// The outbound observation runs after this call returns and writes
		// through info.ImageCompression, so the attempt that compressed
		// observes into the preparation itself; a retry copies the figures
		// below from there.
		attempt = &processing.meta
		info.ImageCompression = attempt
	}
	if processing.failure == nil && processing.storage != nil {
		installRestore = processing.install(c, info)
		// prepare runs once, on the first attempt; a retry reinstalls the same
		// stored body without it, so the fingerprint is re-attached here, next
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
		// The body is compressed once per request; every later attempt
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
func (processing *RequestPreprocessing) plan(c *gin.Context, info *relaycommon.RelayInfo, settings dto.ChannelSettings, mapping string, channelID int) (string, int) {
	if !supportsImageCompression(info) || !common.IsJSONMediaType(common.MediaTypeOf(c.GetHeader("Content-Type"))) {
		return "unsupported", 0
	}
	if helper.RequestPassesThrough(c, info, settings) {
		return "passthrough", 0
	}
	names, err := UpstreamModelNames(settings, mapping, info.OriginModelName)
	if err != nil || !processing.appliesTo(channelID, names...) {
		return "excluded", 0
	}
	if !processing.settings.EvictEnabled {
		return "", 0
	}
	if limit := settings.ImageLimitForModel(names...); limit > 0 {
		return "", limit
	}
	if processing.settings.EvictMaxImages > 0 {
		return "", processing.settings.EvictMaxImages
	}
	return "", UpstreamImageCeiling(channelID, info.OriginModelName)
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
func (processing *RequestPreprocessing) prepare(c *gin.Context, info *relaycommon.RelayInfo, evictLimit int) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		processing.fail(err)
		return
	}
	raw, err := storage.Bytes()
	if err != nil {
		processing.fail(err)
		return
	}
	format := info.RelayFormat
	original, evicted := raw, 0
	if evictLimit > 0 {
		evictedBody, stats, err := image_compress.Evict(c.Request.Context(), processing.evictSettings(evictLimit), format, raw)
		switch {
		case err == nil:
			evicted = stats.Retired
		case errors.Is(err, image_compress.ErrEvictData), errors.Is(err, image_compress.ErrEvictFormat):
			// The body cannot be read as this format. Leave it whole and let the
			// ceiling refuse it, which is what happened before eviction existed.
		default:
			processing.fail(err)
			return
		}
		if len(evictedBody) != 0 {
			original = evictedBody
		}
	}
	body, stats, err := image_compress.Rewrite(c.Request.Context(), processing.settings, format, original, service.DownloadCompressionImage)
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
		processing.fail(err)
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
			processing.fail(err)
			return
		}
		processing.meta.Reason = "compressed"
		processing.meta.TrackOutboundImages(raw, body, format)
	case evicted > 0:
		processing.storage, err = common.CreateBodyStorage(original)
		if err != nil {
			processing.fail(err)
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

func (processing *RequestPreprocessing) fail(err error) {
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
		processing.fail(err)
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

// deriveFingerprint reads the conversation's opening text the way the
// Antigravity adaptor will read it, by construction: it converts the
// pre-eviction request with the converter the adaptor runs and walks the result
// with the adaptor's own function. Reading the inbound shape by inspection kept
// disagreeing with the converter — an image-only turn, a Claude string content,
// a markdown data URL, a roleless Responses item — so the carried value is
// taken from the converted request rather than re-derived from the wire shape.
//
// The conversion runs on a copy of the request through a standalone convmeta.Meta,
// so it cannot mutate the request this attempt sends or record conversion
// diagnostics against the real session. It only runs on a pass that retired
// images and only for an Antigravity channel, so an ordinary request pays
// nothing. A converter failure falls back to the by-shape readers below.
//
// The channel this pass targets is read from the gin context: the distributor
// publishes it before the attempt loop, while RelayInfo.ChannelMeta is attached
// later by the handler's InitChannelMeta. Reading ChannelMeta here would find nil
// on every production path and never convert.
//
// A remote image URL is fetched here through the gin context's file cache, so
// the conversion that actually sends the request reuses that download instead of
// fetching it twice.
func deriveFingerprint(c *gin.Context, info *relaycommon.RelayInfo, format types.RelayFormat) *string {
	fingerprint := conversationFingerprint(format, info.Request)
	// Only an Antigravity attempt reads the carried value, so only there is the
	// extra conversion worth its cost. A later attempt on an Antigravity
	// channel after a first attempt on another type still gets the by-shape
	// value, which is what that attempt would otherwise read from the evicted
	// body.
	if channelTypeForAttempt(c, info) == constant.ChannelTypeAntigravity {
		if derived, ok := convertedFingerprint(c, info, format); ok {
			fingerprint = derived
		}
	}
	return &fingerprint
}

// channelTypeForAttempt is the type of the channel this attempt was routed to.
// The distributor fills the context key before the attempt loop, and the
// handler copies it into ChannelMeta afterwards, so the context answers for
// both the prepass and the adaptor.
func channelTypeForAttempt(c *gin.Context, info *relaycommon.RelayInfo) int {
	if info.HasChannelMeta() {
		return info.GetChannelType()
	}
	return common.GetContextKeyInt(c, constant.ContextKeyChannelType)
}

// convertedFingerprint converts a copy of the request to Gemini and reads it
// with the adaptor's walk. It reports false when the request cannot be
// converted, leaving the caller on the by-shape reader.
func convertedFingerprint(c *gin.Context, info *relaycommon.RelayInfo, format types.RelayFormat) (string, bool) {
	if format == types.RelayFormatGemini {
		request, ok := info.Request.(*dto.GeminiChatRequest)
		if !ok {
			return "", false
		}
		return antigravity.ConversationFingerprint(request), true
	}
	source := requestCopy(info.Request)
	if source == nil {
		return "", false
	}
	result, err := relayconvert.ConvertRequest(c, standaloneMeta(c, info), types.RelayFormatGemini, source)
	if err != nil {
		return "", false
	}
	converted, ok := result.Value.(*dto.GeminiChatRequest)
	if !ok {
		return "", false
	}
	return antigravity.ConversationFingerprint(converted), true
}

// requestCopy returns an independent copy of the parsed request for the
// derivation to convert, because a converter rewrites the request it is given.
func requestCopy(request dto.Request) any {
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		copied, err := common.DeepCopy(typed)
		if err != nil {
			return nil
		}
		return copied
	case *dto.OpenAIResponsesRequest:
		copied, err := common.DeepCopy(typed)
		if err != nil {
			return nil
		}
		return copied
	case *dto.ClaudeRequest:
		copied, err := common.DeepCopy(typed)
		if err != nil {
			return nil
		}
		return copied
	}
	return nil
}

// standaloneMeta is the converter's view of this session for the derivation:
// the channel facts it reads, without the mutable session state a real
// conversion writes back (Responses tool state, conversion chain, reasoning
// effort). Channel identity comes from the gin context on the prepass path,
// where ChannelMeta is not attached yet, so the derivation sees the same
// channel the adaptor will convert for.
func standaloneMeta(c *gin.Context, info *relaycommon.RelayInfo) *convmeta.Values {
	channelType := channelTypeForAttempt(c, info)
	var otherSettings dto.ChannelOtherSettings
	hasOtherSettings := false
	if info.HasChannelMeta() {
		otherSettings, hasOtherSettings = info.ChannelOtherSettings, true
	} else {
		otherSettings, hasOtherSettings = common.GetContextKeyType[dto.ChannelOtherSettings](c, constant.ContextKeyChannelOtherSetting)
	}
	upstreamModel := info.GetUpstreamModelName()
	if upstreamModel == "" {
		upstreamModel = common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	}
	return &convmeta.Values{
		OriginModelName:      info.GetOriginModelName(),
		UpstreamModelName:    upstreamModel,
		ChannelMetaAttached:  channelType != 0,
		ChannelID:            channelIDForAttempt(c, info),
		ChannelType:          channelType,
		IsStream:             info.GetIsStream(),
		ReasoningEffort:      info.GetReasoningEffort(),
		ReasoningConversion:  info.ReasoningState(),
		EstimatePromptTokens: info.GetEstimatePromptTokens(),
		// Built here rather than through info.ConvOptions(): that caches its
		// snapshot on the session, and at prepass time it would cache one
		// rendered for the zero channel type, which the real conversion would
		// then reuse.
		Options: relaycommon.ConvOptionsFor(channelType, otherSettings, hasOtherSettings),
	}
}

// channelIDForAttempt is the selected channel's id, from ChannelMeta when the
// handler has attached it and from the context key before that.
func channelIDForAttempt(c *gin.Context, info *relaycommon.RelayInfo) int {
	if info.HasChannelMeta() {
		return info.GetChannelID()
	}
	return common.GetContextKeyInt(c, constant.ContextKeyChannelId)
}

// conversationFingerprint is the best-effort fallback for deriveFingerprint
// when the request cannot be converted. It walks the inbound shape directly
// (relay/channel/antigravity/request.go conversationFingerprint): every
// user-role turn in order, skipped when it carries no text, and the first
// non-empty text of any user turn. It is not extended to cover shapes the
// converter handles differently; the derivation above is the source of truth.
func conversationFingerprint(format types.RelayFormat, request dto.Request) string {
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if format != types.RelayFormatOpenAI {
			return ""
		}
		return firstChatUserText(typed)
	case *dto.OpenAIResponsesRequest:
		if format != types.RelayFormatOpenAIResponses {
			return ""
		}
		return firstResponsesUserText(typed)
	case *dto.ClaudeRequest:
		if format != types.RelayFormatClaude {
			return ""
		}
		return firstClaudeUserText(typed)
	case *dto.GeminiChatRequest:
		if format != types.RelayFormatGemini {
			return ""
		}
		return firstGeminiUserText(typed)
	}
	return ""
}

func firstChatUserText(request *dto.GeneralOpenAIRequest) string {
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		for _, part := range message.ParseContent() {
			if part.Type == dto.ContentTypeText && part.Text != "" {
				return part.Text
			}
		}
	}
	return ""
}

// firstResponsesUserText walks the input items rather than ParseInput, which
// flattens every item and drops the role that tells a user turn from the tool
// output that follows it. An item without a role is read as user when it is a
// message, because that is the role the converter gives it: the field is
// required by the Responses API, but the gateway accepts and converts a message
// that omits it, and the carried value has to match what the adaptor reads.
func firstResponsesUserText(request *dto.OpenAIResponsesRequest) string {
	if request.Input == nil {
		return ""
	}
	if kitutil.GetJsonType(request.Input) == "string" {
		var text string
		_ = kitutil.Unmarshal(request.Input, &text)
		return text
	}
	var inputs []dto.Input
	if err := kitutil.Unmarshal(request.Input, &inputs); err != nil {
		return ""
	}
	for _, input := range inputs {
		if !responsesItemIsUser(input) {
			continue
		}
		for _, text := range responsesUserText(input.Content) {
			if text != "" {
				return text
			}
		}
	}
	return ""
}

// responsesItemIsUser reports whether one Responses input item is a turn the
// converter sends as a user content. A roleless message defaults to user there.
func responsesItemIsUser(input dto.Input) bool {
	if input.Role == "user" {
		return true
	}
	return input.Role == "" && input.Type == "message"
}

func responsesUserText(content json.RawMessage) []string {
	if len(content) == 0 {
		return nil
	}
	if kitutil.GetJsonType(content) == "string" {
		var text string
		_ = kitutil.Unmarshal(content, &text)
		return []string{text}
	}
	var parts []dto.MediaInput
	if err := kitutil.Unmarshal(content, &parts); err != nil {
		return nil
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if part.Type == "input_text" || part.Type == "output_text" {
			texts = append(texts, part.Text)
		}
	}
	return texts
}

// firstClaudeUserText reads a Claude user turn written as a plain string as well
// as one written as content blocks; the converter turns a string into a text
// part, so it is text the adaptor reads and the walk cannot skip it.
func firstClaudeUserText(request *dto.ClaudeRequest) string {
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		if message.IsStringContent() {
			if text := message.GetStringContent(); text != "" {
				return text
			}
			continue
		}
		blocks, err := message.ParseContent()
		if err != nil {
			continue
		}
		for _, block := range blocks {
			if block.Type == dto.ContentTypeText && block.Text != nil && *block.Text != "" {
				return *block.Text
			}
		}
	}
	return ""
}

func firstGeminiUserText(request *dto.GeminiChatRequest) string {
	for _, content := range request.Contents {
		if content.Role != "user" && content.Role != "" {
			continue
		}
		for _, part := range content.Parts {
			if part.Text != "" {
				return part.Text
			}
		}
	}
	return ""
}
