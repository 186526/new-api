package relay

import (
	"errors"
	"net/http"

	relaycommon "github.com/186526/new-api/relay/common"
	kitreasoning "github.com/186526/new-api/relaykit/relayconvert/reasoning"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

// clientInputErrorType names a request the relay could not carry because of
// what the client sent. OpenAI and Anthropic spell that condition with the same
// string, so one value serves the frame either client reads.
const clientInputErrorType = "invalid_request_error"

func newConvertRequestFailedError(c *gin.Context, info *relaycommon.RelayInfo, err error) *types.NewAPIError {
	var loss *types.ConversionLossError
	if errors.As(err, &loss) {
		info.RecordConversionDiagnostics(c, loss.Diagnostics)
		return types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if kitreasoning.IsClientError(err) {
		// The client's own request is what failed, so both frames name that:
		// an OpenAI client reads the type, and ToClaudeError writes the code
		// as the type. The code therefore has to be an Anthropic type too, not
		// convert_request_failed, or a Claude client would read a type
		// Anthropic does not define.
		//
		// Skip-retry is what keeps this rejection out of channel health:
		// ShouldDisableChannel and DecideRelayRetry both stop on it before they
		// read the error source, so a client input error is not counted against
		// the channel it landed on. The one visible consequence is that the
		// admin error log labels the source upstream rather than local.
		return types.WithOpenAIError(types.OpenAIError{
			Message: err.Error(),
			Type:    clientInputErrorType,
			Code:    clientInputErrorType,
		}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if service.IsMediaInputError(err) {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
}
