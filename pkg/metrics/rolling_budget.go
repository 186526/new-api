package metrics

import "github.com/prometheus/client_golang/prometheus"

var rollingReview = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "newapi_rolling_budget_review", Help: "Unresolved rolling budget operations and held quota.",
}, []string{"unit"})

func ObserveRollingReview(count, quota int64) {
	rollingReview.WithLabelValues("operations").Set(float64(count))
	rollingReview.WithLabelValues("quota").Set(float64(quota))
}
