package perfmetrics

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestObservationCountsCreditsRetainedAttemptWithFirstCompression(t *testing.T) {
	info := &relaycommon.RelayInfo{ImageCompression: &relaycommon.ImageCompressionMeta{
		Reason:             "retained",
		OutboundStatus:     "observed",
		OutboundCompressed: common.GetPointer(1),
		OutboundSavedBytes: common.GetPointer(456),
		Preprocessing:      &relaycommon.ImageCompressionWork{Processed: 1, SavedBytes: 456},
	}}
	counts := observationCounts(info.RequestObservation())
	require.Equal(t, model.PerfMetricObservation{
		ImagesPreprocessed:     1,
		ImagePreprocessingRuns: 1,
		ImagesCompressed:       1,
		ImageCountSamples:      1,
		ImageBytesSaved:        456,
		ImageSavingsSamples:    1,
	}, counts)
}
