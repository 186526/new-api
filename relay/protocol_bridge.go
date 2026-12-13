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
	return convertNativeRequest(c, info, adaptor, native, converted)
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
		// Nothing is left to convert, so no terminal frame may be written here:
		// an upstream that stopped short must not read as a completed answer. A
		// flush an earlier Flush or AcceptUpstream refused is still reported.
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
func (w *bridgeResponseWriter) convertFrame(frame []byte) error {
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
		chunks[index] = chunk
	}
	var writeErr error
	for index, payload := range payloads {
		if payload == "[DONE]" {
			if err := w.finalizeStream(); err != nil && writeErr == nil {
				writeErr = err
			}
			continue
		}
		if err := w.convertStreamChunk(chunks[index]); err != nil && writeErr == nil {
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

// finalizeStream closes the converted stream once. The converter supplies the
// terminal event the target protocol needs, and the OpenAI protocol also gets
// its [DONE] marker.
func (w *bridgeResponseWriter) finalizeStream() error {
	if w.streamEnded {
		return nil
	}
	w.streamEnded = true
	var writeErr error
	if w.streamState != nil {
		results, err := service.FinalizeStreamResponse(w.c, w.info, w.streamState)
		if err != nil {
			logger.LogError(w.c, common.LogText("protocol bridge: finalize %s to %s stream: %s", w.native, w.inbound, err.Error()))
		}
		for _, result := range results {
			if err := w.writeStreamValue(result.Value); err != nil && writeErr == nil {
				writeErr = err
			}
		}
	}
	if w.inbound == types.RelayFormatOpenAI {
		if err := w.writeRawFrame([]byte("data: [DONE]")); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	return writeErr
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
