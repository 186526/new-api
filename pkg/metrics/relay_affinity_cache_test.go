package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
)

func TestObserveMistralAffinityCacheAddsPromptAndCachedTokens(t *testing.T) {
	ObserveMistralAffinityCache("test-affinity-cache-key", 1000, 600)

	assert.Equal(t, 1000.0, testutil.ToFloat64(
		mistralAffinityPromptTokensTotal.WithLabelValues("test-affinity-cache-key"),
	))
	assert.Equal(t, 600.0, testutil.ToFloat64(
		mistralAffinityCachedTokensTotal.WithLabelValues("test-affinity-cache-key"),
	))
}

// A source that is unknown, a request without prompt tokens and a cache count
// above the prompt never make the hit rate exceed one.
func TestObserveMistralAffinityCacheIgnoresEmptyAndOverreportedCounts(t *testing.T) {
	ObserveMistralAffinityCache("", 1000, 600)
	ObserveMistralAffinityCache("test-affinity-cache-empty-prompt", 0, 0)
	ObserveMistralAffinityCache("test-affinity-cache-overreported", 100, 150)

	assert.Equal(t, 0.0, testutil.ToFloat64(
		mistralAffinityPromptTokensTotal.WithLabelValues(""),
	))
	assert.Equal(t, 0.0, testutil.ToFloat64(
		mistralAffinityPromptTokensTotal.WithLabelValues("test-affinity-cache-empty-prompt"),
	))
	assert.Equal(t, 100.0, testutil.ToFloat64(
		mistralAffinityPromptTokensTotal.WithLabelValues("test-affinity-cache-overreported"),
	))
	assert.Equal(t, 100.0, testutil.ToFloat64(
		mistralAffinityCachedTokensTotal.WithLabelValues("test-affinity-cache-overreported"),
	))
}

// Mistral caches a prefix only from 64 tokens, so a shorter request would
// count in the denominator without ever being able to hit.
func TestObserveMistralAffinityCacheIgnoresAPromptBelowTheCacheMinimum(t *testing.T) {
	ObserveMistralAffinityCache("test-affinity-cache-short", 63, 0)

	assert.Equal(t, 0.0, testutil.ToFloat64(
		mistralAffinityPromptTokensTotal.WithLabelValues("test-affinity-cache-short"),
	))
}
