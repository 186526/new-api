package replay

import (
	"encoding/json"
	"slices"
)

// At most 16 probes. Rebuild the report so polling and final reads agree
// even for runs interrupted in the middle of a comparison.
func (run *Run) reportLive() {
	baselines := make(map[string]*Result)
	for index := range run.Results {
		result := &run.Results[index]
		if result.Warmup {
			continue
		}
		if result.ChannelID == run.BaselineChannelID {
			baselines[result.SnapshotID] = result
			continue
		}
		if baseline := baselines[result.SnapshotID]; baseline != nil {
			result.ChangedFields = compareFields(baseline.observations(), result.observations())
			changed := len(result.ChangedFields) != 0
			result.Changed = &changed
			result.TTFTDelta = latencyDelta(result.TTFTMillis, baseline.TTFTMillis)
		}
	}
	run.Channels = make([]ChannelReport, len(run.ChannelIDs))
	for index, id := range run.ChannelIDs {
		report := run.channelReport(id)
		if index > 0 {
			report.P50Delta = latencyDelta(report.P50, run.Channels[0].P50)
			report.P95Delta = latencyDelta(report.P95, run.Channels[0].P95)
		}
		run.Channels[index] = report
	}
}

func (result Result) observations() []byte {
	// Compare observations rather than identifiers or prior comparison output.
	result.ChannelID, result.ReservedQuota = 0, 0
	result.Changed, result.ChangedFields, result.TTFTDelta = nil, nil, nil
	body, _ := json.Marshal(result)
	return body
}

func latencyDelta(value, baseline *int64) *int64 {
	if value == nil || baseline == nil {
		return nil
	}
	delta := *value - *baseline
	return &delta
}

func (run *Run) channelReport(channelID int) ChannelReport {
	report := ChannelReport{ChannelID: channelID}
	var samples []int64
	for _, result := range run.Results {
		if result.Warmup || result.ChannelID != channelID {
			continue
		}
		report.Samples++
		report.ChangedFields = append(report.ChangedFields, result.ChangedFields...)
		if result.TTFTMillis != nil {
			samples = append(samples, *result.TTFTMillis)
		}
	}
	slices.Sort(report.ChangedFields)
	report.ChangedFields = slices.Compact(report.ChangedFields)
	if count := len(samples); count > 0 {
		slices.Sort(samples)
		report.TTFTCount = count
		report.Min, report.Max = &samples[0], &samples[count-1]
		// Nearest rank, including zero-millisecond first tokens.
		report.P50, report.P95 = &samples[(50*count-1)/100], &samples[(95*count-1)/100]
	}
	return report
}
