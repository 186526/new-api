package metrics

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/186526/new-api/common"

	"github.com/go-redis/redis/v8"
	"github.com/prometheus/client_golang/prometheus"
)

var (
	diskCacheFilesDesc = prometheus.NewDesc(
		"newapi_cache_disk_files", "Active disk cache files.", nil, nil)
	diskCacheBytesDesc = prometheus.NewDesc(
		"newapi_cache_disk_bytes", "Current disk cache size in bytes.", nil, nil)
	memoryCacheBuffersDesc = prometheus.NewDesc(
		"newapi_cache_memory_buffers", "Active in-memory request buffers.", nil, nil)
	memoryCacheBytesDesc = prometheus.NewDesc(
		"newapi_cache_memory_bytes", "Current in-memory request buffer size in bytes.", nil, nil)
	diskCacheHitsDesc = prometheus.NewDesc(
		"newapi_cache_disk_hits_total", "Disk cache hits since start.", nil, nil)
	memoryCacheHitsDesc = prometheus.NewDesc(
		"newapi_cache_memory_hits_total", "Memory cache hits since start.", nil, nil)
	diskCacheLimitDesc = prometheus.NewDesc(
		"newapi_cache_disk_limit_bytes", "Configured disk cache size limit in bytes.", nil, nil)
	diskCacheThresholdDesc = prometheus.NewDesc(
		"newapi_cache_threshold_bytes", "Request body size in bytes above which the disk cache is used.", nil, nil)

	redisUpDesc = prometheus.NewDesc(
		"newapi_redis_up", "1 when the Redis info query succeeded.", nil, nil)
	redisHitsDesc = prometheus.NewDesc(
		"newapi_redis_keyspace_hits_total", "Redis keyspace hits since start.", nil, nil)
	redisMissesDesc = prometheus.NewDesc(
		"newapi_redis_keyspace_misses_total", "Redis keyspace misses since start.", nil, nil)
	redisMemoryDesc = prometheus.NewDesc(
		"newapi_redis_used_memory_bytes", "Redis used memory in bytes.", nil, nil)
	redisKeysDesc = prometheus.NewDesc(
		"newapi_redis_keys", "Keys in the current Redis database.", nil, nil)
	redisEvictedDesc = prometheus.NewDesc(
		"newapi_redis_evicted_keys_total", "Keys evicted by Redis since start.", nil, nil)
	redisExpiredDesc = prometheus.NewDesc(
		"newapi_redis_expired_keys_total", "Keys expired in Redis since start.", nil, nil)
)

// cacheCollector reports the in-process request body cache.
type cacheCollector struct{}

func newCacheCollector() *cacheCollector {
	return &cacheCollector{}
}

func (*cacheCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- diskCacheFilesDesc
	ch <- diskCacheBytesDesc
	ch <- memoryCacheBuffersDesc
	ch <- memoryCacheBytesDesc
	ch <- diskCacheHitsDesc
	ch <- memoryCacheHitsDesc
	ch <- diskCacheLimitDesc
	ch <- diskCacheThresholdDesc
}

func (*cacheCollector) Collect(ch chan<- prometheus.Metric) {
	stats := common.GetDiskCacheStats()
	ch <- prometheus.MustNewConstMetric(diskCacheFilesDesc, prometheus.GaugeValue, float64(stats.ActiveDiskFiles))
	ch <- prometheus.MustNewConstMetric(diskCacheBytesDesc, prometheus.GaugeValue, float64(stats.CurrentDiskUsageBytes))
	ch <- prometheus.MustNewConstMetric(memoryCacheBuffersDesc, prometheus.GaugeValue, float64(stats.ActiveMemoryBuffers))
	ch <- prometheus.MustNewConstMetric(memoryCacheBytesDesc, prometheus.GaugeValue, float64(stats.CurrentMemoryUsageBytes))
	ch <- prometheus.MustNewConstMetric(diskCacheHitsDesc, prometheus.CounterValue, float64(stats.DiskCacheHits))
	ch <- prometheus.MustNewConstMetric(memoryCacheHitsDesc, prometheus.CounterValue, float64(stats.MemoryCacheHits))
	ch <- prometheus.MustNewConstMetric(diskCacheLimitDesc, prometheus.GaugeValue, float64(stats.DiskCacheMaxBytes))
	ch <- prometheus.MustNewConstMetric(diskCacheThresholdDesc, prometheus.GaugeValue, float64(stats.DiskCacheThresholdBytes))
}

// redisCacheCollector reports Redis cache counters. Every query is bounded by
// redisScrapeTimeout so a stalled Redis cannot hold the scrape open.
type redisCacheCollector struct{}

const redisScrapeTimeout = 2 * time.Second

func (redisCacheCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- redisUpDesc
	ch <- redisHitsDesc
	ch <- redisMissesDesc
	ch <- redisMemoryDesc
	ch <- redisKeysDesc
	ch <- redisEvictedDesc
	ch <- redisExpiredDesc
	for _, desc := range redisInstance {
		ch <- desc
	}
}

var redisInstance = map[string]*prometheus.Desc{
	"up":            instanceDesc("up"),
	"used_memory":   instanceDesc("used_memory_bytes"),
	"maxmemory":     instanceDesc("maxmemory_bytes"),
	"errorstat_OOM": instanceDesc("oom_total"),
}

func instanceDesc(name string) *prometheus.Desc {
	return prometheus.NewDesc("newapi_redis_instance_"+name, "Redis "+name+" by storage role.", []string{"store"}, nil)
}

var replayClient func() *redis.Client

func SetReplayClient(source func() *redis.Client) { replayClient = source }

func (redisCacheCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), redisScrapeTimeout)
	defer cancel()
	var primary *redis.Client
	if common.RedisEnabled {
		primary = common.RDB
	}
	scrapeRedis(ctx, ch, primary, "main")
	if replayClient != nil {
		scrapeRedis(ctx, ch, replayClient(), "replay")
	}
}

func scrapeRedis(ctx context.Context, ch chan<- prometheus.Metric, client *redis.Client, store string) {
	up := 0.0
	defer func() {
		ch <- prometheus.MustNewConstMetric(redisInstance["up"], prometheus.GaugeValue, up, store)
		if store == "main" {
			ch <- prometheus.MustNewConstMetric(redisUpDesc, prometheus.GaugeValue, up)
		}
	}()
	if client == nil {
		return
	}
	pipe := client.Pipeline()
	defer pipe.Close()
	stats := pipe.Info(ctx, "stats")
	memory := pipe.Info(ctx, "memory")
	errors := pipe.Info(ctx, "errorstats")
	size := pipe.DBSize(ctx)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return
	}
	values := parseRedisInfo(stats.Val() + "\n" + memory.Val() + "\n" + errors.Val())
	if _, ok := values["used_memory"]; !ok {
		return
	}
	if _, ok := values["maxmemory"]; !ok {
		return
	}
	up = 1
	for key, desc := range redisInstance {
		if value, ok := values[key]; ok {
			kind := prometheus.GaugeValue
			if key == "errorstat_OOM" {
				kind = prometheus.CounterValue
			}
			ch <- prometheus.MustNewConstMetric(desc, kind, float64(value), store)
		}
	}
	if store != "main" {
		return
	}
	ch <- prometheus.MustNewConstMetric(redisKeysDesc, prometheus.GaugeValue, float64(size.Val()))
	ch <- prometheus.MustNewConstMetric(redisMemoryDesc, prometheus.GaugeValue, float64(values["used_memory"]))
	for key, desc := range map[string]*prometheus.Desc{
		"keyspace_hits": redisHitsDesc, "keyspace_misses": redisMissesDesc,
		"evicted_keys": redisEvictedDesc, "expired_keys": redisExpiredDesc,
	} {
		if value, ok := values[key]; ok {
			ch <- prometheus.MustNewConstMetric(desc, prometheus.CounterValue, float64(value))
		}
	}
}

// parseRedisInfo reads the "field:value" lines of one INFO section and ignores
// the comment lines and non-numeric fields.
func parseRedisInfo(info string) map[string]int64 {
	values := make(map[string]int64)
	for line := range strings.SplitSeq(info, "\n") {
		line = strings.TrimSpace(line)
		if strings.EqualFold(line, "# Errorstats") {
			values["errorstat_OOM"] = 0
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, raw, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if key == "errorstat_OOM" {
			raw = strings.TrimPrefix(raw, "count=")
		}
		if value, err := strconv.ParseInt(raw, 10, 64); err == nil {
			values[key] = value
		}
	}
	return values
}
