package service

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/hot"
)

func GetPreferredChannelByAffinity(c *gin.Context, modelName string, usingGroup string) (int, bool) {
	setting := operation_setting.GetChannelAffinitySetting()
	state := RequestPolicy(c)
	if setting == nil || !setting.Enabled {
		return 0, false
	}
	path := ""
	if c != nil && c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	userAgent := ""
	if c != nil && c.Request != nil {
		userAgent = c.Request.UserAgent()
	}

	for _, rule := range setting.Rules {
		if !matchAnyRegexCached(rule.ModelRegex, modelName) {
			continue
		}
		if len(rule.PathRegex) > 0 && !matchAnyRegexCached(rule.PathRegex, path) {
			continue
		}
		if len(rule.UserAgentInclude) > 0 && !matchAnyIncludeFold(rule.UserAgentInclude, userAgent) {
			continue
		}
		var affinityValue string
		var usedSource operation_setting.ChannelAffinityKeySource
		for _, src := range rule.KeySources {
			affinityValue = extractChannelAffinityValue(c, src)
			if affinityValue != "" {
				usedSource = src
				break
			}
		}
		if affinityValue == "" {
			continue
		}
		if rule.ValueRegex != "" && !matchAnyRegexCached([]string{rule.ValueRegex}, affinityValue) {
			continue
		}

		ttlSeconds := rule.TTLSeconds
		if ttlSeconds <= 0 {
			ttlSeconds = setting.DefaultTTLSeconds
		}
		cacheKeySuffix := buildChannelAffinityCacheKeySuffix(rule, modelName, usingGroup, affinityValue)
		cacheKeyFull := channelAffinityCacheNamespace + ":" + cacheKeySuffix
		ttlSeconds = affinityTTLForSession(c, cacheKeyFull, ttlSeconds)
		state.SessionMode, state.SessionModeSource = EffectiveSessionMode(setting, rule)
		state.RuleName = rule.Name
		setChannelAffinityContext(c, channelAffinityMeta{
			CacheKey:       cacheKeyFull,
			TTLSeconds:     ttlSeconds,
			RuleName:       rule.Name,
			SkipRetry:      state.SessionMode == "strict",
			ParamTemplate:  cloneStringAnyMap(rule.ParamOverrideTemplate),
			KeySourceType:  strings.TrimSpace(usedSource.Type),
			KeySourceKey:   strings.TrimSpace(usedSource.Key),
			KeySourcePath:  strings.TrimSpace(usedSource.Path),
			KeyHint:        buildChannelAffinityKeyHint(affinityValue),
			KeyFingerprint: affinityFingerprint(affinityValue),
			UsingGroup:     usingGroup,
			ModelName:      modelName,
			RequestPath:    path,
		})

		state.AddEvent(PolicyEvent{Decision: PolicyDecision{Action: "match", Reason: "session_rule_matched", Source: "session_rule"}})
		if state.SessionMode == "off" {
			return 0, false
		}
		cache := getChannelAffinityCache()
		channelID, found, err := cache.Get(cacheKeySuffix)
		if err != nil {
			common.SysError(common.LogText("channel affinity cache get failed: key=%s, err=%v", cacheKeyFull, err))
			return 0, false
		}
		if found {
			return channelID, true
		}
		return 0, false
	}
	return 0, false
}

func ShouldSkipRetryAfterChannelAffinityFailure(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(ginKeyChannelAffinitySkipRetry)
	if ok {
		b, ok := v.(bool)
		if ok {
			return b
		}
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok {
		return false
	}
	return meta.SkipRetry
}

func ClearCurrentChannelAffinityCache(c *gin.Context) bool {
	if c == nil {
		return false
	}
	cacheKey, _, ok := getChannelAffinityContext(c)
	if !ok || cacheKey == "" {
		return false
	}

	cache := getChannelAffinityCache()
	deleted, err := cache.DeleteMany([]string{cacheKey})
	if err != nil {
		common.SysError(common.LogText("channel affinity cache delete current failed: err=%v", err))
		return false
	}
	c.Set(ginKeyChannelAffinitySkipRetry, false)
	for _, ok := range deleted {
		if ok {
			return true
		}
	}
	return false
}

func ShouldKeepChannelAffinityOnChannelDisabled() bool {
	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil {
		return false
	}
	return setting.KeepOnChannelDisabled
}

func MarkChannelAffinityUsed(c *gin.Context, selectedGroup string, channelID int) {
	if c == nil || channelID <= 0 {
		return
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok {
		return
	}
	c.Set(ginKeyChannelAffinitySkipRetry, meta.SkipRetry)
	// Affinity consumes an attempt, but does not visit a normal priority tier.
	c.Set(ginKeyChannelAffinityRetryOffset, 1)
	info := map[string]any{
		"reason":         meta.RuleName,
		"rule_name":      meta.RuleName,
		"using_group":    meta.UsingGroup,
		"selected_group": selectedGroup,
		"model":          meta.ModelName,
		"request_path":   meta.RequestPath,
		"channel_id":     channelID,
		"key_source":     meta.KeySourceType,
		"key_key":        meta.KeySourceKey,
		"key_path":       meta.KeySourcePath,
		"key_hint":       meta.KeyHint,
		"key_fp":         meta.KeyFingerprint,
	}
	c.Set(ginKeyChannelAffinityLogInfo, info)
}

func AppendChannelAffinityAdminInfo(c *gin.Context, other *model.LogOther) {
	if c == nil || other == nil {
		return
	}
	anyInfo, ok := c.Get(ginKeyChannelAffinityLogInfo)
	if !ok || anyInfo == nil {
		return
	}
	// The hint can be the whole session value for short keys; logs keep only
	// the fingerprint.
	if info, ok := anyInfo.(map[string]any); ok {
		sanitized := cloneStringAnyMap(info)
		delete(sanitized, "key_hint")
		anyInfo = sanitized
	}
	other.SetAdmin("channel_affinity", anyInfo)
}

// RecordChannelAffinity binds the affinity key to the channel that served the
// request, and to the upstream key inside that channel when one served it. A
// multi-key channel rotates its keys per request unless the binding names one,
// so every turn of a session would reach a different key and miss the prefix
// cache that key holds. The key binding stores the key's short hash, which
// survives the key list changing; a key removed since the binding was written
// falls back to the channel and the binding is rewritten by the next success.
func RecordChannelAffinity(c *gin.Context, channelID int) {
	if channelID <= 0 {
		return
	}
	setting := operation_setting.GetChannelAffinitySetting()
	if RequestPolicy(c).SessionMode == "off" {
		return
	}
	if setting == nil || !setting.Enabled {
		return
	}
	if setting.SwitchOnSuccess && c != nil {
		if successChannelID := c.GetInt("channel_id"); successChannelID > 0 {
			channelID = successChannelID
		}
	}
	cacheKey, ttlSeconds, ok := getChannelAffinityContext(c)
	if !ok {
		return
	}
	if ttlSeconds <= 0 {
		ttlSeconds = setting.DefaultTTLSeconds
	}
	if ttlSeconds <= 0 {
		ttlSeconds = 3600
	}
	cache := getChannelAffinityCache()
	if err := cache.SetWithTTL(cacheKey, channelID, time.Duration(ttlSeconds)*time.Second); err != nil {
		common.SysError(common.LogText("channel affinity cache set failed: key=%s, err=%v", cacheKey, err))
	}
	recordChannelAffinityKey(c, cacheKey, channelID, time.Duration(ttlSeconds)*time.Second)
}

// BindChannelAffinityKey returns the upstream key the session is bound to and
// its index in the channel, if the bound channel is still the one selected and
// still serves the key. The distributor keeps the index on the context so the
// turn records the binding it actually used.
func BindChannelAffinityKey(c *gin.Context, channelID int) (string, int, bool) {
	cacheKey, _, ok := getChannelAffinityContext(c)
	if !ok || cacheKey == "" || channelID <= 0 {
		return "", 0, false
	}
	binding, found, err := getChannelAffinityKeyCache().Get(channelAffinityKeyCacheKey(cacheKey))
	if err != nil || !found || binding.ChannelID != channelID || binding.KeyID == "" {
		return "", 0, false
	}
	channel, err := model.GetChannelById(channelID, true)
	if err != nil || channel == nil {
		return "", 0, false
	}
	for index, key := range channel.GetKeys() {
		if channelAffinityKeyID(key) == binding.KeyID {
			return key, index, true
		}
	}
	return "", 0, false
}

// recordChannelAffinityKey stores the key that served this request. A channel
// without a selected key (single-key, or a request that never reached the
// rotation) clears an older binding instead of leaving it to go stale.
func recordChannelAffinityKey(c *gin.Context, cacheKey string, channelID int, ttl time.Duration) {
	cache := getChannelAffinityKeyCache()
	keyID := ""
	if channel, err := model.GetChannelById(channelID, true); err == nil && channel != nil && channel.ChannelInfo.IsMultiKey {
		if index := c.GetInt(string(constant.ContextKeyChannelMultiKeyIndex)); index >= 0 {
			keys := channel.GetKeys()
			if index < len(keys) {
				keyID = channelAffinityKeyID(keys[index])
			}
		}
	}
	if keyID == "" {
		_, _ = cache.DeleteMany([]string{channelAffinityKeyCacheKey(cacheKey)})
		return
	}
	if err := cache.SetWithTTL(channelAffinityKeyCacheKey(cacheKey), channelAffinityKeyBinding{ChannelID: channelID, KeyID: keyID}, ttl); err != nil {
		common.SysError(common.LogText("channel affinity key cache set failed: key=%s, err=%v", cacheKey, err))
	}
}

func getChannelAffinityKeyCache() *cachex.HybridCache[channelAffinityKeyBinding] {
	channelAffinityKeyCacheOnce.Do(func() {
		channelAffinityKeyCache = cachex.NewHybridCache[channelAffinityKeyBinding](cachex.HybridCacheConfig[channelAffinityKeyBinding]{
			Namespace:    cachex.Namespace(channelAffinityKeyCacheNamespace),
			Redis:        common.RDB,
			RedisEnabled: func() bool { return common.RedisEnabled && common.RDB != nil },
			RedisCodec:   cachex.JSONCodec[channelAffinityKeyBinding]{},
			Memory: func() *hot.HotCache[string, channelAffinityKeyBinding] {
				return hot.NewHotCache[string, channelAffinityKeyBinding](hot.LRU, 100_000).
					WithTTL(24 * time.Hour).
					WithJanitor().
					Build()
			},
		})
	})
	return channelAffinityKeyCache
}

func channelAffinityKeyCacheKey(cacheKey string) string {
	return cacheKey
}

// channelAffinityKeyID is the stable, non-reversible name of one upstream key.
func channelAffinityKeyID(key string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(key)))
	return hex.EncodeToString(sum[:])[:16]
}

// UsageNamesCacheFields reports whether a usage object names cache counts at
// all. Anthropic always does; an OpenAI-family usage names only the ones it
// counted, so a usage that names none is not evidence that the cache was cold.
func UsageNamesCacheFields(usage *dto.Usage) bool {
	if usage == nil {
		return false
	}
	if usage.UsageSemantic == "anthropic" ||
		usage.ClaudeCacheCreation5mTokens > 0 || usage.ClaudeCacheCreation1hTokens > 0 {
		return true
	}
	return usage.PromptTokensDetails.CachedTokens > 0 ||
		usage.PromptTokensDetails.CachedCreationTokens > 0 ||
		usage.PromptTokensDetails.CacheWriteTokens > 0 ||
		usage.PromptTokensDetails.CacheCreationInputTokens > 0 ||
		usage.PromptCacheHitTokens > 0
}

// MarkAffinityCacheMiss records that the turn this binding answered reported
// cache usage fields and reported both a zero cache read and a zero cache
// write, the only signal that the prefix the binding exists for is gone. A
// response without those fields says nothing about the cache and leaves the
// stored TTL alone. The shortened TTL applies to the binding written by this
// turn, so the caller asks before writing the binding.
func MarkAffinityCacheMiss(c *gin.Context) {
	markAffinityCacheMiss(c, time.Now().UnixMilli())
}

// MarkAffinityCacheHit clears the cold-cache mark a miss left behind.
func MarkAffinityCacheHit(c *gin.Context) {
	markAffinityCacheMiss(c, 0)
}

func markAffinityCacheMiss(c *gin.Context, when int64) {
	if c == nil {
		return
	}
	cacheKey, _, ok := getChannelAffinityContext(c)
	if !ok || cacheKey == "" {
		return
	}
	if err := getChannelAffinityUsageCache().SetWithTTL(cacheKey, when, 24*time.Hour); err != nil {
		common.SysError(common.LogText("channel affinity usage cache set failed: key=%s, err=%v", cacheKey, err))
	}
}

// affinityTTLForSession shortens the TTL of a session whose last answered turn
// demonstrated the cache is cold. Every other session keeps the rule's TTL.
func affinityTTLForSession(c *gin.Context, cacheKey string, ttlSeconds int) int {
	if c == nil {
		return ttlSeconds
	}
	missAt, found, err := getChannelAffinityUsageCache().Get(cacheKey)
	if err != nil || !found {
		return ttlSeconds
	}
	if time.Since(time.UnixMilli(missAt)) < affinityColdTTLSeconds*time.Second {
		return min(ttlSeconds, affinityColdTTLSeconds)
	}
	return ttlSeconds
}

// getChannelAffinityUsageCache holds the last cold-cache observation per
// binding, so the TTL is shortened only after an upstream confirmed the miss.
func getChannelAffinityUsageCache() *cachex.HybridCache[int64] {
	channelAffinityUsageCacheOnce.Do(func() {
		channelAffinityUsageCache = cachex.NewHybridCache[int64](cachex.HybridCacheConfig[int64]{
			Namespace:    cachex.Namespace(channelAffinityUsageCacheNamespace),
			Redis:        common.RDB,
			RedisEnabled: func() bool { return common.RedisEnabled && common.RDB != nil },
			RedisCodec:   cachex.JSONCodec[int64]{},
			Memory: func() *hot.HotCache[string, int64] {
				return hot.NewHotCache[string, int64](hot.LRU, 100_000).
					WithTTL(24 * time.Hour).
					WithJanitor().
					Build()
			},
		})
	})
	return channelAffinityUsageCache
}
