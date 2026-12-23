package geminicache

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
)

const (
	recordTTL       = 26 * time.Hour
	renewWindow     = 10 * time.Minute
	idleDeleteAfter = 30 * time.Minute
	renewLockKey    = "newapi:gemini_cache_renew_lock"
	renewLockTTL    = 2 * time.Minute
)

// Resource is the Redis record for one explicit cachedContents resource.
type Resource struct {
	Name       string    `json:"name"`
	Model      string    `json:"model"`
	ExpireTime time.Time `json:"expireTime"`
	CreatedAt  time.Time `json:"createdAt"`
	LastUsedAt time.Time `json:"lastUsedAt"`
	ChannelID  int       `json:"channelId"`
}

// Action is what RenewLoop does with one cache record.
type Action int

const (
	ActionKeep Action = iota
	ActionRenew
	ActionDelete
)

// PlanAction chooses renewal or cleanup from the record's last use.
func PlanAction(resource Resource, now time.Time) Action {
	if !resource.LastUsedAt.IsZero() && now.Sub(resource.LastUsedAt) <= renewWindow {
		return ActionRenew
	}
	if !resource.LastUsedAt.IsZero() && now.Sub(resource.LastUsedAt) > idleDeleteAfter {
		return ActionDelete
	}
	return ActionKeep
}

// Lookup reads the resource record for one prefix from Redis.
func Lookup(channelID int, model, prefixDigest string) (*Resource, bool) {
	return lookUp(context.Background(), channelID, model, prefixDigest)
}

func lookUp(ctx context.Context, channelID int, model, prefixDigest string) (*Resource, bool) {
	if common.RDB == nil {
		return nil, false
	}
	key := KeyFromDigest(channelID, model, prefixDigest)
	value, err := common.RDB.Get(ctx, key).Bytes()
	if err != nil {
		return nil, false
	}
	var resource Resource
	if err := json.Unmarshal(value, &resource); err != nil {
		return nil, false
	}
	if resource.Name == "" || (!resource.ExpireTime.IsZero() && !resource.ExpireTime.After(time.Now().UTC())) {
		return nil, false
	}
	if !resource.LastUsedAt.IsZero() && time.Since(resource.LastUsedAt) > recordTTL {
		return nil, false
	}
	return &resource, true
}

// Touch updates LastUsedAt without changing the resource's remaining lifetime.
func Touch(key string) error {
	return touchKey(context.Background(), key)
}

func touchKey(ctx context.Context, key string) error {
	if common.RDB == nil {
		return nil
	}
	resource, err := readResource(ctx, key)
	if err != nil {
		return err
	}
	resource.LastUsedAt = time.Now().UTC()
	if err := writeResource(ctx, key, *resource, recordTTL); err != nil {
		return err
	}
	return common.RDB.Expire(ctx, key, recordTTL).Err()
}

// Config carries the upstream connection and timeout for cache operations.
type Config struct {
	BaseURL    string
	APIVersion string
	APIKey     string
	Proxy      string
	ChannelID  int
	Model      string
	Timeout    time.Duration
}

func readResource(ctx context.Context, key string) (*Resource, error) {
	value, err := common.RDB.Get(ctx, key).Bytes()
	if err != nil {
		return nil, err
	}
	var resource Resource
	if err := json.Unmarshal(value, &resource); err != nil {
		return nil, fmt.Errorf("decode Gemini cache resource: %w", err)
	}
	return &resource, nil
}

// ReadResource reads one encoded record for lifecycle maintenance.
func ReadResource(ctx context.Context, key string) (*Resource, error) {
	if common.RDB == nil {
		return nil, redis.Nil
	}
	return readResource(ctx, key)
}

func writeResource(ctx context.Context, key string, resource Resource, ttl time.Duration) error {
	encoded, err := json.Marshal(resource)
	if err != nil {
		return fmt.Errorf("encode Gemini cache resource: %w", err)
	}
	if err := common.RDB.Set(ctx, key, encoded, ttl).Err(); err != nil {
		return err
	}
	return nil
}

// StoreRecord is exposed for tests and lifecycle code to persist a decoded record.
func StoreRecord(key string, resource Resource) error {
	if common.RDB == nil {
		return nil
	}
	if resource.CreatedAt.IsZero() {
		resource.CreatedAt = time.Now().UTC()
	}
	if resource.LastUsedAt.IsZero() {
		resource.LastUsedAt = resource.CreatedAt
	}
	return writeResource(context.Background(), key, resource, recordTTL)
}

// RenewLoop runs one distributed maintenance pass. Every record rebuilds its
// config from the stored channel ID, so one pass covers every Gemini channel.
func RenewLoop(ctx context.Context) {
	if common.RDB == nil {
		return
	}
	owner, err := newRenewLockOwner()
	if err != nil {
		return
	}
	acquired, err := common.RDB.SetNX(ctx, renewLockKey, owner, renewLockTTL).Result()
	if err != nil || !acquired {
		return
	}
	defer releaseRenewLock(context.WithoutCancel(ctx), owner)
	if err := renewRecords(ctx); err != nil {
		common.SysError(common.LogText("Gemini cache renewal failed: %v", err))
	}
}

func renewRecords(ctx context.Context) error {
	keys, err := cacheRecordKeys(ctx)
	if err != nil {
		return err
	}
	for _, key := range keys {
		resource, err := readResource(ctx, key)
		if err != nil {
			continue
		}
		channelID := resource.ChannelID
		if channelID == 0 {
			channelID = channelIDFromKey(key)
		}
		channel, err := model.GetChannelById(channelID, true)
		if err != nil {
			continue
		}
		config := ConfigFor(channel, resource.Model)
		now := time.Now().UTC()
		switch PlanAction(*resource, now) {
		case ActionRenew:
			renewRecord(ctx, key, config, resource, now)
		case ActionDelete:
			deleteRecord(ctx, key, config, resource)
		}
	}
	return nil
}

func renewRecord(ctx context.Context, key string, config Config, resource *Resource, now time.Time) {
	if err := Renew(ctx, config, *resource); err != nil {
		return
	}
	resource.ExpireTime = now.Add(cacheTTL(config))
	_ = writeResource(ctx, key, *resource, recordTTL)
}

func deleteRecord(ctx context.Context, key string, config Config, resource *Resource) {
	if err := Delete(ctx, config, resource.Name); err != nil {
		return
	}
	_ = common.RDB.Del(ctx, key).Err()
}

// channelIDFromKey reads the channel segment of a record key written by
// KeyFromDigest: newapi:gemini_cache:<channel>:<model>:<digest>.
func channelIDFromKey(key string) int {
	segments := strings.SplitN(strings.TrimPrefix(key, "newapi:gemini_cache:"), ":", 2)
	var channelID int
	_, _ = fmt.Sscanf(segments[0], "%d", &channelID)
	return channelID
}

func cacheRecordKeys(ctx context.Context) ([]string, error) {
	var keys []string
	iter := common.RDB.Scan(ctx, 0, "newapi:gemini_cache:*:*:*", 100).Iterator()
	for iter.Next(ctx) {
		keys = append(keys, iter.Val())
	}
	return keys, iter.Err()
}

// renewLockOwnerScript deletes the renewal lock only when it still holds the
// caller's owner token. A pass that runs past the lock TTL no longer owns the
// lock another instance took, and its cleanup must leave that instance's lock
// alone.
var renewLockOwnerScript = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

// newRenewLockOwner names one renewal pass, so a stale pass cannot release the
// lock of a pass that replaced it.
func newRenewLockOwner() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

// releaseRenewLock deletes the lock only when owner still holds it.
func releaseRenewLock(ctx context.Context, owner string) {
	_ = common.RDB.Eval(ctx, renewLockOwnerScript, []string{renewLockKey}, owner).Err()
}
