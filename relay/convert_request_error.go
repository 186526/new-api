package relay

import (
	"errors"
	"net/http"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func newConvertRequestFailedError(c *gin.Context, info *relaycommon.RelayInfo, err error) *types.NewAPIError {
	var loss *types.ConversionLossError
	if errors.As(err, &loss) {
		info.RecordConversionDiagnostics(c, loss.Diagnostics)
		return types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if kitreasoning.IsClientError(err) {
		// The client's own request is what failed, so the frame names that, not
		// the internal error type the request conversion reports for a failure
		// no client could have caused. Skip-retry is what keeps this rejection
		// out of channel health: ShouldDisableChannel and DecideRelayRetry both
		// stop on it before they read the error source, so a client input error
		// is not counted against the channel it landed on. The one visible
		// consequence is that the admin error log labels the source upstream
		// rather than local.
		return types.WithOpenAIError(types.OpenAIError{
			Message: err.Error(),
			Type:    "invalid_request_error",
			Code:    string(types.ErrorCodeConvertRequestFailed),
		}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
}
