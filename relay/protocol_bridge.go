package relay

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"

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

// nativeRelayFormatForRequest refines the table for Vertex AI, whose adaptor
// dispatches on the upstream model name (relay/channel/vertex/adaptor.go:57),
// so one channel type writes three different formats.
func nativeRelayFormatForRequest(info *relaycommon.RelayInfo) (types.RelayFormat, bool) {
	channelType := info.GetChannelType()
	native, ok := nativeRelayFormatOf(channelType)
	if !ok {
		return "", false
	}
	if channelType != constant.ChannelTypeVertexAi {
		return native, true
	}
	model := strings.ToLower(strings.TrimSpace(info.UpstreamModelName))
	switch {
	case strings.HasPrefix(model, "claude"):
		return types.RelayFormatClaude, true
	case strings.Contains(model, "llama"), strings.Contains(model, "-maas"):
		return types.RelayFormatOpenAI, true
	default:
		return types.RelayFormatGemini, true
	}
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
// It returns nil when the bridge does not apply, and otherwise a function the
// handler must defer: it flushes the buffered answer and restores the relay
// info and the original writer.
func enterProtocolBridge(c *gin.Context, info *relaycommon.RelayInfo, inbound types.RelayFormat) func() {
	native, ok := bridgeTarget(info, inbound)
	if !ok {
		return nil
	}
	savedFormat := info.RelayFormat
	savedMode := info.RelayMode
	savedPath := info.RequestURLPath
	savedFinal := info.FinalRequestRelayFormat
	savedWriter := c.Writer

	info.RelayFormat = native
	info.RelayMode, info.RequestURLPath = nativeRelayMode(native, info.UpstreamModelName)
	info.FinalRequestRelayFormat = ""

	writer := newBridgeResponseWriter(c, info, native, inbound, savedWriter)
	c.Writer = writer
	return func() {
		writer.finish()
		c.Writer = savedWriter
		info.RelayFormat = savedFormat
		info.RelayMode = savedMode
		info.RequestURLPath = savedPath
		info.FinalRequestRelayFormat = savedFinal
	}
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
	committed bool
	streaming bool
	buffer    bytes.Buffer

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

func (w *bridgeResponseWriter) WriteHeader(code int) {
	if code > 0 && !w.committed {
		w.status = code
	}
}

func (w *bridgeResponseWriter) WriteHeaderNow() {
	// The header is committed at the first flush or at finish, once the target
	// Content-Type and Length are known.
}

func (w *bridgeResponseWriter) Write(p []byte) (int, error) {
	w.buffer.Write(p)
	return len(p), nil
}

func (w *bridgeResponseWriter) WriteString(s string) (int, error) {
	w.buffer.WriteString(s)
	return len(s), nil
}

func (w *bridgeResponseWriter) Status() int {
	if w.committed {
		return w.ResponseWriter.Status()
	}
	return w.status
}

func (w *bridgeResponseWriter) Size() int {
	return w.ResponseWriter.Size()
}

func (w *bridgeResponseWriter) Written() bool {
	return w.committed || w.ResponseWriter.Written()
}

// Flush converts every complete frame of a stream and sends it on. A
// non-stream answer stays buffered until finish, because it has to be converted
// as one document.
func (w *bridgeResponseWriter) Flush() {
	if !w.streaming && !w.isEventStream() {
		return
	}
	w.streaming = true
	w.convertBufferedFrames(false)
	w.ResponseWriter.Flush()
}

func (w *bridgeResponseWriter) isEventStream() bool {
	return strings.Contains(strings.ToLower(w.Header().Get("Content-Type")), "text/event-stream")
}

// finish converts whatever is still buffered and commits the answer.
func (w *bridgeResponseWriter) finish() {
	if w.committed && w.buffer.Len() == 0 {
		return
	}
	if w.status >= 400 || !w.convertible() {
		w.writeRaw()
		return
	}
	if w.streaming || w.isEventStream() {
		w.streaming = true
		w.convertBufferedFrames(true)
		return
	}
	w.writeConvertedBody()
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

func (w *bridgeResponseWriter) writeRaw() {
	if w.buffer.Len() == 0 && !w.committed {
		return
	}
	w.commit(w.status)
	if w.buffer.Len() > 0 {
		_, _ = w.buffer.WriteTo(w.ResponseWriter)
	}
	w.ResponseWriter.Flush()
}

func (w *bridgeResponseWriter) writeConvertedBody() {
	raw := w.buffer.Bytes()
	w.buffer.Reset()
	converted, ok := w.convertDocument(raw)
	if !ok {
		logger.LogDebug(w.c, "protocol bridge: left %s body unconverted", w.native)
		w.Header().Del("Content-Length")
		w.commit(w.status)
		_, _ = w.ResponseWriter.Write(raw)
		w.ResponseWriter.Flush()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(converted)))
	w.commit(w.status)
	_, _ = w.ResponseWriter.Write(converted)
	w.ResponseWriter.Flush()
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
// frame is converted too when the stream is over.
func (w *bridgeResponseWriter) convertBufferedFrames(final bool) {
	for {
		frame, rest, ok := cutSSEFrame(w.buffer.Bytes())
		if !ok {
			break
		}
		w.buffer.Next(len(w.buffer.Bytes()) - len(rest))
		w.convertFrame(frame)
	}
	if !final {
		return
	}
	if trailing := w.buffer.Bytes(); len(bytes.TrimSpace(trailing)) > 0 {
		w.buffer.Reset()
		w.convertFrame(trailing)
	}
	w.finalizeStream()
}

func cutSSEFrame(raw []byte) (frame, rest []byte, ok bool) {
	index := bytes.Index(raw, []byte("\n\n"))
	if index < 0 {
		return nil, raw, false
	}
	return raw[:index], raw[index+2:], true
}

func (w *bridgeResponseWriter) convertFrame(frame []byte) {
	payloads := sseDataPayloads(frame)
	if len(payloads) == 0 {
		// A comment, a keepalive ping or an event line with no data: forwarded
		// as it was written, because it carries nothing to convert.
		w.writeRawFrame(frame)
		return
	}
	for _, payload := range payloads {
		if payload == "[DONE]" {
			w.finalizeStream()
			continue
		}
		if !w.convertStreamPayload(payload) {
			w.writeRawFrame(frame)
			return
		}
	}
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

// convertStreamPayload converts one native chunk and writes the results. A
// false result means the chunk could not be read as the native format.
func (w *bridgeResponseWriter) convertStreamPayload(payload string) bool {
	chunk, ok := decodeNativeStreamChunk(w.native, payload)
	if !ok {
		return false
	}
	if w.streamState == nil {
		state, err := relayconvert.NewResponseStreamState(w.native, w.inbound, relayconvert.ResponseStreamOptions{
			ID:      helper.GetResponseID(w.c),
			Model:   w.info.UpstreamModelName,
			Created: common.GetTimestamp(),
		})
		if err != nil {
			logger.LogError(w.c, common.LogText("protocol bridge: open %s to %s stream: %s", w.native, w.inbound, err.Error()))
			return false
		}
		w.streamState = state
	}
	results, err := service.ConvertStreamResponseChunk(w.c, w.info, w.streamState, chunk)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: convert %s chunk to %s: %s", w.native, w.inbound, err.Error()))
		return false
	}
	for _, result := range results {
		w.writeStreamValue(result.Value)
	}
	return true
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
func (w *bridgeResponseWriter) finalizeStream() {
	if w.streamEnded {
		return
	}
	w.streamEnded = true
	if w.streamState != nil {
		results, err := service.FinalizeStreamResponse(w.c, w.info, w.streamState)
		if err != nil {
			logger.LogError(w.c, common.LogText("protocol bridge: finalize %s to %s stream: %s", w.native, w.inbound, err.Error()))
		}
		for _, result := range results {
			w.writeStreamValue(result.Value)
		}
	}
	if w.inbound == types.RelayFormatOpenAI {
		w.writeRawFrame([]byte("data: [DONE]"))
	}
}

func (w *bridgeResponseWriter) writeStreamValue(value any) {
	switch chunk := value.(type) {
	case nil:
		return
	case *dto.ChatCompletionsStreamResponse:
		w.writeDataJSON(chunk)
	case dto.ChatCompletionsStreamResponse:
		w.writeDataJSON(&chunk)
	case *dto.ClaudeResponse:
		w.writeEventJSON(chunk.Type, chunk)
	case dto.ClaudeResponse:
		w.writeEventJSON(chunk.Type, &chunk)
	case *dto.GeminiChatResponse:
		w.writeDataJSON(chunk)
	case dto.GeminiChatResponse:
		w.writeDataJSON(&chunk)
	case *dto.ResponsesStreamResponse:
		w.writeEventJSON(chunk.Type, chunk)
	case dto.ResponsesStreamResponse:
		w.writeEventJSON(chunk.Type, &chunk)
	case relayconvert.ChatToResponsesStreamEvent:
		w.writeEventJSON(chunk.Type, chunk.Payload)
	case *relayconvert.ChatToResponsesStreamEvent:
		w.writeEventJSON(chunk.Type, chunk.Payload)
	default:
		logger.LogDebug(w.c, "protocol bridge: unsupported converted chunk %T", value)
	}
}

func (w *bridgeResponseWriter) writeDataJSON(value any) {
	encoded, err := common.Marshal(value)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: marshal stream chunk: %s", err.Error()))
		return
	}
	w.writeFrame("data: " + string(encoded))
}

func (w *bridgeResponseWriter) writeEventJSON(eventType string, value any) {
	encoded, err := common.Marshal(value)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: marshal stream chunk: %s", err.Error()))
		return
	}
	w.writeFrame("event: " + eventType + "\ndata: " + string(encoded))
}

func (w *bridgeResponseWriter) writeFrame(payload string) {
	w.writeRawFrame([]byte(payload))
}

// writeRawFrame commits the stream header on the first frame and writes one SSE
// frame, so a keepalive writer installed underneath is stopped by the first
// real write exactly as it is on the native paths.
func (w *bridgeResponseWriter) writeRawFrame(frame []byte) {
	w.commit(w.status)
	if len(frame) > 0 {
		_, _ = w.ResponseWriter.Write(frame)
		_, _ = w.ResponseWriter.Write([]byte("\n\n"))
	}
}
