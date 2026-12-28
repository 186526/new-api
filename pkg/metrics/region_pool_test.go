package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestRegionDiagnosticsClearStaleSamples(t *testing.T) {
	previous := enabled.Swap(true)
	labels := prometheus.Labels{"region": "test"}
	t.Cleanup(func() {
		enabled.Store(previous)
		regionZeroGrants.DeletePartialMatch(labels)
		regionCheckSuccess.DeletePartialMatch(labels)
		regionMismatchQuota.DeletePartialMatch(labels)
		regionMismatchSubjects.DeletePartialMatch(labels)
	})
	ObserveRegionZeroGrant("test", "user", "no_headroom")
	require.Equal(t, 1.0, testutil.ToFloat64(regionZeroGrants.WithLabelValues("test", "user", "no_headroom")))
	SetRegionCheckSuccess("test", true)
	SetRegionMismatches("test", "user", []RegionMismatch{
		{Reason: "missing_event", Direction: "central_higher", Subjects: 2, Quota: 13},
		{Reason: "recorded", Direction: "local_higher", Subjects: 1, Quota: 8},
	})
	require.Equal(t, 2.0, testutil.ToFloat64(regionMismatchSubjects.WithLabelValues("test", "user", "missing_event", "central_higher")))
	require.Equal(t, 8.0, testutil.ToFloat64(regionMismatchQuota.WithLabelValues("test", "user", "recorded", "local_higher")))
	SetRegionMismatches("test", "user", nil)
	require.Zero(t, testutil.ToFloat64(regionMismatchSubjects.WithLabelValues("test", "user", "missing_event", "central_higher")))
	SetRegionCheckSuccess("test", false)
	require.Zero(t, testutil.ToFloat64(regionCheckSuccess.WithLabelValues("test")))
	require.Zero(t, regionMismatchSubjects.DeletePartialMatch(labels))
	require.Zero(t, regionMismatchQuota.DeletePartialMatch(labels))
}
