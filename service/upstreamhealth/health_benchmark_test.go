package upstreamhealth

import (
	"testing"
	"time"

	"github.com/186526/new-api/setting/gatewaypolicy"
)

func BenchmarkHealthSummary(bench *testing.B) {
	previous := gatewaypolicy.Get()
	bench.Cleanup(func() { gatewaypolicy.Publish(previous) })
	now := time.Unix(1700000000, 0)
	var lane history
	for index := range latencyHistory {
		lane.add(observation{
			At:          now.Add(time.Duration(index-latencyHistory) * time.Second).UnixMicro(),
			Millis:      int64(100 + index%17),
			TokenMillis: float64(10 + index%7),
		})
	}
	for _, scenario := range []struct {
		name   string
		config string
	}{
		{"default", "{}"},
		{"ewma", `{"health_ewma":true}`},
	} {
		bench.Run(scenario.name, func(bench *testing.B) {
			policy, err := gatewaypolicy.Parse(scenario.config)
			if err != nil {
				bench.Fatal(err)
			}
			gatewaypolicy.Publish(policy)
			bench.ReportAllocs()
			for bench.Loop() {
				lane.summarize(now)
			}
		})
	}
}
