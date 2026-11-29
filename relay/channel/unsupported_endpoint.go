package channel

import (
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/relaykit/types"
)

// UnsupportedEndpoint answers a request whose protocol the selected channel
// does not speak. The caller picked the wrong route, which is a 400: reporting
// it as a 500 said the server broke, and every client retried a request that
// could never work.
func UnsupportedEndpoint(channelName, endpoint string) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("%s channel: %s endpoint not supported", channelName, endpoint),
		types.ErrorCodeConvertRequestFailed,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)
}
