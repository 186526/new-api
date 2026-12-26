package request

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/service/redaction"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"
)

// SummaryCache captures the URL generation before the page request. A clear
// during either GET or generation cannot repopulate the new generation.
type SummaryCache struct {
	prefix string
	tenant string
	ttl    time.Duration
}

func NewSummaryCache(ctx context.Context, target string, ttl time.Duration) SummaryCache {
	if ttl <= 0 || abstract.CacheTenant(ctx) <= 0 || redaction.IsProtectedRequest(ctx) {
		return SummaryCache{}
	}
	key, err := forwardGenerations.prefix(ctx, cacheRedis(), forwardSubject("", target))
	if err != nil {
		return SummaryCache{}
	}
	return SummaryCache{prefix: key, tenant: tenantCacheKey(ctx, "summary"), ttl: ttl}
}

var summaryFlights singleflight.Group

// SummaryMayCache keeps a provider's storage restrictions on derived text.
func SummaryMayCache(headers http.Header) bool {
	_, allowed := localFreshness(headers, headers, time.Hour)
	return allowed
}

// GetOrGenerate keeps the billed callback on the initiating goroutine. No
// request-scoped payment state is used after that request has returned.
func (cache SummaryCache) GetOrGenerate(ctx context.Context, digest string, generate func() (string, error)) (string, bool, error) {
	if cache.prefix == "" {
		result, err := generate()
		return result, false, err
	}
	key := cache.prefix + CacheKeyFor(cache.tenant, digest)
	if entry, hit := lookupForward(key); hit {
		return string(entry.Body), true, nil
	}
	generated := false
	value, err, _ := summaryFlights.Do(key, func() (any, error) {
		if entry, hit := lookupForward(key); hit {
			return string(entry.Body), nil
		}
		if client := cacheRedis(); client != nil {
			lockKey := "websearch:summary:lock:" + key
			owner := uuid.NewString()
			acquired, err := client.SetNX(ctx, lockKey, owner, 2*time.Minute).Result()
			if err != nil {
				return nil, err
			}
			if !acquired {
				return waitForSummary(ctx, client, key, lockKey)
			}
			defer releaseSummaryLock(client, lockKey, owner)
			if entry, hit := lookupForward(key); hit {
				return string(entry.Body), nil
			}
		}
		generated = true
		result, err := generate()
		if err == nil && result != "" {
			storeForward(key, forwardEntry{StatusCode: http.StatusOK, Body: []byte(result)}, cache.ttl)
		}
		return result, err
	})
	result, _ := value.(string)
	return result, !generated && err == nil, err
}

func waitForSummary(ctx context.Context, client *redis.Client, key, lockKey string) (string, error) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
			active, err := client.Exists(ctx, lockKey).Result()
			if err != nil {
				return "", err
			}
			if entry, found := lookupForward(key); found {
				return string(entry.Body), nil
			}
			if active == 0 {
				return "", errors.New("summary generation unavailable")
			}
		}
	}
}

func releaseSummaryLock(client *redis.Client, key, owner string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client.Eval(ctx, `if redis.call("GET",KEYS[1])==ARGV[1] then return redis.call("DEL",KEYS[1]) end return 0`, []string{key}, owner)
}
