package perfmetrics

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

// TestObservationCountsSkipsSavingsForAnEvictionOnlyPass covers a request that
// retired images without rewriting a payload. It reports reason compressed so
// the eviction stays visible, but it has no saving to report: counting it as
// unknown savings would inflate that metric for every evicted request.
func TestObservationCountsSkipsSavingsForAnEvictionOnlyPass(t *testing.T) {
	evicted := observationCounts(relaycommon.RequestObservation{Image: &relaycommon.ImageCompressionMeta{
		Reason: "compressed", Evicted: 10,
	}})
	require.Zero(t, evicted.ImageSavingsUnknown)
	require.Zero(t, evicted.ImageSavingsSamples)

	// A pass that also rewrote payloads keeps the existing unknown-savings
	// accounting, because its saving simply was not observed.
	compressed := observationCounts(relaycommon.RequestObservation{Image: &relaycommon.ImageCompressionMeta{
		Reason: "compressed", Processed: 2, Evicted: 10,
	}})
	require.Equal(t, int64(1), compressed.ImageSavingsUnknown)

	// A compressed pass with observed savings already reports the samples and
	// must not regress either.
	observed := 400
	compressedWithSavings := observationCounts(relaycommon.RequestObservation{Image: &relaycommon.ImageCompressionMeta{
		Reason: "compressed", Processed: 2, OutboundSavedBytes: &observed,
	}})
	require.Zero(t, compressedWithSavings.ImageSavingsUnknown)
	require.Equal(t, int64(400), compressedWithSavings.ImageBytesSaved)
}
