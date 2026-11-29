package channeltest

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
)

// AssertNotUnsupportedEndpoint checks that an error is anything but the
// unsupported-endpoint refusal. A channel that really converts a protocol must
// not answer that protocol with this error, and a test that pins the
// conversion has to fail if a later edit turns it into a refusal.
func AssertNotUnsupportedEndpoint(t *testing.T, err *types.NewAPIError) {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil, want a typed failure from a later conversion step")
	}
	if err.GetErrorCode() == types.ErrorCodeConvertRequestFailed && err.StatusCode == 400 && types.IsSkipRetryError(err) {
		t.Errorf("error = %q, want a credential or conversion failure, not the unsupported-endpoint refusal", err.Error())
	}
}
