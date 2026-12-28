package antigravity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
)

// unwrapReader 逐行处理上游 SSE，把 {"response":{...}} 拆成裸的 Gemini 帧。
type unwrapReader struct {
	scanner *bufio.Scanner
	closer  io.Closer
	out     bytes.Buffer
	done    bool
	// frames counts the Gemini frames Read handed to the consumer. DoResponse
	// reads it to tell a stream that broke after part of the answer was readable
	// from one that broke before anything arrived.
	frames int
	// concluded records that a frame carrying a candidate's conclusion was
	// already handed to the consumer. It is the reader's own fact, set when the
	// frame is written to out, so it never depends on whether the handler has
	// written anything yet: the frame is still queued when the reader meets the
	// break that follows it.
	concluded bool
	// info is the request the stream belongs to. The reader records a failure
	// that arrives before the conclusion on it, so the shared Gemini handler
	// reads the verdict before it closes the stream and skips the closing
	// frames a broken answer must not get. It holds the request rather than the
	// status because the stream scanner installs a fresh StreamStatus once it
	// starts, after this reader was built.
	info *relaycommon.RelayInfo
	// errMu guards err and the failure record on info. The reader is read on
	// the scanner goroutine while the handler that owns info runs on another,
	// so the field cannot be read without the lock.
	errMu sync.Mutex
	// marked records that the failure was already written to info, so a second
	// refused frame does not add a second entry to the same stream.
	marked bool
	// err is the upstream error an {"error":…} envelope carried, or the
	// corruption the merge refuses. It is recorded rather than returned at the
	// spot: a Read error there would cut the frames the provider wrote after it,
	// while the non-stream lane returns the same failure as a 502 after reading
	// the whole body. A failure that arrives before the answer concluded ends
	// the scan with this error, whether the upstream wrote [DONE] or closed the
	// stream, so the handler never closes a broken answer as a complete one.
	// DoResponse reports it once as the only error frame the client reads, and
	// marks the stream failed before the request settles. A failure that
	// arrives after the reader forwarded the frame concluding the answer ends
	// the scan as io.EOF instead, and stays with concludedFailure for the log.
	err error
	// errAfterConclusion records that err arrived after the reader forwarded the
	// frame that concludes the answer. Such a failure cannot change what the
	// client reads, so DoResponse reports no error frame for it and the request
	// settles for the answer that was delivered.
	errAfterConclusion bool
}

func newUnwrapReader(source io.ReadCloser, info *relaycommon.RelayInfo) *unwrapReader {
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 0, 64*1024), sseMaxBytes)
	return &unwrapReader{scanner: scanner, closer: source, info: info}
}

// parsedFrames counts the frames this reader made readable.
func (r *unwrapReader) parsedFrames() int {
	return r.frames
}

// failure reports the failure the client still owes a frame for, or nil. A
// failure that arrived after the reader forwarded the frame concluding the
// answer is not one of them: the client reads that conclusion, so nothing may
// follow it, and DoResponse settles the request for what was delivered. Read
// consults this to decide whether a [DONE] or a clean end still closes the
// answer, and DoResponse to decide whether it writes an error frame.
func (r *unwrapReader) failure() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	if r.errAfterConclusion {
		return nil
	}
	return r.err
}

// concludedFailure reports the failure kept after the answer had already
// concluded, or nil. It exists for the log: the failure explains why the
// connection ended, even though it changes nothing the client reads.
func (r *unwrapReader) concludedFailure() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	if !r.errAfterConclusion {
		return nil
	}
	return r.err
}

// recordFailure keeps the first failure this reader saw and, when it arrives
// before the answer concluded, marks the request stream failed in the same
// breath. The shared Gemini handler reads the marked status before it writes the
// closing frames of the client's format, so the mark must happen here: one
// written after the handler returned would be too late for the frames it already
// wrote. A later corruption does not replace the reason the stream broke, and a
// stream that refused two frames records one failure.
//
// A failure that arrives after the reader forwarded the frame carrying the
// answer's conclusion is kept for DoResponse alone: it cannot change what the
// client reads, so it records no error entry and no outcome here. Marking the
// status would turn an answer the handler is about to complete into a failed
// one, because the handler marks completion after this reader, when the frame
// leaves the queue. The same split covers a refused frame and a broken
// transport. DoResponse makes the final call after every goroutine joined.
func (r *unwrapReader) recordFailure(err error) {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	if r.err != nil {
		return
	}
	r.err = err
	if r.concluded {
		r.errAfterConclusion = true
		return
	}
	if r.marked || r.info == nil || r.info.StreamStatus == nil {
		return
	}
	r.marked = true
	apiError := types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	r.info.StreamStatus.RecordError(err.Error())
	// MarkProtocolFailure never overwrites a terminal another path already
	// recorded, unlike MarkFailed. A refusal that reaches a status already
	// completed therefore leaves the completion in place.
	r.info.StreamStatus.MarkProtocolFailure(string(apiError.GetErrorCode()), string(apiError.GetErrorType()), apiError.StatusCode)
}

func (r *unwrapReader) Read(p []byte) (int, error) {
	for r.out.Len() == 0 {
		if r.done {
			return 0, io.EOF
		}
		if !r.scanner.Scan() {
			r.done = true
			if err := r.scanner.Err(); err != nil {
				// A transport break is a failure of this answer unless the reader
				// already forwarded the frame that ends it: a stream whose
				// conclusion the client will read is complete, and recording the
				// break would rewrite that outcome. recordFailure keeps the error
				// either way and decides where it may still mark the status;
				// DoResponse settles whether the client still owes a frame for
				// it. Read must end the scan the same way that decision ended it:
				// the break reaches the caller as io.EOF once failure reports
				// nothing owed, or the scanner outside this reader would record
				// `scanner_error` for a finished answer and the handler would skip
				// the closing frames of the client's format. The break stays with
				// concludedFailure for the log.
				r.recordFailure(err)
				if r.failure() == nil {
					return 0, io.EOF
				}
				return 0, err
			}
			// A stream that simply closed ends on the error it already recorded,
			// the way one that wrote [DONE] does. Dropping it here let a stream
			// that broke and then hung up end as a clean EOF, which read as the
			// end of a complete answer.
			if err := r.failure(); err != nil {
				return 0, err
			}
			continue
		}
		line := strings.TrimSpace(r.scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			// The upstream says the answer is complete, but a frame before it was
			// refused. Forwarding [DONE] here would tell the client the shortened
			// answer it read is the whole one, so the scan ends on the recorded
			// error instead. DoResponse reports the failure once, and the frames
			// already delivered are billed rather than refunded.
			if err := r.failure(); err != nil {
				r.done = true
				return 0, err
			}
			r.out.WriteString("data: [DONE]\n\n")
			continue
		}
		frame, err := unwrapFrame([]byte(payload))
		if err != nil {
			// Same corruption rule as the non-stream lane: a frame that cannot be
			// parsed, or one that states a failure, is refused instead of skipped.
			// The scan goes on so the frames after it still reach the client, and
			// DoResponse reports the recorded error once the readable frames are
			// delivered.
			r.recordFailure(err)
			continue
		}
		r.out.WriteString("data: ")
		r.out.Write(frame)
		r.out.WriteString("\n\n")
		r.frames++
		// The frame is the reader's own fact now, independent of the handler:
		// a conclusion that left the queue later is still a conclusion the
		// client reads, so a break or a refused frame after it describes a
		// finished answer rather than a cut one.
		if frameConcludes(frame) {
			r.concluded = true
		}
	}
	return r.out.Read(p)
}

// frameConcludes reports whether a Gemini frame carries a candidate's
// conclusion: a finishReason that states one rather than being absent, blank or
// the unspecified placeholder. The shared handler marks a stream completed on
// the same reason, so the reader and the handler agree on which frame ends the
// answer.
func frameConcludes(frame []byte) bool {
	var response map[string]json.RawMessage
	if err := common.Unmarshal(frame, &response); err != nil {
		return false
	}
	var candidates []map[string]json.RawMessage
	if err := common.Unmarshal(response["candidates"], &candidates); err != nil {
		return false
	}
	for _, candidate := range candidates {
		reason := strings.TrimSpace(finishReasonOf(candidate))
		if reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
			return true
		}
	}
	return false
}

func (r *unwrapReader) Close() error {
	return r.closer.Close()
}
