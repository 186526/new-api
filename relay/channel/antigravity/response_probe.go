package antigravity

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/186526/new-api/constant"
)

// sseMaxBytes bounds the bytes one stream frame may occupy. The look-ahead uses
// it as both its line size and its total, and the scanner that reads the stream
// after a successful look-ahead uses it as its line size, so a frame one of them
// accepts is one the other accepts too.
const sseMaxBytes = 8 * 1024 * 1024

// streamFirstError reads the first event of a stream ahead of the handler and
// returns the error of an {"error":…} envelope there, or nil. The bytes read
// are played back, so the handler still reads the whole stream. Only the first
// event is examined: an error that replaces the whole answer is the one case
// the non-stream lane answers with an error and no content, and this keeps the
// two lanes on the same result. An error that arrives after frames is recorded
// by unwrapReader and reported once the handler has delivered them.
//
// The wait for that first event is bounded by constant.StreamingTimeout, the
// idle limit the scanner behind it enforces, and every read that returns bytes
// pushes it back, the way the scanner resets its own ticker per line. A stream
// that keeps writing is never ended by it, however far it is from a line end;
// only one that stops for the whole limit is, and that case ends as a read
// failure.
func streamFirstError(resp *http.Response) error {
	body := &closeOnceBody{ReadCloser: resp.Body}
	lookAhead, reader, err := readFirstEvent(body, time.Duration(constant.StreamingTimeout)*time.Second)
	resp.Body = &restoredStreamBody{
		read: strings.NewReader(lookAhead),
		rest: reader,
		body: body,
	}
	if err != nil {
		// The wait ended without a first event: the body was released by the
		// deadline, so there is no stream left to hand the handler.
		return err
	}
	payload, ok := firstEventData(lookAhead)
	if !ok {
		// The look-ahead ended without one data frame: the upstream accepted the
		// request and closed, or wrote nothing but framing. The shared handler
		// closes any stream it is given with a stop and its final chunk, so
		// handing this one over would deliver a fabricated answer that settles
		// as a successful empty completion. Nothing was written yet, so this is
		// the 502 the non-stream lane reports for a body with no frame. A stream
		// whose only data frame is [DONE] is not this case: the upstream stated
		// an empty completion itself, and it stays a 200 with its single
		// terminal marker.
		return errNoUpstreamFrame
	}
	if payload == "[DONE]" {
		return nil
	}
	// The first event is either a frame this lane can deliver or the failure that
	// replaced the answer. A frame that cannot be read is the latter: the handler
	// would start the stream on nothing and close it with a fabricated stop, so
	// the failure is reported here, before any byte of the answer is written.
	if _, err := unwrapFrame([]byte(payload)); err != nil {
		return err
	}
	return nil
}

// readFirstEvent reads up to the first line a decision can be made from and
// returns those bytes with a reader positioned after them. A data line carrying
// a payload is what decides, so a stream framed with a single newline per event
// is read the same way one framed with the conventional blank line is, and a
// blank line is only an event boundary once a payload line came before it. The
// idle deadline is pushed back by every read that returns bytes, so it only ever
// measures silence, and a stream that ends without any payload ends the read.
func readFirstEvent(body io.ReadCloser, idle time.Duration) (string, *bufio.Reader, error) {
	// The deadline ends the wait for a stream that went silent. Closing the body
	// is what releases a blocked read, and the window is measured from the last
	// byte rather than from when the timer was armed: a byte that arrived after
	// that pushes the end out instead of closing the stream under an active
	// read. Both sides take the same lock, which is what decides the winner, and
	// the handshake at the end keeps a close from landing after the first event
	// already arrived.
	var (
		guard    sync.Mutex
		finished bool
		expired  bool
		lastRead = time.Now()
	)
	var timer *time.Timer
	timer = time.AfterFunc(idle, func() {
		guard.Lock()
		defer guard.Unlock()
		if finished {
			return
		}
		if quiet := time.Since(lastRead); quiet < idle {
			timer.Reset(idle - quiet)
			return
		}
		expired = true
		_ = body.Close()
	})
	reader := bufio.NewReader(&idleReader{reader: body, read: func() {
		guard.Lock()
		lastRead = time.Now()
		guard.Unlock()
	}})

	var lookAhead strings.Builder
	var readErr error
	for {
		line, err := reader.ReadSlice('\n')
		lookAhead.Write(line)
		if lookAhead.Len() >= sseMaxBytes {
			// Whatever this stream is, it is not a whole-answer error worth
			// holding in memory. Hand the bytes read so far to the handler.
			break
		}
		if err == nil {
			// Only a data line that states something decides. A blank line and
			// a comment carry nothing, so an event made of them is empty and the
			// event behind it is the one that answers: ending here would leave a
			// whole-answer error unexamined and the handler would close the
			// stream with a fabricated stop.
			if _, ok := eventDataPayload(string(line)); ok {
				break
			}
			continue
		}
		// A line longer than the reader's buffer is still part of this event.
		if err == bufio.ErrBufferFull {
			continue
		}
		readErr = err
		break
	}

	// Claiming the end under the same lock the deadline takes is what decides
	// which of the two wins: either the deadline already closed the body, and
	// the read below has seen it, or it never will.
	guard.Lock()
	finished = true
	expiredAtRead := expired
	guard.Unlock()
	timer.Stop()

	// The deadline closed the body, so whatever arrived before that is not a
	// stream this handler can keep reading.
	if expiredAtRead {
		return lookAhead.String(), reader, errors.New("antigravity channel: upstream stream wrote nothing within the streaming timeout")
	}
	if readErr != nil && readErr != io.EOF {
		return lookAhead.String(), reader, fmt.Errorf("antigravity channel: reading the first stream event: %w", readErr)
	}
	return lookAhead.String(), reader, nil
}

// firstEventData returns the payload of the first data line that carries one. A
// data line with nothing after the colon states nothing and is skipped, the way
// the inline read this replaced skipped it.
func firstEventData(event string) (string, bool) {
	for line := range strings.SplitSeq(event, "\n") {
		if payload, ok := eventDataPayload(line); ok {
			return payload, true
		}
	}
	return "", false
}

// eventDataPayload returns what a data line carries, and whether it carries
// anything. A blank line and a line that is not a data line both answer false.
func eventDataPayload(line string) (string, bool) {
	data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return "", false
	}
	payload := strings.TrimSpace(data)
	return payload, payload != ""
}

// idleReader reports every read that returned bytes, so a deadline over it
// measures silence rather than the distance to the next line end.
type idleReader struct {
	reader io.Reader
	read   func()
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.read()
	}
	return n, err
}

// closeOnceBody closes its body at most once, so a stream released by both the
// look-ahead deadline and the handler that reports its failure is still closed
// exactly once.
type closeOnceBody struct {
	io.ReadCloser
	once sync.Once
}

func (b *closeOnceBody) Close() error {
	var err error
	b.once.Do(func() { err = b.ReadCloser.Close() })
	return err
}

// restoredStreamBody serves the bytes a look-ahead took before the stream they
// were taken from.
type restoredStreamBody struct {
	read io.Reader
	rest io.Reader
	body io.ReadCloser
}

func (b *restoredStreamBody) Read(p []byte) (int, error) {
	if n, err := b.read.Read(p); n > 0 || err != io.EOF {
		return n, err
	}
	return b.rest.Read(p)
}

func (b *restoredStreamBody) Close() error {
	return b.body.Close()
}
