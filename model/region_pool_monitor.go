package model

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/186526/new-api/common"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	"github.com/go-redis/redis/v8"
)

type RegionPoolSnapshot struct {
	Available   int
	Outstanding int
	Unreported  int
	Mismatches  []RegionMismatch
}

type RegionMismatch = appmetrics.RegionMismatch

type regionDifference struct {
	delta    int64
	reported int64
	epoch    string
	samples  int
}

type RegionPoolMonitor struct {
	region   string
	previous map[string]regionDifference
}

func NewRegionPoolMonitor(region string) *RegionPoolMonitor {
	return &RegionPoolMonitor{region: region}
}

func RegionPoolStats(region string) (map[string]RegionPoolSnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stats, _, err := readRegionPool(ctx, region)
	return stats, err
}

func readRegionPool(ctx context.Context, region string) (map[string]RegionPoolSnapshot, map[string]regionDifference, error) {
	stats := map[string]RegionPoolSnapshot{RegionSubjectUser: {}}
	subjects, err := regionPoolSubjects(ctx, region)
	if err != nil {
		return nil, nil, err
	}
	gaps := make(map[string]regionDifference)
	for _, subject := range subjects {
		kind, id := subject[0], subject[1]
		local, central, err := readRegionHashes(ctx, region, subject)
		if err != nil {
			return nil, nil, err
		}
		entry := stats[kind]
		difference := entry.addLease(local, central)
		stats[kind] = entry
		if kind == RegionSubjectUser && difference.delta != 0 {
			gaps[id] = difference
		}
	}
	return stats, gaps, nil
}

func readRegionHashes(ctx context.Context, region string, subject [2]string) (map[string]string, map[string]string, error) {
	var local, central *redis.StringStringMapCmd
	_, err := common.RDB.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		local = pipe.HGetAll(ctx, regionSubjectKey(region, subject[0], subject[1]))
		central = pipe.HGetAll(ctx, poolRegionKey(region, subject[0], subject[1]))
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return local.Val(), central.Val(), nil
}

func (snapshot *RegionPoolSnapshot) addLease(local, central map[string]string) regionDifference {
	available, availableErr := strconv.Atoi(local["Available"])
	total, spentErr := strconv.Atoi(local["TotalSpent"])
	last, lastErr := strconv.Atoi(local["LastReported"])
	granted, grantErr := strconv.Atoi(central["Granted"])
	reported, reportErr := strconv.Atoi(central["Reported"])
	snapshot.Available += available
	snapshot.Outstanding += granted - reported
	snapshot.Unreported += total - last
	if local["Revoked"] == "1" || availableErr != nil || spentErr != nil || lastErr != nil || grantErr != nil {
		return regionDifference{}
	}
	if _, present := central["Reported"]; present && reportErr != nil {
		return regionDifference{}
	}
	return regionDifference{
		delta: int64(granted - reported - available - (total - last)), reported: int64(reported), epoch: local["Epoch"],
	}
}

const regionMismatchSamples = 3

func (monitor *RegionPoolMonitor) Snapshot(ctx context.Context) (map[string]RegionPoolSnapshot, error) {
	stats, gaps, err := readRegionPool(ctx, monitor.region)
	if err != nil {
		monitor.previous = nil
		return nil, err
	}
	if len(gaps) > 0 {
		if err := monitor.excludePending(ctx, gaps); err != nil {
			monitor.previous = nil
			return stats, err
		}
	}
	persistent := monitor.track(gaps)
	if len(persistent) > 0 {
		entry := stats[RegionSubjectUser]
		entry.Mismatches, err = monitor.summarize(ctx, persistent)
		if err != nil {
			monitor.previous = nil
			return stats, err
		}
		stats[RegionSubjectUser] = entry
	}
	return stats, nil
}

func (monitor *RegionPoolMonitor) excludePending(ctx context.Context, gaps map[string]regionDifference) error {
	var cursor uint64
	for {
		entries, next, err := common.RDB.HScan(ctx, regionPendingKey(monitor.region), cursor, "*", 128).Result()
		if err != nil {
			return err
		}
		for index := 0; index < len(entries); index += 2 {
			report, ok := parsePendingRegionField(monitor.region, entries[index], entries[index+1])
			if !ok {
				return errors.New("invalid pending region report")
			}
			if report.SubjectType == RegionSubjectUser {
				delete(gaps, report.SubjectID)
			}
		}
		if next == 0 || len(gaps) == 0 {
			return nil
		}
		cursor = next
	}
}

func (monitor *RegionPoolMonitor) track(gaps map[string]regionDifference) []string {
	var persistent []string
	for id, gap := range gaps {
		gap.samples = 1
		if prev, exists := monitor.previous[id]; exists && prev.epoch == gap.epoch && (prev.delta > 0) == (gap.delta > 0) {
			gap.samples = min(regionMismatchSamples, prev.samples+1)
		}
		gaps[id] = gap
		if gap.samples == regionMismatchSamples {
			persistent = append(persistent, id)
		}
	}
	monitor.previous = gaps
	return persistent
}

type regionEventTotals struct {
	SubjectID string
	Sequences int64
	LastSeq   int64
	Recorded  int64
	Applied   int64
}

func (monitor *RegionPoolMonitor) eventTotals(ctx context.Context, ids []string) (map[string]regionEventTotals, error) {
	var rows []regionEventTotals
	err := DB.WithContext(ctx).Model(&RegionQuotaEvent{}).
		Select("subject_id, COUNT(*) AS sequences, MAX(seq) AS last_seq, SUM(delta) AS recorded, SUM(CASE WHEN applied_at > 0 THEN delta ELSE 0 END) AS applied").
		Where("region = ? AND subject_type = ? AND subject_id IN ?", monitor.region, RegionSubjectUser, ids).
		Group("subject_id").Scan(&rows).Error
	result := make(map[string]regionEventTotals, len(rows))
	for _, row := range rows {
		result[row.SubjectID] = row
	}
	return result, err
}

func (events regionEventTotals) reason(seq int64, gap regionDifference) string {
	if seq <= 0 || seq < events.LastSeq {
		return "unresolved"
	}
	if events.Sequences < seq && events.Recorded == gap.reported {
		return "missing_event"
	}
	if events.Recorded-gap.reported != gap.delta || events.LastSeq != seq {
		return "unresolved"
	}
	if events.Applied == events.Recorded {
		return "applied"
	}
	return "recorded"
}

func (monitor *RegionPoolMonitor) summarize(ctx context.Context, ids []string) ([]RegionMismatch, error) {
	var result []RegionMismatch
	for len(ids) > 0 {
		batch := ids[:min(len(ids), 128)]
		ids = ids[len(batch):]
		events, err := monitor.eventTotals(ctx, batch)
		if err != nil {
			return nil, err
		}
		keys := make([]string, len(batch))
		for index, id := range batch {
			keys[index] = regionSubjectSeqKey(monitor.region, RegionSubjectUser, id)
		}
		values, err := common.RDB.MGet(ctx, keys...).Result()
		if err != nil {
			return nil, err
		}
		for index, value := range values {
			id := batch[index]
			seqText, _ := value.(string)
			seq, _ := strconv.ParseInt(seqText, 10, 64)
			gap := monitor.previous[id]
			result = addRegionMismatch(result, events[id].reason(seq, gap), gap.delta)
		}
	}
	return result, nil
}

func addRegionMismatch(result []RegionMismatch, reason string, delta int64) []RegionMismatch {
	direction := "central_higher"
	if delta < 0 {
		direction = "local_higher"
		delta = -delta
	}
	for index := range result {
		if result[index].Reason == reason && result[index].Direction == direction {
			result[index].Quota += delta
			result[index].Subjects++
			return result
		}
	}
	return append(result, RegionMismatch{Reason: reason, Direction: direction, Quota: delta, Subjects: 1})
}
