package dto

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatewayEnvelopeRoundTripAndContextBinding(t *testing.T) {
	sealed, err := SealGatewayEnvelope("secret", "carry", []byte(`{"v":1}`))
	require.NoError(t, err)
	assert.True(t, IsGatewayEnvelope(sealed))

	opened, err := OpenGatewayEnvelope("secret", "carry", sealed)
	require.NoError(t, err)
	assert.Equal(t, `{"v":1}`, string(opened))

	_, err = OpenGatewayEnvelope("secret", "other", sealed)
	require.Error(t, err)

	_, err = OpenGatewayEnvelope("different", "carry", sealed)
	require.Error(t, err)

	_, err = OpenGatewayEnvelope("secret", "carry", "plain-value")
	require.Error(t, err)
}
