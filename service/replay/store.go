package replay

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/go-redis/redis/v8"
)

const (
	retention   = 7 * 24 * time.Hour
	prefix      = "gateway:replay:v1:"
	indexKey    = prefix + "index"
	maxAttempts = 32
)

var (
	validID       = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)
	validModel    = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:/@+-]{0,159}$`)
	sessionDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func enabled() bool {
	policy := gatewaypolicy.Get()
	return policy.Enabled && policy.Replay
}

func shared() *redis.Client {
	if common.RedisEnabled {
		return common.RDB
	}
	return nil
}

func secretBox() (cipher.AEAD, error) {
	if common.CryptoSecret == "" {
		return nil, ErrDisabled
	}
	key := sha256.Sum256([]byte("gateway-replay/v1\x00" + common.CryptoSecret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func seal(key string, value any) ([]byte, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	box, err := secretBox()
	if err != nil {
		return nil, err
	}
	if len(encoded)+box.Overhead() > MaxSnapshotBytes {
		return nil, ErrInvalid
	}
	return box.Seal(nil, nil, encoded, []byte(key)), nil
}

func openRecord(key string, raw []byte, into any) error {
	box, err := secretBox()
	if err != nil {
		return err
	}
	if len(raw) < box.Overhead() || len(raw) > MaxSnapshotBytes {
		return ErrInvalid
	}
	plain, err := box.Open(nil, nil, raw, []byte(key))
	if err != nil {
		return ErrInvalid
	}
	return json.Unmarshal(plain, into)
}

func cleanModel(name string) string {
	lower := strings.ToLower(name)
	if !validModel.MatchString(name) || strings.Contains(lower, "://") || strings.Contains(lower, "sk-") || strings.HasPrefix(lower, "bearer") || strings.HasPrefix(lower, "aiza") || strings.HasPrefix(lower, "ghp_") || strings.HasPrefix(lower, "eyj") {
		return ""
	}
	return name
}

func prepare(snap Snapshot) (Snapshot, error) {
	if !validID.MatchString(snap.ID) || len(snap.Attempts) > maxAttempts {
		return Snapshot{}, ErrInvalid
	}
	if snap.CreatedAt == 0 {
		snap.CreatedAt = time.Now().Unix()
	}
	if snap.Session != "" && !sessionDigest.MatchString(snap.Session) {
		snap.Session = common.GenerateHMAC("replay-session:" + snap.Session)
	}
	snap.Model = cleanModel(snap.Model)
	snap.ResolvedModel = cleanModel(snap.ResolvedModel)
	snap.Path, _, _ = strings.Cut(snap.Path, "?")
	snap.Path, _, _ = strings.Cut(snap.Path, "#")
	if strings.Contains(snap.Path, "/models/") {
		var action string
		if strings.HasSuffix(snap.Path, ":streamGenerateContent") {
			action = "streamGenerateContent"
		} else if strings.HasSuffix(snap.Path, ":generateContent") {
			action = "generateContent"
		}
		snap.Path = "/v1beta/models/" + snap.Model + ":" + action
	}
	if sourceProtocol(snap.Path) == "" {
		snap.Path = ""
		snap.MetadataOnly = true
	}
	snap.Attempts = slices.Clone(snap.Attempts)
	remaining := MaxSnapshotBytes
	clean := func(body json.RawMessage) json.RawMessage {
		if len(body) == 0 || snap.MetadataOnly {
			return nil
		}
		remaining -= len(body)
		if remaining < 0 {
			snap.MetadataOnly = true
			return nil
		}
		safe, err := Sanitize(body)
		if err != nil {
			snap.MetadataOnly = true
			return nil
		}
		return safe
	}
	snap.Input = clean(snap.Input)
	for index := range snap.Attempts {
		attempt := &snap.Attempts[index]
		attempt.Model = cleanModel(attempt.Model)
		if !supported(attempt.Protocol) {
			attempt.Protocol = ""
		}
		attempt.Converted = clean(attempt.Converted)
		attempt.Outbound = clean(attempt.Outbound)
	}
	if snap.MetadataOnly || len(snap.Input) == 0 {
		snap.stripBodies()
	}
	return snap, nil
}

func (snap *Snapshot) stripBodies() {
	snap.MetadataOnly = true
	snap.Input = nil
	for index := range snap.Attempts {
		snap.Attempts[index].Converted = nil
		snap.Attempts[index].Outbound = nil
	}
}

func Save(ctx context.Context, snap Snapshot) error {
	if !enabled() {
		return ErrDisabled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	snap, err := prepare(snap)
	if err != nil {
		return err
	}
	ttl := time.Until(time.Unix(snap.CreatedAt, 0).Add(retention))
	if ttl <= 0 || ttl > retention {
		return ErrInvalid
	}
	key := prefix + "snapshot:" + snap.ID
	raw, err := seal(key, snap)
	if errors.Is(err, ErrInvalid) && !snap.MetadataOnly {
		snap.stripBodies()
		raw, err = seal(key, snap)
	}
	if err != nil {
		return err
	}
	summary := snap
	summary.Attempts = nil
	summary.Input = nil
	meta, err := seal(prefix+"meta:"+snap.ID, summary)
	if err != nil {
		return err
	}
	if client := shared(); client != nil {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, err = client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			pipe.Set(ctx, key, raw, ttl)
			pipe.Set(ctx, prefix+"meta:"+snap.ID, meta, ttl)
			pipe.ZAdd(ctx, indexKey, &redis.Z{Member: snap.ID, Score: float64(snap.CreatedAt) + float64(snap.CreatedMicros%1_000_000)/1e6})
			pipe.ZRemRangeByScore(ctx, indexKey, "-inf", expiryScore())
			pipe.Expire(ctx, indexKey, retention)
			return nil
		})
		if err == nil {
			snapshots.discard(snap.ID)
			return nil
		}
	}
	// Only recordings may fall back on a shared-store outage. Job state and
	// reservations must remain authoritative across admin replicas.
	snapshots.put(snap.ID, localRecord{data: raw, summary: meta, expires: time.Unix(snap.CreatedAt, 0).Add(retention)})
	return nil
}

func Load(ctx context.Context, id string) (Snapshot, error) {
	if !enabled() {
		return Snapshot{}, ErrDisabled
	}
	if !validID.MatchString(id) {
		return Snapshot{}, ErrInvalid
	}
	key := prefix + "snapshot:" + id
	var snap Snapshot
	err := snapshots.read(ctx, key, id, &snap)
	if err != nil {
		return Snapshot{}, err
	}
	if time.Since(time.Unix(snap.CreatedAt, 0)) >= retention {
		return Snapshot{}, ErrNotFound
	}
	return snap, nil
}

func (cache *memoryStore) read(ctx context.Context, key string, id string, into any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if entry, ok := cache.get(id); ok {
		return openRecord(key, entry.data, into)
	}
	if client := shared(); client != nil {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		data, err := client.Get(ctx, key).Bytes()
		if errors.Is(err, redis.Nil) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return openRecord(key, data, into)
	}
	return ErrNotFound
}
