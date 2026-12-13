package helper

import (
	"errors"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A nil *types.NewAPIError stored in an error interface is not nil. Passing it
// to StreamResult must record a failure instead of dereferencing the nil
// pointer while converting it to an OpenAI error.
func TestStreamResult_Error_TypedNilAPIError(t *testing.T) {
	t.Parallel()
	status := relaycommon.NewStreamStatus()
	result := newStreamResult(status)
	var typedNil *types.NewAPIError

	require.NotPanics(t, func() { result.Error(typedNil) })

	assert.True(t, status.HasErrors())
	assert.True(t, status.ResponseFailed())
	assert.Equal(t, 1, status.TotalErrorCount())
}

func TestStreamResult_Stop_TypedNilAPIError(t *testing.T) {
	t.Parallel()
	status := relaycommon.NewStreamStatus()
	result := newStreamResult(status)
	var typedNil *types.NewAPIError

	require.NotPanics(t, func() { result.Stop(typedNil) })

	assert.True(t, result.IsStopped())
	assert.True(t, status.HasErrors())
	assert.True(t, status.ResponseFailed())
	assert.Equal(t, relaycommon.StreamEndReasonHandlerStop, status.EndReason())
}

func TestStreamResult_Error_StructuredAPIErrorStillRecorded(t *testing.T) {
	t.Parallel()
	status := relaycommon.NewStreamStatus()
	result := newStreamResult(status)

	result.Error(types.InitOpenAIError("invalid_api_key", 401))

	assert.True(t, status.ResponseFailed())
	assert.Equal(t, 1, status.TotalErrorCount())
	assert.Equal(t, "invalid_api_key", status.OutcomeSnapshot().ErrorCode)
	assert.Equal(t, 401, status.OutcomeSnapshot().ErrorStatus)
}

func TestStreamResult_Error_PlainErrorIsASoftError(t *testing.T) {
	t.Parallel()
	status := relaycommon.NewStreamStatus()
	result := newStreamResult(status)

	result.Error(errors.New("bad frame"))

	assert.True(t, status.HasErrors())
	assert.False(t, status.ResponseFailed())
	assert.Equal(t, relaycommon.StreamEndReasonNone, status.EndReason())
}
