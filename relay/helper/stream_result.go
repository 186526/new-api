package helper

import (
	"errors"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// StreamResult is passed to each dataHandler invocation, providing methods
// to record soft errors, signal fatal stops, or mark normal completion.
// StreamScannerHandler checks IsStopped() after each callback invocation.
type StreamResult struct {
	status  *relaycommon.StreamStatus
	stopped bool
	done    bool
}

func newStreamResult(status *relaycommon.StreamStatus) *StreamResult {
	return &StreamResult{status: status}
}

// Error records a soft error. The stream continues processing.
// Can be called multiple times per chunk.
func (r *StreamResult) Error(err error) {
	if err == nil {
		return
	}
	var apiErr *types.NewAPIError
	if !errors.As(err, &apiErr) {
		r.status.RecordError(err.Error())
		return
	}
	// A nil *types.NewAPIError stored in the interface is not nil, and
	// converting it would dereference the nil pointer. It still says the
	// upstream failed, so mark the failure with no details.
	if apiErr == nil {
		r.status.RecordError("upstream failure without details")
		r.status.MarkLocalFailure("", "", 0)
		return
	}
	r.status.RecordError(err.Error())
	r.status.MarkLocalFailure(string(apiErr.GetErrorCode()), apiErr.ToOpenAIError().Type, apiErr.StatusCode)
}

// Stop records a fatal error and marks the stream to stop after this chunk.
// A stop that carries an error is also a sticky handling failure: the scanner
// can record EOF on its own goroutine first, and a handler that failed anyway
// must still classify as failed. A nil error is a deliberate stop on a client
// cancellation or a translated refusal, whose classification comes from the
// cancellation itself.
func (r *StreamResult) Stop(err error) {
	r.Error(err)
	var apiErr *types.NewAPIError
	if errors.As(err, &apiErr) && apiErr == nil {
		err = nil
	}
	if err != nil {
		r.status.MarkHandlingFailed()
	}
	r.status.SetEndReason(relaycommon.StreamEndReasonHandlerStop, err)
	r.stopped = true
}

// Done signals that the handler has finished processing normally
// (e.g., Dify "message_end"). The stream stops after this chunk.
func (r *StreamResult) Done() {
	r.status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	r.stopped = true
	r.done = true
}

// IsStopped returns whether Stop() or Done() was called during this chunk.
func (r *StreamResult) IsStopped() bool {
	return r.stopped
}

// reset clears the per-chunk stopped flag so the object can be reused.
func (r *StreamResult) reset() {
	r.stopped = false
}
