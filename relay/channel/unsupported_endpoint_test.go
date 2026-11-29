package channel

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
)

func TestUnsupportedEndpointAnswersBadRequest(t *testing.T) {
	err := UnsupportedEndpoint("codex", "/v1/messages")
	if err == nil {
		t.Fatal("UnsupportedEndpoint() = nil, want an error")
	}
	if err.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", err.StatusCode, http.StatusBadRequest)
	}
	if code := err.GetErrorCode(); code != types.ErrorCodeConvertRequestFailed {
		t.Errorf("error code = %q, want %q", code, types.ErrorCodeConvertRequestFailed)
	}
	if !types.IsSkipRetryError(err) {
		t.Error("skip retry = false, want true: another attempt cannot make an unsupported endpoint work")
	}
	if want := "codex channel: /v1/messages endpoint not supported"; err.Error() != want {
		t.Errorf("message = %q, want %q", err.Error(), want)
	}
}

// The three handlers wrap whatever the adaptor returns with
// types.NewError(err, ErrorCodeConvertRequestFailed, ErrOptionWithSkipRetry).
// That wrapper keeps a *NewAPIError it finds inside the error, so the 400 the
// adaptor chose must survive it; a wrapper that reset the status to 500 would
// turn every refusal back into the server-fault answer this change removes.
func TestUnsupportedEndpointKeepsItsStatusThroughTheHandlerWrapper(t *testing.T) {
	wrapped := types.NewError(
		UnsupportedEndpoint("mistral", "/v1/rerank"),
		types.ErrorCodeConvertRequestFailed,
		types.ErrOptionWithSkipRetry(),
	)
	if wrapped.StatusCode != http.StatusBadRequest {
		t.Errorf("status after the handler wrapper = %d, want %d", wrapped.StatusCode, http.StatusBadRequest)
	}
	if code := wrapped.GetErrorCode(); code != types.ErrorCodeConvertRequestFailed {
		t.Errorf("error code after the handler wrapper = %q, want %q", code, types.ErrorCodeConvertRequestFailed)
	}
	if !types.IsSkipRetryError(wrapped) {
		t.Error("skip retry after the handler wrapper = false, want true")
	}
}
