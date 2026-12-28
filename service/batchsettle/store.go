// Package batchsettle settles forwarded OpenAI batches from their output JSONL.
// The controller records the precharge and quota when it forwards
// POST /v1/batches. This package contains no HTTP handlers. The loop only
// settles a tracked batch and calls the host's callback to write exactly one
// consume log.
package batchsettle

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/go-redis/redis/v8"
)

const (
	storePrefix  = "newapi:batch_settle:"
	recordPrefix = storePrefix + "record:"
	indexKey     = storePrefix + "index"
	recordTTL    = 7 * 24 * time.Hour
)

// Record is the state the gateway keeps for one forwarded batch. It contains no
// upstream request or response bodies.
type Record struct {
	Session *relaycommon.SessionAttribution `json:"session,omitempty"`

	InputFileID     string          `json:"input_file_id,omitempty"`
	OperationID     string          `json:"operation_id,omitempty"`
	Fallback        *int            `json:"fallback_quota,omitempty"`
	FreeModels      map[string]bool `json:"free_models,omitempty"`
	BatchID         string          `json:"batch_id"`
	ChannelID       int             `json:"channel_id"`
	UserID          int             `json:"user_id"`
	TokenID         int             `json:"token_id"`
	TokenKey        string          `json:"token_key,omitempty"`
	Group           string          `json:"group"`
	Model           string          `json:"model"`
	Endpoint        string          `json:"endpoint"`
	PrechargedQuota int             `json:"precharged_quota"`
	CreatedAt       time.Time       `json:"created_at"`
	RequestCount    int             `json:"request_count"`
}

// claimTTL bounds how long one pass holds a batch. A pass that died keeps the
// claim at most this long; the loop's max-track branch then settles it.
const claimTTL = 10 * time.Minute

func recordKey(batchID string) string {
	return recordPrefix + batchID
}

func usableStore() bool {
	return common.RDB != nil
}

// Track stores one batch record and indexes it by creation time.
func Track(ctx context.Context, record Record) error {
	if !usableStore() {
		return nil
	}
	if record.BatchID == "" {
		return errors.New("batch id is empty")
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = time.Now()
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	pipe := common.RDB.TxPipeline()
	pipe.Set(ctx, recordKey(record.BatchID), encoded, recordTTL)
	pipe.ZAdd(ctx, indexKey, &redis.Z{Score: float64(record.CreatedAt.UnixMilli()), Member: record.BatchID})
	expiry := record.CreatedAt.Add(recordTTL)
	if !expiry.After(time.Now()) {
		expiry = time.Now().Add(recordTTL)
	}
	pipe.ExpireAt(ctx, indexKey, expiry)
	_, err = pipe.Exec(ctx)
	return err
}

// Get returns the stored record for a batch.
func Get(ctx context.Context, batchID string) (Record, bool, error) {
	if !usableStore() || batchID == "" {
		return Record{}, false, nil
	}
	encoded, err := common.RDB.Get(ctx, recordKey(batchID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	var record Record
	if err := json.Unmarshal(encoded, &record); err != nil {
		return Record{}, false, err
	}
	return record, true, nil
}

// Remove deletes both the record and its ordered-index member.
func Remove(ctx context.Context, batchID string) error {
	if !usableStore() || batchID == "" {
		return nil
	}
	pipe := common.RDB.TxPipeline()
	pipe.Del(ctx, recordKey(batchID))
	pipe.ZRem(ctx, indexKey, batchID)
	pipe.Del(ctx, recordKey(batchID)+claimedSuffix)
	_, err := pipe.Exec(ctx)
	return err
}

// List returns records in creation order. Stale index members are removed and
// do not fail the whole scan.
func List(ctx context.Context) ([]Record, error) {
	if !usableStore() {
		return []Record{}, nil
	}
	batchIDs, err := common.RDB.ZRange(ctx, indexKey, 0, -1).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	records := make([]Record, 0, len(batchIDs))
	stale := make([]any, 0)
	for _, batchID := range batchIDs {
		record, found, getErr := Get(ctx, batchID)
		if getErr != nil {
			return nil, getErr
		}
		if !found {
			stale = append(stale, batchID)
			continue
		}
		records = append(records, record)
	}
	if len(stale) > 0 {
		_ = common.RDB.ZRem(ctx, indexKey, stale...).Err()
	}
	return records, nil
}

// claimedSuffix names the key that marks a batch as being settled by one pass.
const claimedSuffix = ":claimed"

// Claim takes the settlement of one batch for this pass, so two passes (or a
// retried pass) cannot both write its consume log. The marker is removed by
// Finish once the log and the quota change are committed.
func Claim(ctx context.Context, batchID string) (bool, error) {
	if !usableStore() || batchID == "" {
		return true, nil
	}
	acquired, err := common.RDB.SetNX(ctx, recordKey(batchID)+claimedSuffix, "1", claimTTL).Result()
	if err != nil {
		return false, err
	}
	return acquired, nil
}

// Finish removes a settled batch after its consume log was written. The claim
// marker is kept for its own TTL, so a pass that listed the batch before this
// one settled it cannot settle it a second time.
func Finish(ctx context.Context, batchID string) error {
	if err := Remove(ctx, batchID); err != nil {
		return err
	}
	if !usableStore() {
		return nil
	}
	// Keep the marker past the record: a pass that read the batch before this
	// one removed it must still find the settlement claimed.
	return common.RDB.Set(ctx, recordKey(batchID)+claimedSuffix, "1", claimTTL).Err()
}

// Release gives a claim back after a failed settlement, so the next pass can
// retry the batch.
func Release(ctx context.Context, batchID string) {
	if !usableStore() || batchID == "" {
		return
	}
	_ = common.RDB.Del(ctx, recordKey(batchID)+claimedSuffix).Err()
}
