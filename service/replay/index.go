package replay

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/go-redis/redis/v8"
)

type localRecord struct {
	data    []byte
	summary []byte
	expires time.Time
}

type memoryStore struct {
	mu      sync.Mutex
	entries map[string]localRecord
	bytes   int
}

var snapshots = &memoryStore{entries: make(map[string]localRecord)}
var jobs = &memoryStore{entries: make(map[string]localRecord)}

func (cache *memoryStore) remove(id string) {
	entry := cache.entries[id]
	cache.bytes -= len(entry.data) + len(entry.summary)
	delete(cache.entries, id)
}

func (cache *memoryStore) discard(id string) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.remove(id)
}

func (cache *memoryStore) put(id string, entry localRecord) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.remove(id)
	cache.entries[id] = entry
	cache.bytes += len(entry.data) + len(entry.summary)
	for len(cache.entries) > 128 || cache.bytes > 32<<20 {
		oldest := id
		for name, item := range cache.entries {
			if item.expires.Before(cache.entries[oldest].expires) {
				oldest = name
			}
		}
		cache.remove(oldest)
	}
}

func (cache *memoryStore) get(id string) (localRecord, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, ok := cache.entries[id]
	if !ok || !time.Now().Before(entry.expires) {
		cache.remove(id)
		return localRecord{}, false
	}
	return entry, true
}

func (cache *memoryStore) summaries() map[string][]byte {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	values := make(map[string][]byte, len(cache.entries))
	for id, entry := range cache.entries {
		if time.Now().Before(entry.expires) {
			values[id] = entry.summary
		} else {
			cache.remove(id)
		}
	}
	return values
}

func expiryScore() string { return strconv.FormatInt(time.Now().Add(-retention).Unix(), 10) }

func summaries(ctx context.Context, limit int) (map[string][]byte, error) {
	if localOnly() {
		return snapshots.summaries(), nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	items := make(map[string][]byte, limit)
	available := false
	for _, source := range []*redis.Client{StorageClient(), legacyClient()} {
		if source == nil {
			continue
		}
		remote, err := sharedSummaries(ctx, source, limit)
		if err == nil {
			available = true
			for id, value := range remote {
				if _, ok := items[id]; !ok {
					items[id] = value
				}
			}
		}
	}
	if !available {
		return nil, ErrStorage
	}
	return items, nil
}

func sharedSummaries(ctx context.Context, client *redis.Client, limit int) (map[string][]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	ids, err := client.ZRevRangeByScore(ctx, indexKey, &redis.ZRangeBy{Min: "(" + expiryScore(), Max: "+inf", Count: int64(limit)}).Result()
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	keys := make([]string, len(ids))
	for index, id := range ids {
		keys[index] = prefix + "meta:" + id
	}
	known := make([]*redis.IntCmd, len(ids))
	var metadata *redis.SliceCmd
	_, err = client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		metadata = pipe.MGet(ctx, keys...)
		for index, id := range ids {
			known[index] = pipe.Exists(ctx, prefix+"snapshot:"+id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	items := make(map[string][]byte, len(ids))
	for index, value := range metadata.Val() {
		if data, ok := value.(string); ok && known[index].Val() == 1 {
			items[ids[index]] = []byte(data)
		}
	}
	return items, nil
}

func List(ctx context.Context, limit int) ([]Snapshot, error) {
	if !enabled() {
		return nil, ErrDisabled
	}
	if limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	records, err := summaries(ctx, limit)
	if err != nil {
		return nil, err
	}
	items := make([]Snapshot, 0, len(records))
	for id, data := range records {
		var summary Snapshot
		if err := openRecord(prefix+"meta:"+id, data, &summary); err != nil {
			return nil, err
		}
		items = append(items, summary)
	}
	slices.SortFunc(items, func(left, right Snapshot) int {
		return cmp.Or(compareTime(right, left), cmp.Compare(right.ID, left.ID))
	})
	return items[:min(limit, len(items))], nil
}

func compareTime(left, right Snapshot) int {
	return cmp.Or(cmp.Compare(left.CreatedAt, right.CreatedAt), cmp.Compare(left.CreatedMicros, right.CreatedMicros))
}
