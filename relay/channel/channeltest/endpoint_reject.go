// Package channeltest holds assertions shared by the channel adaptor tests.
package channeltest

import (
	"errors"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
)

// AssertUnsupportedEndpoint checks the refusal a channel answers a protocol it
// does not speak with: no converted request, a 400 convert-request error and a
// retry the relay loop skips.
func AssertUnsupportedEndpoint(t *testing.T, converted any, err error) {
	t.Helper()
	if converted != nil {
		t.Errorf("converted request = %v, want nil", converted)
	}
	var apiErr *types.NewAPIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v (%T), want *types.NewAPIError", err, err)
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", apiErr.StatusCode, http.StatusBadRequest)
	}
	if code := apiErr.GetErrorCode(); code != types.ErrorCodeConvertRequestFailed {
		t.Errorf("error code = %q, want %q", code, types.ErrorCodeConvertRequestFailed)
	}
	if !types.IsSkipRetryError(apiErr) {
		t.Error("skip retry = false, want true: another attempt cannot make an unsupported endpoint work")
	}
}
