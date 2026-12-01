package relay

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/samber/hot"
)

const (
	// upstreamImageCeilingNamespace isolates the learned ceilings from the other
	// caches the gateway keeps. A full key is
	// `new-api:upstream_image_ceiling:v1:<channel id>:<requested model>`.
	upstreamImageCeilingNamespace = "new-api:upstream_image_ceiling:v1"
	// upstreamImageCeilingTTL is how long one learned ceiling is remembered. An
	// upstream may change a model's limit, so the value expires instead of being
	// kept for the lifetime of the process.
	upstreamImageCeilingTTL = 7 * 24 * time.Hour
	// upstreamImageCeilingMemoryEntries bounds the in-memory fallback.
	upstreamImageCeilingMemoryEntries = 10_000
)

var (
	upstreamImageCeilingCacheOnce sync.Once
	upstreamImageCeilingCache     *cachex.HybridCache[int]
)

// getUpstreamImageCeilingCache builds the store once: Redis when it is enabled,
// an in-memory LRU otherwise, the way the other relay caches are kept.
func getUpstreamImageCeilingCache() *cachex.HybridCache[int] {
	upstreamImageCeilingCacheOnce.Do(func() {
		upstreamImageCeilingCache = cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{
			Namespace: cachex.Namespace(upstreamImageCeilingNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.IntCodec{},
			Memory: func() *hot.HotCache[string, int] {
				return hot.NewHotCache[string, int](hot.LRU, upstreamImageCeilingMemoryEntries).
					WithTTL(upstreamImageCeilingTTL).
					WithJanitor().
					Build()
			},
		})
	})
	return upstreamImageCeilingCache
}

// upstreamImageCeilingKey names one channel and one requested model. The empty
// string means the pair cannot be keyed, which leaves both the read and the
// write without effect.
func upstreamImageCeilingKey(channelID int, modelName string) string {
	if channelID <= 0 || modelName == "" {
		return ""
	}
	return strconv.Itoa(channelID) + ":" + modelName
}

// UpstreamImageCeiling returns the image limit the upstream last wrote in a
// refusal of this channel and model, or zero when it has never refused one.
func UpstreamImageCeiling(channelID int, modelName string) int {
	key := upstreamImageCeilingKey(channelID, modelName)
	if key == "" {
		return 0
	}
	limit, found, err := getUpstreamImageCeilingCache().Get(key)
	if err != nil || !found || limit <= 0 {
		return 0
	}
	return limit
}

// RecordUpstreamImageCeiling remembers the limit an upstream wrote in an image
// refusal, so the eviction pass can work towards it when the operator leaves
// evict_max_images at zero. A refusal that names no number records nothing: the
// value read back has to be the upstream's own ceiling, not a guess. A channel
// fault is left out too, so a sentence about a channel's own problem never
// becomes an eviction target.
//
// The model is the one the client asked for, not the name the channel mapping
// sends it under, because RequestPreprocessing.plan reads this store with the
// same request-side name.
func RecordUpstreamImageCeiling(channelID int, modelName string, apiErr *types.NewAPIError) {
	key := upstreamImageCeilingKey(channelID, modelName)
	if key == "" || apiErr == nil || apiErr.StatusCode != http.StatusBadRequest {
		return
	}
	if service.RelayErrorSource(apiErr) != "upstream" {
		return
	}
	limit := upstreamImageCeiling(apiErr.Error())
	if limit <= 0 {
		return
	}
	if err := getUpstreamImageCeilingCache().SetWithTTL(key, limit, upstreamImageCeilingTTL); err != nil {
		common.SysError(common.LogText("upstream image ceiling cache set failed: key=%s, err=%v", key, err))
	}
}
