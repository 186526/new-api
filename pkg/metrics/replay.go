package metrics

import "github.com/prometheus/client_golang/prometheus"

func replayGauge(name string) *prometheus.GaugeVec {
	return prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "newapi_replay_" + name, Help: "Replay storage " + name + ".",
	}, []string{"kind"})
}

var (
	replayEvents   = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "newapi_replay_events_total", Help: "Gateway recording and task outcomes."}, []string{"kind", "reason"})
	replayUsage    = replayGauge("used_bytes")
	replayLimit    = replayGauge("capacity_bytes")
	replayCount    = replayGauge("records")
	replayReserved = replayGauge("reserved_bytes")
)

func ObserveReplay(kind, reason string) {
	replayEvents.WithLabelValues(kind, reason).Inc()
}

func SetReplayCapacity(kind string, bytes, capacity, count, reserved int64) {
	replayUsage.WithLabelValues(kind).Set(float64(bytes))
	replayLimit.WithLabelValues(kind).Set(float64(capacity))
	replayCount.WithLabelValues(kind).Set(float64(count))
	replayReserved.WithLabelValues(kind).Set(float64(reserved))
}
