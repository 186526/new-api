package relay

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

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
