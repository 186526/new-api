package relay

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
)

// The protocol bridge lets a channel serve an inbound protocol its adaptor has
// no converter for: the request is converted into the channel's native relay
// format, the adaptor's own native converter builds the upstream body, and the
// response writer converts whatever the adaptor wrote back into the inbound
// protocol. It covers only the directions common.LegacyEndpointSupportFor
// leaves false, so every direction an adaptor already serves keeps its existing
// path byte for byte.

// nativeRelayFormatOf is the relay format a channel's adaptor writes.
func nativeRelayFormatOf(channelType int) (types.RelayFormat, bool) {
	return common.NativeRelayFormatFor(channelType)
}

// nativeRelayFormatForRequest refines the table for the two channel types whose
// adaptor dispatches on the upstream model name, so one channel type writes more
// than one format:
//
//   - Vertex AI switches on the model name (relay/channel/vertex/adaptor.go:57).
//   - AWS sends a Nova model to handleNovaRequest, which writes an OpenAI chat
//     body (relay/channel/aws/adaptor.go:159, relay/channel/aws/relay-aws.go:361),
//     while every other model goes through the Claude handlers.
func nativeRelayFormatForRequest(info *relaycommon.RelayInfo) (types.RelayFormat, bool) {
	channelType := info.GetChannelType()
	native, ok := nativeRelayFormatOf(channelType)
	if !ok {
		return "", false
	}
	model := strings.ToLower(strings.TrimSpace(info.UpstreamModelName))
	switch channelType {
	case constant.ChannelTypeVertexAi:
		switch {
		case strings.HasPrefix(model, "claude"):
			return types.RelayFormatClaude, true
		case strings.Contains(model, "llama"), strings.Contains(model, "-maas"):
			return types.RelayFormatOpenAI, true
		default:
			return types.RelayFormatGemini, true
		}
	case constant.ChannelTypeAws:
		// aws.isNovaModel, the check the adaptor itself uses.
		if strings.Contains(model, "nova-") {
			return types.RelayFormatOpenAI, true
		}
		return native, true
	}
	return native, true
}

// legacyAccepts reports whether the channel's adaptor serves the inbound
// protocol through its own converter.
func legacyAccepts(channelType int, inbound types.RelayFormat) bool {
	support := common.LegacyEndpointSupportFor(channelType)
	switch inbound {
	case types.RelayFormatOpenAI:
		return support.Chat
	case types.RelayFormatOpenAIResponses:
		return support.Responses
	case types.RelayFormatClaude:
		return support.Claude
	case types.RelayFormatGemini:
		return support.Gemini
	}
	return false
}

// bridgeTarget reports the native format an inbound protocol has to be bridged
// to, and whether the bridge applies at all. It declines when the switch is
// off, when a pass-through body is on (the client's own bytes reach the
// upstream and nothing here may rewrite them), when the channel has no native
// text format, when the inbound protocol already is that format, and when the
// adaptor serves the direction itself.
func bridgeTarget(info *relaycommon.RelayInfo, inbound types.RelayFormat) (types.RelayFormat, bool) {
	if !model_setting.GetGlobalSettings().ProtocolBridgeEnabled {
		return "", false
	}
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		return "", false
	}
	// Compaction is its own upstream endpoint. Bridging it to chat would send
	// a full conversation instead of compacting the history.
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		return "", false
	}
	native, ok := nativeRelayFormatForRequest(info)
	if !ok || native == inbound {
		return "", false
	}
	if legacyAccepts(info.GetChannelType(), inbound) {
		return "", false
	}
	return native, true
}

// bridgeRequest converts an inbound request DTO into the channel's native
// format and runs the adaptor's native converter on it. A nil result means the
// bridge does not apply, so the caller keeps its own conversion path.
//
// The conversion is not cached, which is safe because no caller builds its body
// twice on a bridged request: only relay/mistral_ledger.go sends a second time,
// and both directions it governs on a Mistral channel (Chat and Messages) are
// served by that adaptor's own converters, so bridgeTarget declines them.
func bridgeRequest(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, inbound types.RelayFormat, request any) (any, *types.NewAPIError) {
	native, ok := bridgeTarget(info, inbound)
	if !ok {
		return nil, nil
	}
	// The response half reads this decision instead of re-evaluating the switch,
	// so a setting that changes mid-request cannot split the two halves.
	info.ProtocolBridgeApplied = inbound
	converted := request
	if inbound != native {
		result, err := service.ConvertRequest(c, info, native, request)
		if err != nil {
			return nil, newConvertRequestFailedError(c, info, err)
		}
		converted = result.Value
	}
	converted = requestStreamUsage(converted, info, native)
	return convertNativeRequest(c, info, adaptor, native, converted)
}

// requestStreamUsage asks the upstream for its usage numbers on a bridged
// stream whose inbound protocol rebuilds its frames from them.
//
// The Gemini bridge answers each frame from the usage it accumulated, and a
// chat upstream reports usage only when include_usage asked for it. The Chat
// lane sets that flag from the client's own stream_options, which a Gemini
// client has no way to send, so without this the bridge would never receive the
// upstream's numbers and could only report its own request estimate.
//
// The flag is set before the adaptor's converter runs, not after it: an adaptor
// whose upstream rejects the member clears stream_options in its own converter,
// and that knowledge has to keep the last word. An upstream that strips it
// sends no usage, and the bridge then reports none rather than inventing one.
func requestStreamUsage(converted any, info *relaycommon.RelayInfo, native types.RelayFormat) any {
	if native != types.RelayFormatOpenAI || !info.BridgeDecodesStreamUsage() {
		return converted
	}
	if !info.IsStream || !info.SupportStreamOptions {
		return converted
	}
	req, ok := asOpenAIChatRequest(converted)
	if !ok || req == nil {
		return converted
	}
	req.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
	return req
}

// convertNativeRequest runs the adaptor's converter for the native format.
func convertNativeRequest(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, native types.RelayFormat, converted any) (any, *types.NewAPIError) {
	var (
		out any
		err error
	)
	switch native {
	case types.RelayFormatOpenAI:
		req, ok := asOpenAIChatRequest(converted)
		if !ok {
			return nil, bridgeRequestTypeError(native, converted)
		}
		out, err = adaptor.ConvertOpenAIRequest(c, info, req)
	case types.RelayFormatClaude:
		req, ok := asClaudeRequest(converted)
		if !ok {
			return nil, bridgeRequestTypeError(native, converted)
		}
		out, err = adaptor.ConvertClaudeRequest(c, info, req)
	case types.RelayFormatGemini:
		req, ok := asGeminiRequest(converted)
		if !ok {
			return nil, bridgeRequestTypeError(native, converted)
		}
		out, err = adaptor.ConvertGeminiRequest(c, info, req)
	case types.RelayFormatOpenAIResponses:
		req, ok := asOpenAIResponsesRequest(converted)
		if !ok {
			return nil, bridgeRequestTypeError(native, converted)
		}
		out, err = adaptor.ConvertOpenAIResponsesRequest(c, info, *req)
	default:
		return nil, bridgeRequestTypeError(native, converted)
	}
	if err != nil {
		return nil, newConvertRequestFailedError(c, info, err)
	}
	return out, nil
}

func bridgeRequestTypeError(native types.RelayFormat, converted any) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("protocol bridge: converter for %s received %T", native, converted),
		types.ErrorCodeConvertRequestFailed,
		http.StatusInternalServerError,
		types.ErrOptionWithSkipRetry(),
	)
}

func asOpenAIChatRequest(value any) (*dto.GeneralOpenAIRequest, bool) {
	switch req := value.(type) {
	case *dto.GeneralOpenAIRequest:
		return req, req != nil
	case dto.GeneralOpenAIRequest:
		return &req, true
	}
	return nil, false
}

func asClaudeRequest(value any) (*dto.ClaudeRequest, bool) {
	switch req := value.(type) {
	case *dto.ClaudeRequest:
		return req, req != nil
	case dto.ClaudeRequest:
		return &req, true
	}
	return nil, false
}

func asGeminiRequest(value any) (*dto.GeminiChatRequest, bool) {
	switch req := value.(type) {
	case *dto.GeminiChatRequest:
		return req, req != nil
	case dto.GeminiChatRequest:
		return &req, true
	}
	return nil, false
}

func asOpenAIResponsesRequest(value any) (*dto.OpenAIResponsesRequest, bool) {
	switch req := value.(type) {
	case *dto.OpenAIResponsesRequest:
		return req, req != nil
	case dto.OpenAIResponsesRequest:
		return &req, true
	}
	return nil, false
}

// nativeRelayMode returns the relay mode and request path that make the
// adaptors and their GetRequestURL pick the native entry.
func nativeRelayMode(native types.RelayFormat, upstreamModel string) (int, string) {
	switch native {
	case types.RelayFormatClaude:
		return relayconstant.RelayModeChatCompletions, "/v1/messages"
	case types.RelayFormatGemini:
		return relayconstant.RelayModeGemini, "/v1beta/models/" + upstreamModel + ":generateContent"
	case types.RelayFormatOpenAIResponses:
		return relayconstant.RelayModeResponses, "/v1/responses"
	default:
		return relayconstant.RelayModeChatCompletions, "/v1/chat/completions"
	}
}

// enterProtocolBridge switches the attempt into the channel's native format and
// wraps the response writer so the answer comes back in the inbound protocol.
// It returns nil when the bridge does not apply, and otherwise the handle the
// handler has to defer and to deliver before it settles quota.
func enterProtocolBridge(c *gin.Context, info *relaycommon.RelayInfo, inbound types.RelayFormat) *protocolBridge {
	native, ok := bridgeTarget(info, inbound)
	if !ok {
		return nil
	}
	bridge := &protocolBridge{
		c:            c,
		info:         info,
		savedApplied: info.ProtocolBridgeApplied,
		savedFormat:  info.RelayFormat,
		savedMode:    info.RelayMode,
		savedPath:    info.RequestURLPath,
		savedFinal:   info.FinalRequestRelayFormat,
		savedWriter:  c.Writer,
	}

	info.RelayFormat = native
	info.RelayMode, info.RequestURLPath = nativeRelayMode(native, info.UpstreamModelName)
	info.FinalRequestRelayFormat = ""

	bridge.writer = newBridgeResponseWriter(c, info, native, inbound, c.Writer)
	c.Writer = bridge.writer
	return bridge
}

// protocolBridge is the handle a bridged attempt holds until its handler is
// done. It has two phases, because the answer has to be delivered before the
// quota is settled while the relay info has to keep the attempt's native shape
// until settlement has read it:
//
//   - Deliver stops the keepalive, flushes and converts the answer, puts the
//     original writer back, and reports an answer the client never received.
//   - Restore puts the five relay-info fields back for the caller.
//
// Restore runs Deliver first, so a handler that only defers Restore still
// reports a refused answer. Both phases are idempotent, and Deliver answers the
// same error on a second call.
type protocolBridge struct {
	writer *bridgeResponseWriter
	c      *gin.Context
	info   *relaycommon.RelayInfo

	savedApplied types.RelayFormat
	savedFormat  types.RelayFormat
	savedMode    int
	savedPath    string
	savedFinal   types.RelayFormat
	savedWriter  gin.ResponseWriter

	deliverOnce sync.Once
	delivery    *types.NewAPIError
	restoreOnce sync.Once
}

// Deliver writes the buffered answer to the client and reports a failure it
// could not deliver. A handler that settles quota itself calls it first, so the
// delivery error exists by the time the reservation is settled.
func (b *protocolBridge) Deliver() *types.NewAPIError {
	b.deliverOnce.Do(func() {
		b.writer.stopKeepalive()
		err := b.writer.finish()
		b.c.Writer = b.savedWriter
		b.delivery = b.writer.deliveryError(err)
	})
	return b.delivery
}

// Restore delivers the answer if Deliver did not run yet, then puts the relay
// info back. It runs from the handler's defer: the settlement has already read
// RelayMode and RequestURLPath by then, so a bridged attempt keeps the native
// shape it was billed with instead of the inbound protocol the client asked
// in.
func (b *protocolBridge) Restore() *types.NewAPIError {
	delivery := b.Deliver()
	b.restoreOnce.Do(func() {
		b.info.RelayFormat = b.savedFormat
		b.info.RelayMode = b.savedMode
		b.info.RequestURLPath = b.savedPath
		b.info.FinalRequestRelayFormat = b.savedFinal
		b.info.ProtocolBridgeApplied = b.savedApplied
	})
	return delivery
}

// deliveryError turns a failed write of the answer into the error the handler
// returns. A client that already left is not a failed request, and neither is a
// write that failed after the frame ending the answer reached it: the request
// settles as delivered, exactly as deliveredFrameFailure and finalFrameFailure
// decide it for the native lanes.
func (w *bridgeResponseWriter) deliveryError(err error) *types.NewAPIError {
	if err == nil {
		return nil
	}
	logger.LogError(w.c, common.LogText("protocol bridge: deliver the %s answer as %s on channel %q: %s", w.native, w.inbound, w.channelName(), err.Error()))
	if w.c.Request != nil && w.c.Request.Context().Err() != nil {
		return nil
	}
	if w.info.StreamStatus.DeliveredTerminal() {
		return nil
	}
	return helper.WriteError(err)
}

// channelName names the channel this attempt relays through, for the log line a
// refused write is reported with. It is empty when the context carries no name,
// which is the case in tests that drive the writer directly.
func (w *bridgeResponseWriter) channelName() string {
	if w.c == nil {
		return ""
	}
	return common.GetContextKeyString(w.c, constant.ContextKeyChannelName)
}

// bridgeResponseWriter buffers what the adaptor writes and converts it to the
// inbound protocol on the way out. It never commits a header before the
// conversion ran, because the adaptor writes the native Content-Length and
// Content-Type, both of which the converted body invalidates.
type bridgeResponseWriter struct {
	gin.ResponseWriter
	c       *gin.Context
	info    *relaycommon.RelayInfo
	native  types.RelayFormat
	inbound types.RelayFormat

	status    int
	statusSet bool
	committed bool
	streaming bool
	buffer    bytes.Buffer
	// pending holds the comment-only frames written before the answer was
	// committed, so a heartbeat reaching the client does not have to commit the
	// status first.
	pending [][]byte

	// mutex guards the buffer, status and pending fields above it, which the
	// keepalive goroutine and the handler's deferred restore both touch.
	mutex sync.Mutex
	// deliveryErr holds the first write or flush failure the writer met while the
	// client was already committed: Flush and AcceptUpstream answer no error to
	// their gin callers, so the failure is kept here and reported by finish.
	deliveryErr error

	streamState *relayconvert.ResponseStreamState
	streamEnded bool

	// nativeConcluded records that the upstream announced the answer was over:
	// a finish_reason on the choice carrying the answer, a Claude stop_reason or
	// message_stop, a Gemini finishReason, or a Responses success terminal. It is
	// the evidence finalizeStream requires before it lets the converter write the
	// inbound terminal, so a bare EOF cannot read as a completed answer.
	nativeConcluded bool
	// answerChoice is the chat choice that carried the answer, the only one
	// whose finish_reason concludes the stream: on a multi-choice request the
	// other choices finish on their own schedule, and the answer is over when
	// the choice whose text the client read reaches its end.
	answerChoice     int
	answerChoiceSeen bool
	// seenChoices holds every choice index the stream has carried, so a
	// delta-less finish_reason can be read as the whole answer's conclusion only
	// when there is a single choice to conclude.
	seenChoices map[int]struct{}
	// finishedChoices holds every choice index that carried a finish_reason, so
	// the conclusion is decided once the stream is over instead of latched while
	// a chunk arrives.
	finishedChoices map[int]struct{}
}

var _ gin.ResponseWriter = (*bridgeResponseWriter)(nil)

func newBridgeResponseWriter(c *gin.Context, info *relaycommon.RelayInfo, native, inbound types.RelayFormat, underlying gin.ResponseWriter) *bridgeResponseWriter {
	return &bridgeResponseWriter{
		ResponseWriter: underlying,
		c:              c,
		info:           info,
		native:         native,
		inbound:        inbound,
		status:         http.StatusOK,
	}
}

// Unwrap lets http.ResponseController reach the connection through the bridge,
// which the keepalive deadline writes depend on.
func (w *bridgeResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// WriteHeader records the status the adaptor chose, or the one the handler sets
// on the way out. statusSet distinguishes it from the 200 seeded in the
// constructor, which is only a placeholder for an attempt that writes a body of
// its own.
func (w *bridgeResponseWriter) WriteHeader(code int) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if code > 0 && !w.committed {
		w.status = code
		w.statusSet = true
	}
}

func (w *bridgeResponseWriter) WriteHeaderNow() {
	// The header is committed at the first flush or at finish, once the target
	// Content-Type and Length are known.
}

func (w *bridgeResponseWriter) Write(p []byte) (int, error) {
	// A write that only lands in the buffer always succeeds, but a write that has
	// to go to the client can fail on a dead connection, and the caller has to
	// see that: IOCopyBytesGracefully and the stream scanner report the error, and
	// an adaptor that swallowed it claimed to have delivered a body it did not.
	// The bytes were accepted into the buffer either way, so the count stays
	// len(p) and the error reports the delivery.
	w.mutex.Lock()
	defer w.mutex.Unlock()
	w.buffer.Write(p)
	if w.streaming || w.isEventStream() {
		w.streaming = true
		if err := w.convertBufferedFrames(false); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

func (w *bridgeResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *bridgeResponseWriter) Status() int {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if w.committed {
		return w.ResponseWriter.Status()
	}
	return w.status
}

func (w *bridgeResponseWriter) Size() int {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	return w.ResponseWriter.Size()
}

func (w *bridgeResponseWriter) Written() bool {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	return w.committed || w.ResponseWriter.Written()
}

// Flush converts every complete frame of a stream and sends it on. A
// non-stream answer stays buffered until finish, because it has to be converted
// as one document.
//
// It does not commit the response before something chose a status. A keepalive
// heartbeat between DoRequest and the first data frame arrives here as a
// comment-only frame; forwarding the flush would make gin commit the seeded 200,
// which is final and discards a failure the handler reports afterwards. The
// heartbeat is held in pending, so a live connection still receives it once the
// answer commits.
func (w *bridgeResponseWriter) Flush() {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if !w.streaming && !w.isEventStream() {
		return
	}
	w.streaming = true
	if err := w.convertBufferedFrames(false); err != nil {
		w.recordDeliveryError(err)
	}
	if !w.committed && !w.statusSet {
		return
	}
	if err := w.flushDelivery(); err != nil {
		w.recordDeliveryError(err)
	}
}

// AcceptUpstream commits the status once the upstream answered 2xx, before the
// keepalive's first heartbeat is written. At that point the attempt can no
// longer fail into a different status, so the seeded 200 is the answer's real
// status and the heartbeats held back may go out. A status the adaptor already
// chose is kept.
func (w *bridgeResponseWriter) AcceptUpstream() {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if w.committed {
		return
	}
	w.statusSet = true
	w.commit(w.status)
	if err := w.flushPending(); err != nil {
		w.recordDeliveryError(err)
	}
	if err := w.flushDelivery(); err != nil {
		w.recordDeliveryError(err)
	}
}

// recordDeliveryError keeps the first failure the connection reported after the
// answer was committed, so a caller that cannot return it still has it reported
// by finish. The caller must hold the mutex.
func (w *bridgeResponseWriter) recordDeliveryError(err error) {
	if err != nil && w.deliveryErr == nil {
		w.deliveryErr = err
	}
}

// stopKeepalive ends the keepalive wrapped around this bridge, if any, so its
// goroutine cannot keep writing through the bridge after the attempt is over.
// The keepalive writer sits above the bridge in the chain, so the walk starts at
// the context's current writer. It runs before finish() takes the bridge mutex,
// because stop() waits for the ping goroutine, which takes that same mutex.
func (w *bridgeResponseWriter) stopKeepalive() {
	if w.c == nil || w.c.Writer == nil {
		return
	}
	var current any = w.c.Writer
	for {
		stopper, ok := current.(interface{ StopKeepalive() })
		if ok {
			stopper.StopKeepalive()
			return
		}
		unwrapper, ok := current.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		current = unwrapper.Unwrap()
	}
}

func (w *bridgeResponseWriter) isEventStream() bool {
	return strings.Contains(strings.ToLower(w.Header().Get("Content-Type")), "text/event-stream")
}

// finish converts whatever is still buffered and commits the answer.
//
// It leaves the writer uncommitted when the attempt wrote nothing of its own:
// an unreachable upstream, a 4xx/5xx the handler returns before DoResponse, a
// conversion failure or a setup-header failure all reach finish with an empty
// buffer and no status the adaptor chose. Committing the seeded 200 there would
// send the client a success and discard the handler's own error status, and the
// committed header would survive into the next retry attempt.
// It returns the first failure any step reported, including one an earlier
// Flush or AcceptUpstream kept because gin's Flush has no error to return: an
// SSE answer whose frames were accepted and whose flush the connection refused
// must not settle as delivered.
func (w *bridgeResponseWriter) finish() error {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if w.committed && w.buffer.Len() == 0 {
		// Nothing is left to convert, but the stream may still owe its terminal:
		// a Claude or Gemini stream that announced its end and carried no [DONE]
		// reaches this branch with the buffer already drained, and the converter
		// has not been finalized yet. finalizeStream decides from the chunks it
		// saw, so a stream that stopped short still writes nothing.
		if w.streaming || w.isEventStream() {
			w.streaming = true
			if err := w.finalizeStream(); err != nil {
				return w.firstFailure(err)
			}
		}
		// A flush an earlier Flush or AcceptUpstream refused is still reported.
		if err := w.flushDelivery(); err != nil {
			return w.firstFailure(err)
		}
		return w.deliveryErr
	}
	if w.buffer.Len() == 0 && !w.statusSet && !w.committed {
		// Nothing of the answer arrived. A heartbeat may still be held; drop it,
		// because the handler's error path writes its own status and body.
		w.pending = nil
		return w.deliveryErr
	}
	if w.status >= 400 || !w.convertible() {
		return w.firstFailure(w.writeRaw())
	}
	if w.streaming || w.isEventStream() {
		w.streaming = true
		if err := w.convertBufferedFrames(true); err != nil {
			return w.firstFailure(err)
		}
		// The frames were accepted; the connection can still refuse the flush
		// that pushes them out, and an SSE answer the client never received must
		// not settle as delivered. An uncommitted stream stays untouched, so a
		// stream that wrote nothing keeps the caller's own error path.
		if w.committed {
			return w.firstFailure(w.flushDelivery())
		}
		return w.deliveryErr
	}
	return w.firstFailure(w.writeConvertedBody())
}

// firstFailure reports a failure an earlier write or flush of this answer left
// behind ahead of the one the final path found, so the first refusal the
// connection gave is the one the handler returns.
func (w *bridgeResponseWriter) firstFailure(err error) error {
	if w.deliveryErr != nil {
		return w.deliveryErr
	}
	return err
}

// convertible reports whether the buffered answer is a text document the bridge
// knows how to read: JSON or an event stream, neither of which the task, audio
// or image paths write here.
func (w *bridgeResponseWriter) convertible() bool {
	contentType := strings.ToLower(w.Header().Get("Content-Type"))
	if contentType == "" {
		return true
	}
	return strings.Contains(contentType, "application/json") ||
		strings.Contains(contentType, "text/event-stream")
}

func (w *bridgeResponseWriter) commit(status int) {
	if w.committed {
		return
	}
	w.committed = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *bridgeResponseWriter) writeRaw() error {
	if w.buffer.Len() == 0 && !w.committed && !w.statusSet {
		return nil
	}
	w.commit(w.status)
	if err := w.flushPending(); err != nil {
		return w.recordFinalFailure(err)
	}
	if w.buffer.Len() > 0 {
		if _, err := w.buffer.WriteTo(w.ResponseWriter); err != nil {
			return w.recordFinalFailure(err)
		}
	}
	return w.recordFinalFailure(w.flushDelivery())
}

func (w *bridgeResponseWriter) writeConvertedBody() error {
	raw := w.buffer.Bytes()
	w.buffer.Reset()
	converted, ok := w.convertDocument(raw)
	if !ok {
		logger.LogDebug(w.c, "protocol bridge: left %s body unconverted", w.native)
		w.Header().Del("Content-Length")
		w.commit(w.status)
		if err := w.flushPending(); err != nil {
			return w.recordFinalFailure(err)
		}
		if _, err := w.ResponseWriter.Write(raw); err != nil {
			return w.recordFinalFailure(err)
		}
		return w.recordFinalFailure(w.flushDelivery())
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(converted)))
	w.commit(w.status)
	if err := w.flushPending(); err != nil {
		return w.recordFinalFailure(err)
	}
	if _, err := w.ResponseWriter.Write(converted); err != nil {
		return w.recordFinalFailure(err)
	}
	return w.recordFinalFailure(w.flushDelivery())
}

// recordFinalFailure keeps a failure the terminal path found, so the first
// failure of the answer survives into finish, and returns what the caller
// should report. The caller must hold the mutex.
func (w *bridgeResponseWriter) recordFinalFailure(err error) error {
	w.recordDeliveryError(err)
	return err
}

// flushDelivery pushes the committed answer out and reports a write failure the
// connection recorded. It mirrors helper.FlushWriter, but reads the chain below
// this writer rather than c.Writer: the bridge holds its own mutex here, and
// flushing c.Writer would re-enter Flush on a writer that is not committed yet.
func (w *bridgeResponseWriter) flushDelivery() error {
	flusher, ok := w.ResponseWriter.(http.Flusher)
	if !ok {
		return nil
	}
	flusher.Flush()
	var current http.ResponseWriter = w.ResponseWriter
	for {
		if stored, ok := current.(interface{ FlushError() error }); ok {
			if err := stored.FlushError(); err != nil {
				return err
			}
		}
		unwrapper, ok := current.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		next := unwrapper.Unwrap()
		if next == nil || next == current {
			return nil
		}
		current = next
	}
}

// convertDocument reads a native document and returns it in the inbound
// protocol. The bool is false when the document does not read as the native
// format, which leaves the caller to forward the bytes as they are.
func (w *bridgeResponseWriter) convertDocument(raw []byte) ([]byte, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, false
	}
	nativeResponse, ok := decodeNativeResponse(w.native, raw)
	if !ok {
		return nil, false
	}
	result, err := service.ConvertResponse(w.c, w.info, w.inbound, nativeResponse)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: convert %s response to %s: %s", w.native, w.inbound, err.Error()))
		return nil, false
	}
	converted, err := common.Marshal(result.Value)
	if err != nil {
		return nil, false
	}
	return converted, true
}

func decodeNativeResponse(native types.RelayFormat, raw []byte) (any, bool) {
	switch native {
	case types.RelayFormatOpenAI:
		var response dto.OpenAITextResponse
		if err := common.Unmarshal(raw, &response); err != nil {
			return nil, false
		}
		return &response, true
	case types.RelayFormatClaude:
		var response dto.ClaudeResponse
		if err := common.Unmarshal(raw, &response); err != nil {
			return nil, false
		}
		return &response, true
	case types.RelayFormatGemini:
		var response dto.GeminiChatResponse
		if err := common.Unmarshal(raw, &response); err != nil {
			return nil, false
		}
		return &response, true
	case types.RelayFormatOpenAIResponses:
		var response dto.OpenAIResponsesResponse
		if err := common.Unmarshal(raw, &response); err != nil {
			return nil, false
		}
		return &response, true
	}
	return nil, false
}

// convertBufferedFrames splits the buffer into SSE frames and converts each
// one. Complete frames are those ending in a blank line; the trailing partial
// frame is converted too when the stream is over. It returns the first error the
// underlying writer reported, so a dead client reaches the caller instead of
// being reported as a delivered answer.
func (w *bridgeResponseWriter) convertBufferedFrames(final bool) error {
	var writeErr error
	for {
		frame, rest, ok := cutSSEFrame(w.buffer.Bytes())
		if !ok {
			break
		}
		w.buffer.Next(len(w.buffer.Bytes()) - len(rest))
		if err := w.convertFrame(frame); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if !final {
		return writeErr
	}
	if trailing := w.buffer.Bytes(); len(bytes.TrimSpace(trailing)) > 0 {
		w.buffer.Reset()
		if err := w.convertFrame(trailing); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if err := w.finalizeStream(); err != nil && writeErr == nil {
		writeErr = err
	}
	return writeErr
}

func cutSSEFrame(raw []byte) (frame, rest []byte, ok bool) {
	index := bytes.Index(raw, []byte("\n\n"))
	if index < 0 {
		return nil, raw, false
	}
	return raw[:index], raw[index+2:], true
}

// convertFrame converts one whole SSE frame. Every payload is decoded before
// anything is written, so a frame the native decoder cannot read goes out raw
// exactly once instead of after a converted prefix of that same frame.
//
// A frame that arrives after the bridge wrote the frame ending the stream is
// dropped unseen. finalizeStream runs at the [DONE] marker, at the last frame,
// and at the upstream's own failure terminal; each of those writes the client's
// last frame, so anything the upstream sends afterwards would describe an answer
// the client was already told had ended.
func (w *bridgeResponseWriter) convertFrame(frame []byte) error {
	if w.streamEnded {
		return nil
	}
	payloads := sseDataPayloads(frame)
	if len(payloads) == 0 {
		// A comment, a keepalive ping or an event line with no data: forwarded
		// as it was written, because it carries nothing to convert.
		return w.writeRawFrame(frame)
	}
	chunks := make([]any, len(payloads))
	for index, payload := range payloads {
		if payload == "[DONE]" {
			continue
		}
		chunk, ok := decodeNativeStreamChunk(w.native, payload)
		if !ok {
			return w.writeRawFrame(frame)
		}
		w.dropRepairFinishReason(chunk)
		chunks[index] = chunk
	}
	var writeErr error
	for index, payload := range payloads {
		if payload == "[DONE]" {
			// [DONE] is the stream's last marker: everything after it in the
			// same frame describes an answer the client was just told had ended.
			if err := w.finalizeStream(); err != nil && writeErr == nil {
				writeErr = err
			}
			return writeErr
		}
		chunk := chunks[index]
		if w.observeNativeChunk(chunk) {
			// The native stream ended on its own failure or cancellation
			// terminal. The converter produces no usable chunk for it, and it is
			// not a conclusion to carry in any case: the answer did not finish.
			// finalizeStream closes the client's stream here, and the rest of
			// this frame is dropped with the terminal for the same reason a
			// later frame is.
			if err := w.finalizeStream(); err != nil && writeErr == nil {
				writeErr = err
			}
			return writeErr
		}
		if err := w.convertStreamChunk(chunk); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	return writeErr
}

func sseDataPayloads(frame []byte) []string {
	var payloads []string
	for _, line := range strings.Split(string(frame), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		if payload == "" {
			continue
		}
		payloads = append(payloads, payload)
	}
	return payloads
}

// convertStreamChunk converts one decoded native chunk and writes the results.
func (w *bridgeResponseWriter) convertStreamChunk(chunk any) error {
	if w.streamState == nil {
		state, err := relayconvert.NewResponseStreamState(w.native, w.inbound, relayconvert.ResponseStreamOptions{
			ID:      helper.GetResponseID(w.c),
			Model:   w.info.UpstreamModelName,
			Created: common.GetTimestamp(),
		})
		if err != nil {
			logger.LogError(w.c, common.LogText("protocol bridge: open %s to %s stream: %s", w.native, w.inbound, err.Error()))
			return err
		}
		w.streamState = state
	}
	results, err := service.ConvertStreamResponseChunk(w.c, w.info, w.streamState, chunk)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: convert %s chunk to %s: %s", w.native, w.inbound, err.Error()))
		return err
	}
	var writeErr error
	for _, result := range results {
		if err := w.writeStreamValue(result.Value); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	return writeErr
}

func decodeNativeStreamChunk(native types.RelayFormat, payload string) (any, bool) {
	switch native {
	case types.RelayFormatOpenAI:
		var chunk dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(payload, &chunk); err != nil {
			return nil, false
		}
		return &chunk, true
	case types.RelayFormatClaude:
		var chunk dto.ClaudeResponse
		if err := common.UnmarshalJsonStr(payload, &chunk); err != nil {
			return nil, false
		}
		return &chunk, true
	case types.RelayFormatGemini:
		var chunk dto.GeminiChatResponse
		if err := common.UnmarshalJsonStr(payload, &chunk); err != nil {
			return nil, false
		}
		return &chunk, true
	case types.RelayFormatOpenAIResponses:
		var chunk dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(payload, &chunk); err != nil {
			return nil, false
		}
		return &chunk, true
	}
	return nil, false
}

// finalizeStream closes the converted stream once, and only when the upstream
// announced the answer was over. The converter's terminal event is a statement
// about the upstream's answer, so writing it for a stream that merely stopped
// arriving told the client the answer completed when the upstream never said
// so. A stream cut short instead gets the inbound protocol's failure frame, or
// nothing at all when the client is already gone.
//
// Two facts answer whether the upstream concluded. The chat lane decides from
// the per-choice evidence the chunks left, because a finish_reason can only be
// read once no more chunks can arrive. Every other native format states its end
// once, so its conclusion was recorded as the chunk arrived.
func (w *bridgeResponseWriter) finalizeStream() error {
	if w.streamEnded {
		return nil
	}
	w.streamEnded = true
	if w.streamState == nil {
		// Nothing was converted, so there is no stream to close and no terminal
		// to withhold: a bare [DONE] would announce an answer that never started.
		return nil
	}
	if !w.nativeStreamConcluded() {
		return w.failTruncatedStream()
	}
	results, err := service.FinalizeStreamResponse(w.c, w.info, w.streamState)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: finalize %s to %s stream: %s", w.native, w.inbound, err.Error()))
		return w.failTruncatedStream()
	}
	var writeErr error
	for _, result := range results {
		if err := w.writeStreamValue(result.Value); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if writeErr != nil {
		return writeErr
	}
	if w.inbound == types.RelayFormatOpenAIResponses {
		w.recordTerminalOutcome(results)
	}
	if w.inbound == types.RelayFormatOpenAI {
		if err := w.writeRawFrame([]byte("data: [DONE]")); err != nil {
			return err
		}
	}
	return nil
}

// observeNativeChunk records what a decoded native chunk says about the end of
// the answer, and reports whether the chunk ends it as a failure. The chat lane
// is read per choice, because a multi-choice request finishes each choice on its
// own and only the choice carrying the answer decides this bridge's stream.
// Every other native format states the end once for the whole stream.
//
// A Responses stream states its end twice over: the success terminals
// (response.completed, response.done, response.incomplete) say the answer
// finished, while response.failed, response.error, response.cancelled and
// response.canceled say it did not. Only the first kind is a conclusion the
// converter can carry; the second is answered with the inbound protocol's
// failure frame instead, which is why it is reported rather than recorded.
func (w *bridgeResponseWriter) observeNativeChunk(chunk any) (failed bool) {
	switch typed := chunk.(type) {
	case *dto.ChatCompletionsStreamResponse:
		w.observeChatChunk(typed)
	case *dto.ClaudeResponse:
		if typed.Type == "message_stop" || strings.TrimSpace(typed.StopReason) != "" {
			w.nativeConcluded = true
		} else if typed.Delta != nil && typed.Delta.StopReason != nil && strings.TrimSpace(*typed.Delta.StopReason) != "" {
			w.nativeConcluded = true
		}
	case *dto.GeminiChatResponse:
		for _, candidate := range typed.Candidates {
			if candidate.FinishReason == nil {
				continue
			}
			reason := strings.TrimSpace(*candidate.FinishReason)
			if reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
				w.nativeConcluded = true
			}
		}
	case *dto.ResponsesStreamResponse:
		switch {
		case isResponsesSuccessTerminal(typed.Type):
			w.nativeConcluded = true
		case isResponsesFailureTerminal(typed.Type):
			return true
		}
	}
	return false
}

// isResponsesSuccessTerminal reports whether a Responses terminal says the
// answer finished. response.incomplete belongs here: the upstream stopped the
// answer short on purpose and said why, which the converter carries as the
// incomplete terminal.
func isResponsesSuccessTerminal(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.incomplete":
		return true
	}
	return false
}

// isResponsesFailureTerminal reports whether a Responses terminal reports an
// answer that did not finish. The converters reject response.failed and
// response.error instead of producing a chunk, and a rejected frame surfaces as
// a failed write, so the bridge drops these events and tells the client through
// the inbound protocol's failure frame.
func isResponsesFailureTerminal(eventType string) bool {
	switch eventType {
	case "response.failed", "response.error", "response.cancelled", "response.canceled":
		return true
	}
	return false
}

// observeChatChunk records the per-choice evidence the chat lane concludes
// from. It never latches a conclusion while the chunk arrives: a finish_reason
// on a choice the client never read says nothing about the answer, and on a
// multi-choice request the choices finish on their own schedules, so latching
// there announced a completed answer that was still to come, or that never
// came. finalizeStream reads the evidence instead, once no more chunks can
// arrive. A chunk may carry both a delta and a finish_reason, so the answer is
// recognised before its own finish_reason is recorded.
func (w *bridgeResponseWriter) observeChatChunk(chunk *dto.ChatCompletionsStreamResponse) {
	for _, choice := range chunk.Choices {
		if w.seenChoices == nil {
			w.seenChoices = make(map[int]struct{}, 1)
		}
		w.seenChoices[choice.Index] = struct{}{}
		if !w.answerChoiceSeen && chatChoiceCarriesAnswer(choice) {
			w.answerChoice = choice.Index
			w.answerChoiceSeen = true
		}
	}
	for _, choice := range chunk.Choices {
		if choice.FinishReason == nil || strings.TrimSpace(*choice.FinishReason) == "" {
			continue
		}
		if w.finishedChoices == nil {
			w.finishedChoices = make(map[int]struct{}, 1)
		}
		w.finishedChoices[choice.Index] = struct{}{}
	}
}

// chatConcluded reports whether the chat chunks recorded the end of the answer:
// the choice that carried the answer finished, or no choice ever carried one and
// the stream had a single choice to conclude. A stream that carried several
// choices without an answer never names the choice the client read, so it is not
// concluded.
func (w *bridgeResponseWriter) chatConcluded() bool {
	if w.answerChoiceSeen {
		_, finished := w.finishedChoices[w.answerChoice]
		return finished
	}
	if len(w.seenChoices) != 1 {
		return false
	}
	for index := range w.seenChoices {
		_, finished := w.finishedChoices[index]
		return finished
	}
	return false
}

// dropRepairFinishReason erases the finish_reason of a chunk the adaptor wrote
// in place of a terminal the upstream never sent. The reason is the relay's,
// not the upstream's, so the converter must not turn it into the inbound
// protocol's conclusion — a response.output_text.done, a message_stop or a
// Gemini finishReason would all tell the client the answer finished before the
// bridge writes the failure frame. The chunk's delta is untouched, so content
// the upstream did send is still converted.
func (w *bridgeResponseWriter) dropRepairFinishReason(chunk any) {
	if !w.repairFramePending() {
		return
	}
	typed, ok := chunk.(*dto.ChatCompletionsStreamResponse)
	if !ok {
		return
	}
	for index := range typed.Choices {
		typed.Choices[index].FinishReason = nil
	}
}

func (w *bridgeResponseWriter) repairFramePending() bool {
	return w.info != nil && w.info.StreamStatus != nil && w.info.StreamStatus.RepairFramePending()
}

func chatChoiceCarriesAnswer(choice dto.ChatCompletionsStreamResponseChoice) bool {
	return choice.Delta.GetContentString() != "" ||
		choice.Delta.GetReasoningContent() != "" ||
		len(choice.Delta.ToolCalls) > 0
}

// nativeStreamConcluded reports whether the upstream announced the end of the
// answer. A stream the channel's own handler repaired with a finish_reason
// chunk is not one: the repair says the relay ended the stream, not that the
// upstream did, so the frame must not be read as a conclusion.
//
// The format check here is coupled to decodeNativeStreamChunk, which decodes
// only RelayFormatOpenAI into a chat chunk: observeChatChunk records the
// per-choice evidence this branch reads, and every other native format reaches
// its own case in observeNativeChunk instead. A decoder that produced chat
// chunks for another format would record evidence no predicate here reads, so
// that switch and this one have to change together.
func (w *bridgeResponseWriter) nativeStreamConcluded() bool {
	if w.native == types.RelayFormatOpenAI {
		return w.chatConcluded() && !w.repairedUpstream()
	}
	return w.nativeConcluded && !w.repairedUpstream()
}

// repairedUpstream reports whether the native handler wrote a terminal frame of
// its own in place of one the upstream never sent. RelayInfo.StreamStatus is
// shared with the adaptor, which is the only writer of that record.
func (w *bridgeResponseWriter) repairedUpstream() bool {
	return w.info != nil && w.info.StreamStatus != nil && w.info.StreamStatus.RepairFrameDelivered()
}

// bridgeTruncatedStreamMessage is what the client reads in place of the
// terminal event the upstream never sent.
const bridgeTruncatedStreamMessage = "upstream stream ended without announcing a conclusion"

// failTruncatedStream answers a stream that stopped before its upstream
// announced the end. A client that left, a connection that already refused a
// write, and an answer already delivered all get nothing: a frame cannot reach
// any of them, and the existing outcome is the right one. Everyone else gets
// the failure frame their protocol defines, and the stream is recorded as a
// local failure with no protocol terminal.
func (w *bridgeResponseWriter) failTruncatedStream() error {
	logger.LogError(w.c, common.LogText("protocol bridge: %s to %s stream ended without a conclusion", w.native, w.inbound))
	if w.clientLeft() || w.writeFailed() || w.deliveredTerminal() {
		return nil
	}
	status := w.streamStatus()
	switch w.inbound {
	case types.RelayFormatOpenAIResponses:
		// The one frame the Responses protocol defines for a stream that failed
		// after its first byte, the same one controller/relay.go writes. The
		// converter's own Fail would also close the text and the item, which
		// claims the answer finished; this stream's answer was cut short.
		if err := w.writeEventJSON("response.failed", gin.H{
			"type": "response.failed",
			"response": gin.H{
				"status": "failed",
				"error":  gin.H{"code": "server_error", "message": bridgeTruncatedStreamMessage},
			},
		}); err != nil {
			return err
		}
		status.MarkLocalFailure(string(types.ErrorCodeBadResponseBody), "server_error", http.StatusInternalServerError)
	case types.RelayFormatClaude:
		if err := w.writeEventJSON("error", dto.ClaudeResponse{
			Type:  "error",
			Error: types.ClaudeError{Type: "api_error", Message: bridgeTruncatedStreamMessage},
		}); err != nil {
			return err
		}
		status.MarkLocalFailure(string(types.ErrorCodeBadResponseBody), "api_error", http.StatusInternalServerError)
	case types.RelayFormatGemini:
		// Gemini's stream has no failure frame: a candidate carries an error
		// object instead of content, and a client that already read candidates
		// cannot be told the answer stopped. The stream is recorded as a local
		// failure and the terminal is withheld.
		status.MarkLocalFailure(string(types.ErrorCodeBadResponseBody), "api_error", http.StatusInternalServerError)
	case types.RelayFormatOpenAI:
		if err := w.writeDataJSON(gin.H{"error": gin.H{"message": bridgeTruncatedStreamMessage, "type": "server_error"}}); err != nil {
			return err
		}
		status.MarkLocalFailure(string(types.ErrorCodeBadResponseBody), "server_error", http.StatusInternalServerError)
	}
	return nil
}

// recordTerminalOutcome marks the stream completed or incomplete from the
// terminal event the converter wrote, and records that the client read it. The
// converter's own status is not read: this writer wrote the frames, so it is
// the one that knows they reached the client.
func (w *bridgeResponseWriter) recordTerminalOutcome(results []relayconvert.ResponseResult) {
	status := w.streamStatus()
	for _, result := range results {
		eventType := ""
		var response *dto.OpenAIResponsesResponse
		switch event := result.Value.(type) {
		case relayconvert.ChatToResponsesStreamEvent:
			eventType = event.Type
			response = event.Payload.Response
		case *relayconvert.ChatToResponsesStreamEvent:
			eventType = event.Type
			response = event.Payload.Response
		case *dto.ResponsesStreamResponse:
			eventType = event.Type
			response = event.Response
		}
		switch eventType {
		case "response.completed":
			status.MarkCompleted()
		case "response.incomplete":
			status.MarkIncomplete(incompleteReasonOf(response))
		default:
			continue
		}
		status.MarkDownstreamTerminalFlushed()
		return
	}
}

// incompleteReasonOf is the reason the converter recorded on the incomplete
// terminal, so the stream settles with the reason the upstream gave.
func incompleteReasonOf(response *dto.OpenAIResponsesResponse) string {
	if response == nil || response.IncompleteDetails == nil {
		return ""
	}
	return response.IncompleteDetails.Reason
}

func (w *bridgeResponseWriter) streamStatus() *relaycommon.StreamStatus {
	if w.info == nil {
		return nil
	}
	return w.info.StreamStatus
}

func (w *bridgeResponseWriter) clientLeft() bool {
	return w.c != nil && w.c.Request != nil && w.c.Request.Context().Err() != nil
}

func (w *bridgeResponseWriter) writeFailed() bool {
	if w.deliveryErr != nil {
		return true
	}
	status := w.streamStatus()
	return status != nil && status.Observation().CancelSource == relaycommon.StreamCancelSourceWriteError
}

func (w *bridgeResponseWriter) deliveredTerminal() bool {
	status := w.streamStatus()
	return status != nil && status.DeliveredTerminal()
}

func (w *bridgeResponseWriter) writeStreamValue(value any) error {
	switch chunk := value.(type) {
	case nil:
		return nil
	case *dto.ChatCompletionsStreamResponse:
		return w.writeDataJSON(chunk)
	case dto.ChatCompletionsStreamResponse:
		return w.writeDataJSON(&chunk)
	case *dto.ClaudeResponse:
		return w.writeEventJSON(chunk.Type, chunk)
	case dto.ClaudeResponse:
		return w.writeEventJSON(chunk.Type, &chunk)
	case *dto.GeminiChatResponse:
		return w.writeDataJSON(chunk)
	case dto.GeminiChatResponse:
		return w.writeDataJSON(&chunk)
	case *dto.ResponsesStreamResponse:
		return w.writeEventJSON(chunk.Type, chunk)
	case dto.ResponsesStreamResponse:
		return w.writeEventJSON(chunk.Type, &chunk)
	case relayconvert.ChatToResponsesStreamEvent:
		return w.writeEventJSON(chunk.Type, chunk.Payload)
	case *relayconvert.ChatToResponsesStreamEvent:
		return w.writeEventJSON(chunk.Type, chunk.Payload)
	default:
		logger.LogDebug(w.c, "protocol bridge: unsupported converted chunk %T", value)
		return nil
	}
}

func (w *bridgeResponseWriter) writeDataJSON(value any) error {
	encoded, err := common.Marshal(value)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: marshal stream chunk: %s", err.Error()))
		return nil
	}
	return w.writeFrame("data: " + string(encoded))
}

func (w *bridgeResponseWriter) writeEventJSON(eventType string, value any) error {
	encoded, err := common.Marshal(value)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: marshal stream chunk: %s", err.Error()))
		return nil
	}
	return w.writeFrame("event: " + eventType + "\ndata: " + string(encoded))
}

func (w *bridgeResponseWriter) writeFrame(payload string) error {
	return w.writeRawFrame([]byte(payload))
}

// writeRawFrame commits the stream header on the first frame and writes one SSE
// frame, so a keepalive writer installed underneath is stopped by the first
// real write exactly as it is on the native paths.
//
// A comment-only frame (the keepalive heartbeat) is held back until something
// commits the answer: writing it now would commit the seeded 200 before the
// handler can report a failure, which is what let a heartbeat followed by a
// preprint error reach the client as a success.
func (w *bridgeResponseWriter) writeRawFrame(frame []byte) error {
	if !w.committed && !w.statusSet && len(sseDataPayloads(frame)) == 0 {
		w.pending = append(w.pending, append([]byte(nil), frame...))
		return nil
	}
	w.commit(w.status)
	if err := w.flushPending(); err != nil {
		return err
	}
	return w.writeSSEFrame(frame)
}

// flushPending writes the comment-only frames held back before the answer was
// committed.
func (w *bridgeResponseWriter) flushPending() error {
	pending := w.pending
	w.pending = nil
	for _, frame := range pending {
		if err := w.writeSSEFrame(frame); err != nil {
			return err
		}
	}
	return nil
}

// writeSSEFrame writes one frame and its blank-line terminator.
func (w *bridgeResponseWriter) writeSSEFrame(frame []byte) error {
	if len(frame) == 0 {
		return nil
	}
	if _, err := w.ResponseWriter.Write(frame); err != nil {
		return err
	}
	_, err := w.ResponseWriter.Write([]byte("\n\n"))
	return err
}
