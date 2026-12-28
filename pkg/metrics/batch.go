package metrics

import "github.com/prometheus/client_golang/prometheus"

var (
	batchReviewCount      = prometheus.NewGauge(prometheus.GaugeOpts{Name: "newapi_batch_review_count", Help: "Batches awaiting reconciliation."})
	batchReviewQuota      = prometheus.NewGauge(prometheus.GaugeOpts{Name: "newapi_batch_review_quota", Help: "Reserved quota on batches awaiting reconciliation."})
	batchOldest           = prometheus.NewGauge(prometheus.GaugeOpts{Name: "newapi_batch_review_oldest_seconds", Help: "Age of the oldest outstanding batch review."})
	batchDeliveryFailures = prometheus.NewCounter(prometheus.CounterOpts{Name: "newapi_batch_delivery_failures_total", Help: "Failed batch consume log delivery attempts."})
)

func registerBatchMetrics() {
	registry.MustRegister(batchReviewCount, batchReviewQuota, batchOldest, batchDeliveryFailures)
}

func ObserveBatchReview(count, quota, age int64) {
	batchReviewCount.Set(float64(count))
	batchReviewQuota.Set(float64(quota))
	batchOldest.Set(float64(age))
}

func ObserveBatchDeliveryFailure() {
	batchDeliveryFailures.Inc()
}
