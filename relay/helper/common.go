package helper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// streamKeepAliveWriter 在业务写入前保活，写入开始时等待心跳退出。
type streamKeepAliveWriter struct {
	gin.ResponseWriter
	mutex sync.Mutex
	// pinged records whether a heartbeat already committed the response, so a
	// later WriteHeader can still choose the status code.
	pinged      bool
	cancel      context.CancelFunc
	done        chan struct{}
	pingContext *gin.Context
}

func (writer *streamKeepAliveWriter) stop() {
	writer.cancel()
	<-writer.done
}

// StopKeepalive lets a writer underneath end the keepalive on an abandoned
// attempt, so the ping goroutine does not keep writing through it.
func (writer *streamKeepAliveWriter) StopKeepalive() {
	writer.stop()
}

func (writer *streamKeepAliveWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *streamKeepAliveWriter) Write(data []byte) (int, error) {
	writer.stop()
	return writer.ResponseWriter.Write(data)
}

func (writer *streamKeepAliveWriter) WriteString(data string) (int, error) {
	writer.stop()
	return writer.ResponseWriter.WriteString(data)
}

func (writer *streamKeepAliveWriter) WriteHeader(status int) {
	writer.stop()
	writer.mutex.Lock()
	pinged := writer.pinged
	writer.mutex.Unlock()
	if !pinged {
		// No heartbeat yet, so the headers are uncommitted and the caller's
		// status is still the one the client sees.
		writer.ResponseWriter.WriteHeader(status)
		return
	}
	// A heartbeat already sent 200; the status can no longer change, and the
	// caller's body (an error payload) follows the heartbeat.
	writer.ResponseWriter.WriteHeaderNow()
}

func (writer *streamKeepAliveWriter) WriteHeaderNow() {
	writer.stop()
	writer.ResponseWriter.WriteHeaderNow()
}

func (writer *streamKeepAliveWriter) Flush() {
	writer.stop()
	writer.ResponseWriter.Flush()
}

func (writer *streamKeepAliveWriter) Status() int {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.ResponseWriter.Status()
}

func (writer *streamKeepAliveWriter) Size() int {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.ResponseWriter.Size()
}

func (writer *streamKeepAliveWriter) Written() bool {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.ResponseWriter.Written()
}

func (writer *streamKeepAliveWriter) ping() error {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	if err := PingData(writer.pingContext); err != nil {
		return err
	}
	writer.pinged = true
	return nil
}

// StartStreamKeepAlive commits the stream response headers and keeps the
// connection alive until the relay writes its first byte. Callers invoke it
// only after the upstream accepted the request: before that point the headers
// stay uncommitted so a failed attempt reaches the client as its real status
// code.
// 内层请求复用外层的保活，内层清理不会提前结束它。
func StartStreamKeepAlive(c *gin.Context, interval time.Duration) func() {
	if previous, ok := c.Writer.(*streamKeepAliveWriter); ok {
		select {
		case <-previous.done:
			c.Writer = previous.ResponseWriter
		default:
			return func() {}
		}
	}
	if requestContextDone(c) {
		return func() {}
	}
	if interval <= 0 {
		interval = DefaultPingInterval
	}
	SetEventStreamHeaders(c)
	// The upstream answered 2xx, so the attempt cannot fail into a different
	// status any more. Tell the bridge now, before the first ping is written:
	// it commits the status and releases the heartbeats it held back, which is
	// what keeps an idle connection alive across a slow prefill exactly as the
	// native path does.
	MarkUpstreamAccepted(c)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 120*time.Minute)
	pingContext := c.Copy()
	// 心跳使用原 writer，业务写入才会触发交接。
	pingContext.Writer = c.Writer
	writer := &streamKeepAliveWriter{ResponseWriter: c.Writer, cancel: cancel, done: make(chan struct{}), pingContext: pingContext}
	c.Writer = writer
	// The first heartbeat goes out immediately: the caller knows the upstream
	// accepted the request, so committing the headers now tells the client the
	// status while the upstream prepares its first token.
	if err := writer.ping(); err != nil {
		writer.mutex.Lock()
		writer.pinged = false
		writer.mutex.Unlock()
		cancel()
		c.Writer = writer.ResponseWriter
		return func() {}
	}
	go writer.keepAlive(ctx, interval)
	return writer.stop
}

func (writer *streamKeepAliveWriter) keepAlive(ctx context.Context, interval time.Duration) {
	defer close(writer.done)
	defer writer.cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.LogDebug(writer.pingContext, "SSE ping goroutine panic recovered: %v", recovered)
		}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil || writer.ping() != nil {
				return
			}
		}
	}
}

// UpstreamAcceptWriter is implemented by a response writer that buffers the
// answer until it is known whether the attempt failed. AcceptUpstream tells it
// the upstream answered 2xx, so the failure it guards against can no longer
// happen for this attempt: it may commit the status and release anything it
// held back, such as keepalive heartbeats.
type UpstreamAcceptWriter interface {
	AcceptUpstream()
}

// MarkUpstreamAccepted walks the writer chain for an accept-aware writer and
// tells it the upstream accepted the attempt. The bridge installs itself under
// the keepalive writer and exposes the chain through Unwrap, so the walk finds
// it whichever wrapper is on top.
func MarkUpstreamAccepted(c *gin.Context) {
	if c == nil || c.Writer == nil {
		return
	}
	var writer any = c.Writer
	for {
		acceptWriter, ok := writer.(UpstreamAcceptWriter)
		if ok {
			acceptWriter.AcceptUpstream()
			return
		}
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		writer = unwrapper.Unwrap()
	}
}

func FlushWriter(c *gin.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("flush panic recovered: %v", r)
		}
	}()

	if c == nil || c.Writer == nil {
		return nil
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return errors.New("streaming error: flusher not found")
	}

	flusher.Flush()
	// Gin's http.Flusher wrapper discards the underlying FlushError result.
	// Flush wrappers first so their buffers are preserved, then surface any
	// stored write error. Every layer is asked: an outer wrapper can report no
	// error while the writer it wraps recorded one.
	var writer http.ResponseWriter = c.Writer
	for {
		if flusher, ok := writer.(interface{ FlushError() error }); ok {
			if err := flusher.FlushError(); err != nil {
				return err
			}
		}
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		next := unwrapper.Unwrap()
		if next == nil || next == writer {
			break
		}
		writer = next
	}
	observeFlushedBytes(c)
	return nil
}

// recordWriteFailure marks a stream whose downstream write failed. The client
// can no longer receive the rest of the stream, so the observation names the
// write as the reason it ended and the stream cannot report a flushed terminal.
func recordWriteFailure(c *gin.Context) {
	recordFrameWriteFailure(c, false)
}

// recordClosingWriteFailure is recordWriteFailure for the frame that ends the
// stream a client reads. A refusal of that frame because the request context is
// already done is the client having left, not a failure of this relay: every
// frame the client asked for was flushed before it, and the refused frame
// carried nothing it needed. Whether such a refusal reaches this function at
// all is otherwise a race — writeStreamError returns before rendering while the
// context is done, FlushWriter returns after rendering when it becomes done in
// between — and both sides must read the same verdict. Callers reach this
// recorder only for a frame ClosingFrame accepts, so a frame that carried answer
// content takes the plain rule even when the client left.
func recordClosingWriteFailure(c *gin.Context) {
	recordFrameWriteFailure(c, true)
}

func recordFrameWriteFailure(c *gin.Context, closing bool) {
	status := responseStreamStatus(c)
	if status == nil {
		return
	}
	status.SetCancelSource(relaycommon.StreamCancelSourceWriteError)
	if closing && requestContextDone(c) {
		return
	}
	status.MarkHandlingFailed()
}

// renderStreamEvent writes one SSE event and reports the writer's error. Gin's
// Context.Render stores the error in c.Errors and continues, which is why the
// helpers render directly: a failed write must not be mistaken for a sent one.
func renderStreamEvent(c *gin.Context, data string) error {
	event := common.CustomEvent{Data: data}
	return event.Render(c.Writer)
}

// responseStreamStatus returns the status the scanner published, or nil when
// this response is not a scanned stream.
func responseStreamStatus(c *gin.Context) *relaycommon.StreamStatus {
	if c == nil {
		return nil
	}
	status, _ := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	return status
}

// observeFlushedBytes records the body size the writer reports after a
// successful flush. Gin's writer size is the total body sent so far, so the
// observation stays correct without tracking deltas.
func observeFlushedBytes(c *gin.Context) {
	status := responseStreamStatus(c)
	if status == nil {
		return
	}
	status.ObserveFlushedTotal(int64(c.Writer.Size()))
}

// markDownstreamTerminal records that a frame ending the stream a client
// reads reached it through a successful flush.
func markDownstreamTerminal(c *gin.Context, event string) {
	if !relaycommon.IsDownstreamTerminalEvent(event) {
		return
	}
	if status := responseStreamStatus(c); status != nil {
		status.MarkDownstreamTerminalFlushed()
	}
}

func requestContextDone(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

func SetEventStreamHeaders(c *gin.Context) {
	// 检查是否已经设置过头部
	if _, exists := c.Get("event_stream_headers_set"); exists {
		return
	}

	// 设置标志，表示头部已经设置过
	c.Set("event_stream_headers_set", true)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("Transfer-Encoding", "chunked")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer = &streamResponseWriter{ResponseWriter: c.Writer}
}

func ClaudeData(c *gin.Context, resp dto.ClaudeResponse) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}
	if err := writeStreamError(c); err != nil {
		return err
	}

	jsonData, err := common.Marshal(resp)
	if err != nil {
		// No payload to classify, so only the event name can decide.
		frameWriteFailureFor(resp.Type, "")(c)
		common.SysError(common.LogText("error marshalling stream response: %s", err.Error()))
		return fmt.Errorf("error marshalling stream response: %w", err)
	}
	fail := frameWriteFailureFor(resp.Type, string(jsonData))
	if err := renderStreamEvent(c, fmt.Sprintf("event: %s\n", resp.Type)); err != nil {
		fail(c)
		return err
	}
	if err := renderStreamEvent(c, "data: "+string(jsonData)); err != nil {
		fail(c)
		return err
	}
	if err := FlushWriter(c); err != nil {
		fail(c)
		return err
	}
	markDownstreamTerminal(c, resp.Type)
	return nil
}

// ClaudeChunkData writes a Claude event whose payload the caller already
// serialized. It reports a failed render, write or flush so the stream handler
// can stop instead of continuing to send into a dead connection.
func ClaudeChunkData(c *gin.Context, resp dto.ClaudeResponse, data string) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}
	if err := writeStreamError(c); err != nil {
		return err
	}

	fail := frameWriteFailureFor(resp.Type, data)
	if err := renderStreamEvent(c, fmt.Sprintf("event: %s\n", resp.Type)); err != nil {
		fail(c)
		return err
	}
	if err := renderStreamEvent(c, fmt.Sprintf("data: %s", data)); err != nil {
		fail(c)
		return err
	}
	if err := FlushWriter(c); err != nil {
		fail(c)
		return err
	}
	markDownstreamTerminal(c, resp.Type)
	return nil
}

// writeStreamError returns the cancellation error when the client is already
// gone. Writing into a canceled request would only add noise.
func writeStreamError(c *gin.Context) error {
	if !requestContextDone(c) {
		return nil
	}
	return fmt.Errorf("request context done: %w", c.Request.Context().Err())
}

func ResponseChunkData(c *gin.Context, resp dto.ResponsesStreamResponse, data string) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}
	if err := writeStreamError(c); err != nil {
		return err
	}

	fail := frameWriteFailureFor(resp.Type, data)
	if err := renderStreamEvent(c, fmt.Sprintf("event: %s\n", resp.Type)); err != nil {
		fail(c)
		return err
	}
	if err := renderStreamEvent(c, fmt.Sprintf("data: %s", data)); err != nil {
		fail(c)
		return err
	}
	if err := FlushWriter(c); err != nil {
		fail(c)
		return err
	}
	markDownstreamTerminal(c, resp.Type)
	return nil
}

// frameWriteFailureFor picks the failure recorder for one frame: a frame that
// ends the stream takes the closing rule, which excuses a refusal the client's
// own departure caused, and any other frame takes the plain one, because its
// content reached no one. The name alone is not the test — a Claude
// message_delta carries the answer's conclusion without being a typed terminal
// — so the payload is read through ClosingFrame as well. Only a refused write
// asks for that second answer: the payload is parsed when the recorder runs, so
// a frame that reaches the client costs what it did before the payload mattered.
func frameWriteFailureFor(event, data string) func(*gin.Context) {
	if relaycommon.IsDownstreamTerminalEvent(event) {
		return recordClosingWriteFailure
	}
	return func(c *gin.Context) {
		recordFrameRefusal(c, data)
	}
}

// ClosingFrame reports whether the frame a client reads only ends the answer:
// it is an end marker or a typed protocol terminal, or a frame that carries the
// answer's conclusion without carrying answer content. Every lane decides a
// refused write of such a frame with RefusalOfAClosingFrame, so the
// classification lives in one place instead of in each caller.
func ClosingFrame(data string) bool {
	if len(data) > maxNamedFrameLength {
		return false
	}
	if event, known := relaycommon.StreamEventName(data); known && relaycommon.IsDownstreamTerminalEvent(event) {
		return true
	}
	return relaycommon.EndsTheAnswer(data)
}

// RefusalOfAClosingFrame reports whether a failed write of the frame leaves the
// request settled: the frame carried nothing the client still needed and the
// client is gone, so nothing the write could have carried would reach it. A
// frame that carried answer content is the other case even for a client that
// left, because the content it held is lost; the lane reports that write as the
// failure it is, and the request is refunded.
func RefusalOfAClosingFrame(c *gin.Context, frame string) bool {
	return requestContextDone(c) && ClosingFrame(frame)
}

// StringData writes one frame of a stream a client reads. A refused write is
// decided by the frame itself, which is what every caller forwarding the bytes
// it was handed passes.
func StringData(c *gin.Context, str string) error {
	return stringData(c, str, str)
}

// StringDataClassified writes str and decides a refused write on classification
// instead. A caller that removed a member before forwarding the frame — the
// usage of a chunk the client did not ask for — changes whether the bytes the
// client reads still say the stream ended, while the frame the upstream sent
// does. Only the verdict is read from classification; the client reads str. An
// empty classification reads str itself.
func StringDataClassified(c *gin.Context, str, classification string) error {
	return stringData(c, str, classification)
}

func stringData(c *gin.Context, str, classification string) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}
	if classification == "" {
		classification = str
	}
	if err := writeStreamError(c); err != nil {
		return err
	}

	// Only a frame short enough to carry an end marker or a conclusion is read
	// for one. A long frame is a content delta (an image or audio chunk of
	// several megabytes), and scanning it again after the scanner already read
	// it would cost a second pass over the whole frame for an answer that is
	// always "not a terminal". Every typed terminal of this helper is written by
	// ResponseChunkData, which passes its name directly. The frame is read
	// before the write because a refused frame asks whether it was the one
	// ending the stream.
	name, terminal := "", false
	if len(str) <= maxNamedFrameLength {
		if event, known := relaycommon.StreamEventName(str); known && relaycommon.IsDownstreamTerminalEvent(event) {
			name, terminal = event, true
		}
	}
	if err := renderStreamEvent(c, "data: "+str); err != nil {
		recordFrameRefusal(c, classification)
		return err
	}
	if err := FlushWriter(c); err != nil {
		recordFrameRefusal(c, classification)
		return err
	}
	if terminal {
		markDownstreamTerminal(c, name)
	}
	return nil
}

// recordFrameRefusal records a refused write of one frame of a client stream.
// The frame decides the verdict, and the same predicate decides the lane's
// refund, so the consume log, the request policy event and the health sample
// can never read a departure one way while the bank reads it the other.
func recordFrameRefusal(c *gin.Context, frame string) {
	if RefusalOfAClosingFrame(c, frame) {
		recordClosingWriteFailure(c)
		return
	}
	recordWriteFailure(c)
}

// maxNamedFrameLength bounds the frames the helper reads for an event name or a
// conclusion. The end markers and the small terminal and conclusion frames fit
// well inside it, while a content delta is orders of magnitude larger.
const maxNamedFrameLength = 1 << 10

func PingData(c *gin.Context) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	if _, err := c.Writer.Write([]byte(": PING\n\n")); err != nil {
		return fmt.Errorf("write ping data failed: %w", err)
	}
	return FlushWriter(c)
}

func ObjectData(c *gin.Context, object any) error {
	return ObjectDataClassified(c, object, "")
}

// ObjectDataClassified writes object and decides a refused write on
// classification, or on the serialized object when classification is empty.
func ObjectDataClassified(c *gin.Context, object any, classification string) error {
	if object == nil {
		return errors.New("object is nil")
	}
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	return stringData(c, string(jsonData), classification)
}

// Done writes the chat-completions end marker. It reports a failed render,
// write or flush so a caller that still can can stop instead of continuing to
// send into a dead connection.
func Done(c *gin.Context) error {
	return StringData(c, "[DONE]")
}

// WriteError is the error a failed downstream write is raised as. The status is
// that of a broken stream rather than a rejected request, and the retry is
// skipped because the bytes the client already read cannot be unsent. The
// stream status records the write failure on its own, in recordWriteFailure.
func WriteError(err error) *types.NewAPIError {
	return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
}

func WssString(c *gin.Context, ws *websocket.Conn, str string) error {
	if ws == nil {
		logger.LogError(c, common.LogText("websocket connection is nil"))
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", str))
	return ws.WriteMessage(1, []byte(str))
}

func WssObject(c *gin.Context, ws *websocket.Conn, object any) error {
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	if ws == nil {
		logger.LogError(c, common.LogText("websocket connection is nil"))
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", jsonData))
	return ws.WriteMessage(1, jsonData)
}

func WssError(c *gin.Context, ws *websocket.Conn, openaiError types.OpenAIError) {
	if ws == nil {
		return
	}
	errorObj := &dto.RealtimeEvent{
		Type:    "error",
		EventId: GetLocalRealtimeID(c),
		Error:   &openaiError,
	}
	_ = WssObject(c, ws, errorObj)
}

func GetResponseID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("chatcmpl-%s", logID)
}

func GetLocalRealtimeID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("evt_%s", logID)
}

func GenerateStartEmptyResponse(id string, createAt int64, model string, systemFingerprint *string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: systemFingerprint,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					Role:    "assistant",
					Content: common.GetPointer(""),
				},
			},
		},
	}
}

func GenerateStopResponse(id string, createAt int64, model string, finishReason string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				FinishReason: &finishReason,
			},
		},
	}
}

func GenerateFinalUsageResponse(id string, createAt int64, model string, usage dto.Usage) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices:           make([]dto.ChatCompletionsStreamResponseChoice, 0),
		Usage:             &usage,
	}
}
