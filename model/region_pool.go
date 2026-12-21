package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	appmetrics "github.com/QuantumNous/new-api/pkg/metrics"

	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Per-region quota leases.
//
// A relay instance never touches the central balance directly. The admin cuts
// a lease out of a subject's central balance and hands it to one region; the
// region spends only from that lease and reports the net spend back. The admin
// guarantees that the sum of all outstanding leases never exceeds the central
// balance, so regions cannot jointly overdraw an account.
//
// Region-side state lives in one hash per subject:
//
//	Available    quota the region may still spend
//	TotalSpent   monotonic net spend (pre-consume adds, refunds subtract)
//	LastReported TotalSpent at the last successful report
//	Granted      lease total the region has been granted
//	Epoch        lease generation, bumped when the admin claws the lease back
//	Revoked      1 between a claw-back and the next grant; a refund lowers
//	             TotalSpent but returns nothing to Available while it is set
//
// The hash must not expire while TotalSpent differs from LastReported, or the
// unreported spend would be lost with the key.

const (
	RegionSubjectUser  = "user"
	RegionSubjectToken = "token"
)

var ErrRegionLeaseUnavailable = errors.New("region quota lease unavailable")

// regionLeaseRequest pulls a fresh lease from the admin. It is installed by
// the service layer, which owns the HTTP client, to keep model free of relay
// dependencies.
var regionLeaseRequest func(subjectType string, subjectID string) error

// SetRegionLeaseRequest installs the on-demand lease fetcher.
func SetRegionLeaseRequest(fn func(subjectType string, subjectID string) error) {
	regionLeaseRequest = fn
}

// regionLeaseRequestLocks coalesces concurrent top-up requests per subject.
// Callers that lose the race wait for the in-flight request instead of
// failing, because the winner's grant is exactly the quota they need.
var regionLeaseRequestLocks sync.Map

func regionSubjectKey(region string, subjectType string, subjectID string) string {
	return fmt.Sprintf("region:%s:%s:%s", region, subjectType, subjectID)
}

func regionSubjectSeqKey(region string, subjectType string, subjectID string) string {
	return regionSubjectKey(region, subjectType, subjectID) + ":seq"
}

func poolRegionKey(region string, subjectType string, subjectID string) string {
	return fmt.Sprintf("pool:region:%s:%s:%s", region, subjectType, subjectID)
}

func poolOutstandingKey(subjectType string, subjectID string) string {
	return fmt.Sprintf("pool:%s:%s:outstanding", subjectType, subjectID)
}

// RegionConfigured reports whether this process serves the region endpoints.
// The admin answers lease requests and folds reported spend back; a relay
// instance spends from its lease.
func RegionConfigured() bool {
	return common.RegionLeaseEnabled && common.Region != "" && common.RedisEnabled
}

// RegionEnabled reports whether this process spends from region leases, which
// only a relay instance does. The admin must keep changing the central balance
// directly: a top-up there is not a regional spend.
func RegionEnabled() bool {
	return common.RunsRelay() && RegionConfigured()
}

func regionTokenSubjectID(key string) string {
	return common.GenerateHMAC(key)
}

// regionSpendScript applies a net spend delta. A positive delta is a charge
// that may not exceed the remaining lease; a negative delta returns quota to
// Available as well as lowering TotalSpent, so an upstream refund, a cancelled
// request or an over-reserve hands the quota back to the next request. Without
// the Available half, every refund permanently shrank that region's lease until
// ErrRegionLeaseUnavailable refused every request in it.
//
// A refund restores quota to Available, bounded so it cannot mint any:
//
//   - never more than TotalSpent, so the counter cannot go negative and a
//     replayed refund cannot credit the central balance for spend that never
//     happened;
//   - never more than Granted - Available, so a region never holds more than the
//     lease it was granted.
//
// A revoked lease is the exception: `regionRevokeScript` sets Available to zero
// and Granted to LastReported, so Granted - Available is the region's historical
// spend, not space it may refill. Refilling it would hand back quota the admin
// already reclaimed and may have granted elsewhere. The Revoked flag records the
// claw-back, and a refund on a revoked lease lowers TotalSpent alone so the next
// report still credits the central balance; the next grant clears the flag.
//
// TotalSpent always falls by the whole refund (capped only at TotalSpent);
// Available rises by at most the Granted room. A refund past that room therefore
// lowers TotalSpent alone, and the next report carries it to the admin, which
// credits the central balance for the whole amount while the region's lease stays
// inside its grant.
const regionSpendScript = `
if redis.call('HEXISTS', KEYS[1], 'Available') == 0 then
  return -1
end
local delta = tonumber(ARGV[1])
if delta > 0 then
  local available = tonumber(redis.call('HGET', KEYS[1], 'Available'))
  if available == nil or available < delta then
    return 0
  end
  redis.call('HINCRBY', KEYS[1], 'Available', -delta)
elseif delta < 0 then
  local total = tonumber(redis.call('HGET', KEYS[1], 'TotalSpent') or '0')
  local granted = tonumber(redis.call('HGET', KEYS[1], 'Granted') or '0')
  local available = tonumber(redis.call('HGET', KEYS[1], 'Available') or '0')
  local refund = -delta
  if refund > total then
    refund = total
  end
  if refund < 0 then
    refund = 0
  end
  local room = 0
  if tonumber(redis.call('HGET', KEYS[1], 'Revoked') or '0') == 0 then
    room = granted - available
    if room > refund then
      room = refund
    end
  end
  if room > 0 then
    redis.call('HINCRBY', KEYS[1], 'Available', room)
  end
  delta = -refund
end
redis.call('HINCRBY', KEYS[1], 'TotalSpent', delta)
redis.call('SADD', KEYS[2], ARGV[2])
redis.call('SADD', KEYS[3], ARGV[2])
return 1`

// regionReportScript snapshots the unreported spend under a fresh sequence
// number. The sequence lives in its own key so that rebuilding the balance
// hash cannot rewind it.
const regionReportScript = `
if redis.call('HEXISTS', KEYS[1], 'TotalSpent') == 0 then
  return {-1, 0, 0}
end
local total = tonumber(redis.call('HGET', KEYS[1], 'TotalSpent'))
local reported = tonumber(redis.call('HGET', KEYS[1], 'LastReported') or '0')
local delta = total - reported
if delta == 0 then
  return {0, 0, 0}
end
local seq = redis.call('INCR', KEYS[2])
redis.call('HSET', KEYS[1], 'LastReported', total)
return {1, delta, seq}`

const regionAckScript = `
if redis.call('HEXISTS', KEYS[1], 'TotalSpent') == 0 then
  return 0
end
local total = tonumber(redis.call('HGET', KEYS[1], 'TotalSpent'))
local reported = tonumber(redis.call('HGET', KEYS[1], 'LastReported') or '0')
if total == reported then
  redis.call('EXPIRE', KEYS[1], ARGV[1])
end
return 1`

// regionGrantScript raises a subject's lease for a granted chunk. A hash that
// does not exist yet is written whole: spending and reporting both read fields
// that a partial hash would leave missing, and a hash carrying only the field
// being incremented would freeze that subject's report path for good. Granted
// mirrors the pool key's cumulative grant, so a claw-back that computes
// Granted - LastReported never reads a lease larger than it granted. Two grants
// can reach this script out of order, so the larger total wins; the pool key is
// monotonic and a smaller value would rewind the mirror.
//
// A grant is the moment the region holds a lease again, so it clears Revoked:
// leaving the flag set would make the region refuse every refund for the rest of
// its life.
const regionGrantScript = `
if redis.call('EXISTS', KEYS[1]) == 0 then
  redis.call('HSET', KEYS[1], 'Available', 0, 'TotalSpent', 0, 'LastReported', 0,
    'Granted', 0, 'Epoch', 0, 'Revoked', 0)
end
redis.call('HSET', KEYS[1], 'Revoked', 0)
redis.call('HINCRBY', KEYS[1], 'Available', tonumber(ARGV[1]))
local cumulative = tonumber(ARGV[2])
local known = tonumber(redis.call('HGET', KEYS[1], 'Granted') or '0')
if cumulative > known then
  redis.call('HSET', KEYS[1], 'Granted', cumulative)
end
return 1`

// regionHydrateScript returns the quota a region may still spend, installing or
// completing the region hash as needed. A hash that carries Available but not
// TotalSpent was written by an older grant path; the report script skips such a
// hash, so its spend would never reach the central balance. Completing it keeps
// that spend reportable instead of freezing the subject. Unreported spend keeps
// the hash alive without a TTL.
const regionHydrateScript = `
if redis.call('EXISTS', KEYS[1]) == 0 then
  redis.call('HSET', KEYS[1], 'Available', ARGV[1], 'TotalSpent', 0, 'LastReported', 0,
    'Granted', ARGV[2], 'Epoch', ARGV[3], 'Revoked', 0)
  if ARGV[4] ~= '0' then
    redis.call('EXPIRE', KEYS[1], ARGV[4])
  end
  return tonumber(ARGV[1])
end
if redis.call('HEXISTS', KEYS[1], 'TotalSpent') == 0 then
  redis.call('HSET', KEYS[1], 'TotalSpent', 0, 'LastReported', 0)
  if redis.call('HEXISTS', KEYS[1], 'Granted') == 0 then
    redis.call('HSET', KEYS[1], 'Granted', ARGV[2])
  end
  if redis.call('HEXISTS', KEYS[1], 'Epoch') == 0 then
    redis.call('HSET', KEYS[1], 'Epoch', ARGV[3])
  end
end
return tonumber(redis.call('HGET', KEYS[1], 'Available') or '0')`

// regionRevokeScript zeroes the remaining lease and records the claw-back. The
// returned amount is what the admin reclaims: Granted minus LastReported, since
// reported spend already left the lease. Revoked makes the refund path in
// `regionSpendScript` stop refilling Available, because the arithmetic that
// normally bounds a refund no longer describes a live lease.
const regionRevokeScript = `
local epoch = tonumber(redis.call('HGET', KEYS[1], 'Epoch') or '0')
if epoch >= tonumber(ARGV[1]) then
  return 0
end
local granted = tonumber(redis.call('HGET', KEYS[1], 'Granted') or '0')
local reported = tonumber(redis.call('HGET', KEYS[1], 'LastReported') or '0')
local returned = granted - reported
redis.call('HSET', KEYS[1], 'Available', 0, 'Granted', reported, 'Epoch', ARGV[1], 'Revoked', 1)
return returned`

func cacheRegionSpend(subjectKey string, delta int64, member string) (cacheQuotaResult, error) {
	result, err := common.RDB.Eval(context.Background(), regionSpendScript,
		[]string{subjectKey, regionDirtyKey(common.Region), regionActiveKey(common.Region)}, delta, member).Int()
	return quotaResultFromLua(result, err)
}

func regionDirtyKey(region string) string {
	return fmt.Sprintf("region:%s:dirty", region)
}

func regionActiveKey(region string) string {
	return fmt.Sprintf("region:%s:active", region)
}

func regionPendingKey(region string) string {
	return fmt.Sprintf("region:%s:pending", region)
}

func regionMember(subjectType string, subjectID string) string {
	return subjectType + ":" + subjectID
}

// RegionSubjects returns the subjects that spent quota in this region, so the
// region can report what it owes and the dashboard can aggregate its leases.
func RegionSubjects(region string) ([][2]string, error) {
	return regionSubjectSet(regionActiveKey(region))
}

// RegionDirtySubjects returns the subjects whose lease needs a top-up. A grant
// writes the member here; spending alone does not.
func RegionDirtySubjects(region string) ([][2]string, error) {
	return regionSubjectSet(regionDirtyKey(region))
}

func regionSubjectSet(key string) ([][2]string, error) {
	members, err := common.RDB.SMembers(context.Background(), key).Result()
	if err != nil {
		return nil, err
	}
	return splitRegionMembers(members), nil
}

// regionPoolSubjects unions the active and dirty sets: a subject that only
// holds a lease has no spend to report but still counts towards the region's
// available and outstanding totals.
func regionPoolSubjects(region string) ([][2]string, error) {
	ctx := context.Background()
	active, err := common.RDB.SMembers(ctx, regionActiveKey(region)).Result()
	if err != nil {
		return nil, err
	}
	dirty, err := common.RDB.SMembers(ctx, regionDirtyKey(region)).Result()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(active)+len(dirty))
	members := make([]string, 0, len(active)+len(dirty))
	for _, set := range [][]string{active, dirty} {
		for _, member := range set {
			if _, ok := seen[member]; ok {
				continue
			}
			seen[member] = struct{}{}
			members = append(members, member)
		}
	}
	return splitRegionMembers(members), nil
}

func splitRegionMembers(members []string) [][2]string {
	subjects := make([][2]string, 0, len(members))
	for _, member := range members {
		subjectType, subjectID, ok := strings.Cut(member, ":")
		if !ok {
			continue
		}
		subjects = append(subjects, [2]string{subjectType, subjectID})
	}
	return subjects
}

// regionLeaseAvailable returns the quota a region may still spend for a
// subject, installing or completing the region hash when it is missing fields
// that spending or reporting read.
func regionLeaseAvailable(subjectType string, subjectID string) (int, error) {
	subjectKey := regionSubjectKey(common.Region, subjectType, subjectID)
	granted, reported, epoch, err := readRegionLease(subjectType, subjectID)
	if err != nil {
		return 0, err
	}
	fallback := max(0, granted-reported)
	ttl := strconv.Itoa(userCacheTTLSeconds())
	available, err := common.RDB.Eval(context.Background(), regionHydrateScript, []string{subjectKey},
		fallback, granted, epoch, ttl).Int()
	if err != nil {
		return 0, err
	}
	return available, nil
}

// readRegionLease reads the lease the admin holds for this region.
func readRegionLease(subjectType string, subjectID string) (granted int, reported int, epoch int64, err error) {
	values, err := common.RDB.HGetAll(context.Background(), poolRegionKey(common.Region, subjectType, subjectID)).Result()
	if err != nil {
		return 0, 0, 0, err
	}
	granted, _ = strconv.Atoi(values["Granted"])
	reported, _ = strconv.Atoi(values["Reported"])
	epoch, _ = strconv.ParseInt(values["Epoch"], 10, 64)
	return granted, reported, epoch, nil
}

// spendRegionLease charges the region lease. A positive delta needs enough
// remaining lease; a negative delta returns quota.
func spendRegionLease(subjectType string, subjectID string, delta int64) error {
	if delta == 0 {
		return nil
	}
	subjectKey := regionSubjectKey(common.Region, subjectType, subjectID)
	member := regionMember(subjectType, subjectID)
	result, err := cacheRegionSpend(subjectKey, delta, member)
	if err != nil {
		return err
	}
	if result == cacheQuotaMiss {
		if _, err := regionLeaseAvailable(subjectType, subjectID); err != nil {
			return err
		}
		if result, err = cacheRegionSpend(subjectKey, delta, member); err != nil {
			return err
		}
	}
	if result == cacheQuotaInsufficient && delta > 0 {
		appmetrics.ObserveRegionLeaseExhausted(common.Region, subjectType)
		if err := requestRegionLease(subjectType, subjectID); err != nil {
			return err
		}
		result, err = cacheRegionSpend(subjectKey, delta, member)
		if err != nil {
			return err
		}
	}
	if result != cacheQuotaOK {
		return ErrRegionLeaseUnavailable
	}
	return nil
}

// requestRegionLease asks the admin for more quota. Concurrent requests for the
// same subject share one round trip.
func requestRegionLease(subjectType string, subjectID string) error {
	if regionLeaseRequest == nil {
		return ErrRegionLeaseUnavailable
	}
	key := subjectType + ":" + subjectID
	done := make(chan struct{})
	if actual, loaded := regionLeaseRequestLocks.LoadOrStore(key, done); loaded {
		<-actual.(chan struct{})
		return nil
	}
	defer func() {
		regionLeaseRequestLocks.Delete(key)
		close(done)
	}()
	return regionLeaseRequest(subjectType, subjectID)
}

// RegionReport is one batch of spend a region owes the admin.
type RegionReport struct {
	Region      string
	SubjectType string
	SubjectID   string
	Seq         int64
	Delta       int64
}

func NextRegionReport(region string, subjectType string, subjectID string) (*RegionReport, error) {
	values, err := common.RDB.Eval(context.Background(), regionReportScript,
		[]string{regionSubjectKey(region, subjectType, subjectID), regionSubjectSeqKey(region, subjectType, subjectID)}).Slice()
	if err != nil {
		return nil, err
	}
	if len(values) != 3 {
		return nil, fmt.Errorf("unexpected region report reply: %v", values)
	}
	status, _ := values[0].(int64)
	if status != 1 {
		return nil, nil
	}
	delta, _ := values[1].(int64)
	seq, _ := values[2].(int64)
	return &RegionReport{Region: region, SubjectType: subjectType, SubjectID: subjectID, Seq: seq, Delta: delta}, nil
}

// ackRegionReport restores the idle TTL once every delta has been reported.
func ackRegionReport(region string, subjectType string, subjectID string) {
	if _, err := common.RDB.Eval(context.Background(), regionAckScript,
		[]string{regionSubjectKey(region, subjectType, subjectID)}, userCacheTTLSeconds()).Int(); err != nil {
		common.SysLog(common.LogText("failed to refresh region lease TTL: %s", err.Error()))
	}
}

// RegionQuotaEvent is the durable record of one reported batch. The unique key
// makes a retried report idempotent; AppliedAt records when the batch was folded
// into the central balance, so a re-delivered batch is recognised even after it
// has been applied.
type RegionQuotaEvent struct {
	Id          int    `json:"id" gorm:"primaryKey"`
	Region      string `json:"region" gorm:"size:64;uniqueIndex:idx_region_event,priority:1"`
	SubjectType string `json:"subject_type" gorm:"size:16;uniqueIndex:idx_region_event,priority:2"`
	SubjectID   string `json:"subject_id" gorm:"size:128;uniqueIndex:idx_region_event,priority:3"`
	Seq         int64  `json:"seq" gorm:"uniqueIndex:idx_region_event,priority:4"`
	Delta       int64  `json:"delta"`
	CreatedAt   int64  `json:"created_at" gorm:"index"`
	AppliedAt   int64  `json:"applied_at" gorm:"not null;default:0;index"`
}

func (RegionQuotaEvent) TableName() string {
	return "region_quota_events"
}

// ReportRegionBatch reports one batch to the admin: the event lands in the
// database first, then the central lease's reported total moves. A crash
// between the two only makes the next grant read a stale reported total, which
// the periodic reconciliation repairs. The insert is the only place a batch
// becomes durable, so only an insert that actually added a row may move the
// reported total; a retried batch is ignored.
func ReportRegionBatch(region string, subjectType string, subjectID string, seq int64, delta int64) error {
	report := &RegionReport{Region: region, SubjectType: subjectType, SubjectID: subjectID, Seq: seq, Delta: delta}
	inserted, err := persistRegionReport(report)
	if err != nil {
		return err
	}
	if !inserted {
		return nil
	}
	appmetrics.ObserveRegionReport(region, subjectType, delta)
	return common.RDB.HIncrBy(context.Background(),
		poolRegionKey(region, subjectType, subjectID), "Reported", delta).Err()
}

func persistRegionReport(report *RegionReport) (bool, error) {
	result := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&RegionQuotaEvent{
		Region:      report.Region,
		SubjectType: report.SubjectType,
		SubjectID:   report.SubjectID,
		Seq:         report.Seq,
		Delta:       report.Delta,
		CreatedAt:   common.GetTimestamp(),
	})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ApplyRegionEvents folds reported events into the central balance. An event is
// marked applied in the same transaction that moves the balance, so a batch can
// only be folded once; the row is kept because a region re-delivers batches
// whose acknowledgement it never saw, and the stored row is what makes that
// retry a no-op instead of a second charge.
func ApplyRegionEvents(limit int) (int, error) {
	var events []RegionQuotaEvent
	if err := DB.Where("applied_at = 0").Order("id asc").Limit(limit).Find(&events).Error; err != nil {
		return 0, err
	}
	applied := 0
	for _, event := range events {
		folded, err := applyRegionEvent(event)
		if err != nil {
			return applied, err
		}
		if folded {
			applied++
		}
	}
	return applied, nil
}

func applyRegionEvent(event RegionQuotaEvent) (bool, error) {
	folded := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		mark := tx.Model(&RegionQuotaEvent{}).
			Where("id = ? AND applied_at = 0", event.Id).
			UpdateColumn("applied_at", common.GetTimestamp())
		if mark.Error != nil {
			return mark.Error
		}
		if mark.RowsAffected == 0 {
			return nil
		}
		folded = true
		if event.Delta == 0 {
			return nil
		}
		switch event.SubjectType {
		case RegionSubjectUser:
			id, err := strconv.Atoi(event.SubjectID)
			if err != nil {
				return err
			}
			return tx.Model(&User{}).Where("id = ?", id).
				Update("quota", gorm.Expr("quota - ?", event.Delta)).Error
		}
		return nil
	})
	return folded, err
}

// revokeRegionLease zeroes a region's remaining lease and returns the unused
// part so the admin can hand it to another region or back to the balance.
func revokeRegionLease(region string, subjectType string, subjectID string, epoch int64) (int64, error) {
	returned, err := common.RDB.Eval(context.Background(), regionRevokeScript,
		[]string{regionSubjectKey(region, subjectType, subjectID)}, epoch).Int64()
	if err != nil {
		return 0, err
	}
	if returned == 0 {
		return 0, nil
	}
	if err := common.RDB.HIncrBy(context.Background(), poolOutstandingKey(subjectType, subjectID), "Total", -returned).Err(); err != nil {
		return 0, err
	}
	return returned, nil
}

// grantLeaseScript raises the subject's outstanding total only when the new
// lease still fits under the central balance. Doing the check and the
// increment in one script keeps two admins from granting the same free quota.
//
// The total the script reads is written by reconcileRegionOutstanding just
// before this call, so it is the leases' own record rather than a counter kept
// by hand.
const grantLeaseScript = `
local outstanding = tonumber(redis.call('HGET', KEYS[1], 'Total') or '0')
local balance = tonumber(ARGV[1])
local amount = tonumber(ARGV[2])
local free = balance - outstanding
if free <= 0 then
  return 0
end
if amount > free then
  amount = free
end
redis.call('HINCRBY', KEYS[1], 'Total', amount)
return amount`

// reconcileRegionOutstanding rewrites the subject's outstanding total from the
// leases it actually holds: the sum over every region of Granted − Reported.
//
// The total is the guard a grant checks against the wallet balance, so it has
// to equal what is leased out. It was a counter that only grants raised:
// ReportRegionBatch moved Reported and the wallet, and nothing lowered the
// total, so every reported spend narrowed the free room twice. Once the sum
// of reported spend passed the wallet, the room went negative and the admin
// refused every top-up for good — a user whose wallet still held quota could
// only be answered with "insufficient quota". Deriving the total from the
// leases makes a reported batch narrow the room exactly once, and repairs a
// total a previous build inflated.
//
// A report applied between this read and the grant that follows it leaves the
// total briefly too high, which refuses a grant that would have fit; the next
// grant reads the corrected state.
func reconcileRegionOutstanding(subjectType string, subjectID string) (int, error) {
	regions, err := KnownRegions()
	if err != nil {
		return 0, err
	}
	ctx := context.Background()
	held := 0
	for _, region := range regions {
		values, err := common.RDB.HGetAll(ctx, poolRegionKey(region, subjectType, subjectID)).Result()
		if err != nil {
			return 0, err
		}
		granted, _ := strconv.Atoi(values["Granted"])
		reported, _ := strconv.Atoi(values["Reported"])
		if outstanding := granted - reported; outstanding > 0 {
			held += outstanding
		}
	}
	if err := common.RDB.HSet(ctx, poolOutstandingKey(subjectType, subjectID), "Total", held).Err(); err != nil {
		return 0, err
	}
	return held, nil
}

// GrantRegionLease moves quota from a subject's central balance into a
// region's lease. It refuses to grant more than the central balance minus
// every outstanding lease, so regions cannot jointly overdraw the account.
func GrantRegionLease(region string, subjectType string, subjectID string, amount int) (int, error) {
	if amount <= 0 {
		return 0, nil
	}
	balance, err := regionSubjectCentralBalance(subjectType, subjectID)
	if err != nil {
		return 0, err
	}
	if _, err := reconcileRegionOutstanding(subjectType, subjectID); err != nil {
		return 0, err
	}
	ctx := context.Background()
	outstandingKey := poolOutstandingKey(subjectType, subjectID)
	granted, err := common.RDB.Eval(ctx, grantLeaseScript, []string{outstandingKey}, balance, amount).Int()
	if err != nil {
		return 0, err
	}
	if granted <= 0 {
		return 0, nil
	}
	appmetrics.ObserveRegionLeaseGrant(region, subjectType, granted)
	// Track the subject and the region so the admin can top the lease up again.
	if err := common.RDB.SAdd(ctx, regionDirtyKey(region), regionMember(subjectType, subjectID)).Err(); err != nil {
		common.RDB.HIncrBy(ctx, outstandingKey, "Total", -int64(granted))
		return 0, err
	}
	if err := RegisterRegion(region); err != nil {
		common.RDB.HIncrBy(ctx, outstandingKey, "Total", -int64(granted))
		return 0, err
	}
	leaseKey := poolRegionKey(region, subjectType, subjectID)
	cumulative, err := common.RDB.HIncrBy(ctx, leaseKey, "Granted", int64(granted)).Result()
	if err != nil {
		common.RDB.HIncrBy(ctx, outstandingKey, "Total", -int64(granted))
		return 0, err
	}
	if err := common.RDB.Eval(ctx, regionGrantScript,
		[]string{regionSubjectKey(region, subjectType, subjectID)}, granted, cumulative).Err(); err != nil {
		common.RDB.HIncrBy(ctx, outstandingKey, "Total", -int64(granted))
		common.RDB.HIncrBy(ctx, leaseKey, "Granted", -int64(granted))
		return 0, err
	}
	return granted, nil
}

func regionSubjectCentralBalance(subjectType string, subjectID string) (int, error) {
	switch subjectType {
	case RegionSubjectUser:
		id, err := strconv.Atoi(subjectID)
		if err != nil {
			return 0, err
		}
		var quota int
		err = DB.Model(&User{}).Where("id = ?", id).Select("quota").Scan(&quota).Error
		return quota, err
	}
	return 0, fmt.Errorf("unknown region subject type %q", subjectType)
}

// SavePendingRegionReport stores a batch whose delivery is not acknowledged
// yet, so a restart cannot lose it. The field carries the batch's sequence
// number, because every relay replica in a region runs its own report loop:
// one field per subject let a replica's newer batch overwrite spend another
// replica had already snapshotted but not yet delivered, and that spend could
// never be reported again — its LastReported had already moved.
func SavePendingRegionReport(report *RegionReport) error {
	value := fmt.Sprintf("%d", report.Delta)
	return common.RDB.HSet(context.Background(), regionPendingKey(report.Region),
		pendingRegionField(report.SubjectType, report.SubjectID, report.Seq), value).Err()
}

// pendingRegionField addresses one batch. The seq is part of the field so two
// replicas' batches for the same subject are distinct entries and clearing one
// leaves the other alone.
func pendingRegionField(subjectType string, subjectID string, seq int64) string {
	return fmt.Sprintf("%s:%d", regionMember(subjectType, subjectID), seq)
}

// PendingRegionReports lists batches still owed to the admin.
func PendingRegionReports(region string) ([]RegionReport, error) {
	entries, err := common.RDB.HGetAll(context.Background(), regionPendingKey(region)).Result()
	if err != nil {
		return nil, err
	}
	reports := make([]RegionReport, 0, len(entries))
	for field, value := range entries {
		report, ok := parsePendingRegionField(region, field, value)
		if !ok {
			continue
		}
		reports = append(reports, report)
	}
	return reports, nil
}

// parsePendingRegionField reads one pending entry. Field format is
// "<subjectType>:<subjectID>:<seq>" with the delta as the value:
//
//	subjectType  "user" or "token" — never contains a colon
//	subjectID    a numeric id or an HMAC, never contains a colon
//	seq          the reporting sequence, part of the field so batches from two
//	             replicas for the same subject do not collide
//
// A field written by the older one-slot format ("<subjectType>:<subjectID>",
// value "<seq>|<delta>") is still returned: the seq and delta come from the
// value in that case. Reading it keeps a batch a previous build left behind
// deliverable across the upgrade, and clearing it removes the old field, so the
// next snapshot writes the new shape.
func parsePendingRegionField(region string, field string, value string) (RegionReport, bool) {
	subjectType, rest, ok := strings.Cut(field, ":")
	if !ok {
		return RegionReport{}, false
	}
	subjectID, tail, hasSeq := strings.Cut(rest, ":")
	if !hasSeq {
		seqText, deltaText, ok := strings.Cut(value, "|")
		if !ok {
			return RegionReport{}, false
		}
		seq, seqErr := strconv.ParseInt(seqText, 10, 64)
		delta, deltaErr := strconv.ParseInt(deltaText, 10, 64)
		if seqErr != nil || deltaErr != nil {
			return RegionReport{}, false
		}
		return RegionReport{Region: region, SubjectType: subjectType, SubjectID: subjectID, Seq: seq, Delta: delta}, true
	}
	seq, err := strconv.ParseInt(tail, 10, 64)
	if err != nil {
		return RegionReport{}, false
	}
	delta, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return RegionReport{}, false
	}
	return RegionReport{Region: region, SubjectType: subjectType, SubjectID: subjectID, Seq: seq, Delta: delta}, true
}

// ClearPendingRegionReport drops the batch with this exact sequence number. The
// seq is required because a replica may have written a newer batch for the same
// subject while this one was in flight; deleting by subject alone removed that
// newer batch and lost the spend it carried.
func ClearPendingRegionReport(region string, subjectType string, subjectID string, seq int64) error {
	ctx := context.Background()
	if _, err := common.RDB.HDel(ctx, regionPendingKey(region),
		pendingRegionField(subjectType, subjectID, seq)).Result(); err != nil {
		return err
	}
	// A batch left by the one-slot format has the old field shape and clearing
	// it must still work, but only when the value carries this exact seq.
	legacy := regionMember(subjectType, subjectID)
	value, err := common.RDB.HGet(ctx, regionPendingKey(region), legacy).Result()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	if err != nil {
		return err
	}
	seqText, _, ok := strings.Cut(value, "|")
	if !ok {
		return nil
	}
	legacySeq, err := strconv.ParseInt(seqText, 10, 64)
	if err != nil || legacySeq != seq {
		return nil
	}
	return common.RDB.HDel(ctx, regionPendingKey(region), legacy).Err()
}

// RegionAvailable reports the remaining lease a region holds for a subject.
func RegionAvailable(region string, subjectType string, subjectID string) (int, error) {
	available, err := common.RDB.HGet(context.Background(), regionSubjectKey(region, subjectType, subjectID), "Available").Int()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return available, err
}

// GetUserSpendableQuota answers what the user may spend right now. Under region
// leases that is the lease remainder, not the wallet: a path that admits a
// request here and charges it only at settlement must gate on the quota the
// settlement draws from. Every path that pre-consumes uses GetUserQuota.
func GetUserSpendableQuota(id int) (int, error) {
	if RegionEnabled() {
		return regionLeaseAvailable(RegionSubjectUser, strconv.Itoa(id))
	}
	return GetUserQuota(id, false)
}

// RegisterRegion records a region so the admin keeps its leases topped up.
func RegisterRegion(region string) error {
	return common.RDB.SAdd(context.Background(), "pool:regions", region).Err()
}

// KnownRegions lists the regions the admin has handed leases to.
func KnownRegions() ([]string, error) {
	return common.RDB.SMembers(context.Background(), "pool:regions").Result()
}

// RegionPoolSnapshot summarises one region's leases for the metrics endpoint.
type RegionPoolSnapshot struct {
	Available   int
	Outstanding int
	Unreported  int
}

func RegionPoolStats(region string) (map[string]RegionPoolSnapshot, error) {
	stats := map[string]RegionPoolSnapshot{
		RegionSubjectUser: {},
	}
	subjects, err := regionPoolSubjects(region)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	for _, subject := range subjects {
		subjectType, subjectID := subject[0], subject[1]
		values, err := common.RDB.HGetAll(ctx, regionSubjectKey(region, subjectType, subjectID)).Result()
		if err != nil {
			return nil, err
		}
		available, _ := strconv.Atoi(values["Available"])
		total, _ := strconv.Atoi(values["TotalSpent"])
		reported, _ := strconv.Atoi(values["LastReported"])
		entry := stats[subjectType]
		entry.Available += available
		entry.Unreported += total - reported
		lease, err := common.RDB.HGetAll(ctx, poolRegionKey(region, subjectType, subjectID)).Result()
		if err != nil {
			return nil, err
		}
		granted, _ := strconv.Atoi(lease["Granted"])
		leaseReported, _ := strconv.Atoi(lease["Reported"])
		entry.Outstanding += granted - leaseReported
		stats[subjectType] = entry
	}
	return stats, nil
}
