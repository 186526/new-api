package geminicache

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/geminicache_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCreateRenewDeleteSendProviderContract(t *testing.T) {
	setCachePolicy(t, geminicache_setting.Setting{Enabled: true, TTLSeconds: 5400, RenewIntervalMinutes: 5})
	expireTime := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	var requests []recordedRequest
	useCacheRedis(t)
	server := newCacheServer(t, func(writer http.ResponseWriter, request *http.Request) {
		body := decodeRequest(t, request)
		requests = append(requests, recordedRequest{method: request.Method, path: request.URL.Path, header: request.Header.Get("x-goog-api-key"), body: body})
		writer.Header().Set("Content-Type", "application/json")
		switch request.Method {
		case http.MethodPost:
			_, _ = writer.Write([]byte(`{"name":"cachedContents/cache-1","expireTime":"` + expireTime + `"}`))
		case http.MethodDelete:
			writer.WriteHeader(http.StatusNotFound)
		default:
			_, _ = writer.Write([]byte(`{}`))
		}
	})
	config := Config{BaseURL: server.URL, APIVersion: "v1beta", APIKey: "test-key", ChannelID: 24, Model: "gemini-2.5-pro", Timeout: time.Second}
	request := dto.GeminiChatRequest{
		Contents:           []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "prefix"}}}},
		SystemInstructions: &dto.GeminiChatContent{Parts: []dto.GeminiPart{{Text: "system"}}},
	}
	resource, err := Create(t.Context(), config, request)
	require.NoError(t, err)
	require.NotNil(t, resource)
	require.NoError(t, Renew(t.Context(), config, *resource))
	require.NoError(t, Delete(t.Context(), config, resource.Name))
	require.Len(t, requests, 3)
	assert.Equal(t, http.MethodPost, requests[0].method)
	assert.Equal(t, "/v1beta/cachedContents", requests[0].path)
	assert.Equal(t, "test-key", requests[0].header)
	assert.JSONEq(t, `"models/gemini-2.5-pro"`, string(requests[0].body["model"]))
	assert.JSONEq(t, `"5400s"`, string(requests[0].body["ttl"]))
	assert.NotNil(t, requests[0].body["contents"])
	assert.NotNil(t, requests[0].body["systemInstruction"])
	assert.Equal(t, http.MethodPatch, requests[1].method)
	assert.Equal(t, "/v1beta/cachedContents/cache-1", requests[1].path)
	assert.JSONEq(t, `"5400s"`, string(requests[1].body["ttl"]))
	assert.Equal(t, http.MethodDelete, requests[2].method)
	assert.Equal(t, "/v1beta/cachedContents/cache-1", requests[2].path)
	_, found := Lookup(24, config.Model, PrefixDigestWithInstruction(config.Model, request.SystemInstructions, request.Contents))
	assert.False(t, found)
}

func TestPlanActionChoosesRenewDeleteOrKeep(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		usedAt   time.Time
		expected Action
	}{
		{name: "recent", usedAt: now.Add(-5 * time.Minute), expected: ActionRenew},
		{name: "idle", usedAt: now.Add(-31 * time.Minute), expected: ActionDelete},
		{name: "between", usedAt: now.Add(-20 * time.Minute), expected: ActionKeep},
		{name: "renew boundary", usedAt: now.Add(-10 * time.Minute), expected: ActionRenew},
		{name: "delete boundary", usedAt: now.Add(-30 * time.Minute), expected: ActionKeep},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, PlanAction(Resource{LastUsedAt: test.usedAt}, now))
		})
	}
}

func TestRenewLoopOnlyRenewsRecentResource(t *testing.T) {
	redisServer := useCacheRedis(t)
	t.Cleanup(func() { redisServer.Del(renewLockKey) })
	var methods []string
	server := newCacheServer(t, func(writer http.ResponseWriter, request *http.Request) {
		methods = append(methods, request.Method)
		_, _ = writer.Write([]byte(`{}`))
	})
	setupCacheChannel(t, server.URL)
	recent := Resource{Name: "cachedContents/recent", Model: "gemini-2.5-pro", ChannelID: 24, LastUsedAt: time.Now().Add(-time.Minute), ExpireTime: time.Now().Add(time.Hour)}
	idle := Resource{Name: "cachedContents/idle", Model: "gemini-2.5-pro", ChannelID: 24, LastUsedAt: time.Now().Add(-time.Hour), ExpireTime: time.Now().Add(time.Hour)}
	recentKey := KeyFromDigest(24, "gemini-2.5-pro", "recent")
	idleKey := KeyFromDigest(24, "gemini-2.5-pro", "idle")
	require.NoError(t, StoreRecord(recentKey, recent))
	require.NoError(t, StoreRecord(idleKey, idle))
	RenewLoop(t.Context())
	assert.ElementsMatch(t, []string{http.MethodPatch, http.MethodDelete}, methods)
	_, recentFound := Lookup(24, "gemini-2.5-pro", "recent")
	_, idleFound := Lookup(24, "gemini-2.5-pro", "idle")
	assert.True(t, recentFound)
	assert.False(t, idleFound)
}

func TestRenewLoopUsesDistributedLock(t *testing.T) {
	redisServer := useCacheRedis(t)
	require.NoError(t, redisServer.Set(renewLockKey, "another-instance"))
	server := newCacheServer(t, func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusInternalServerError)
	})
	setupCacheChannel(t, server.URL)
	recent := Resource{Name: "cachedContents/locked", Model: "gemini-2.5-pro", ChannelID: 24, LastUsedAt: time.Now().Add(-time.Minute), ExpireTime: time.Now().Add(time.Hour)}
	require.NoError(t, StoreRecord(KeyFromDigest(24, recent.Model, "locked"), recent))
	RenewLoop(t.Context())
	assert.True(t, redisServer.Exists(renewLockKey))
}

func TestRenewLoopProcessesEveryChannel(t *testing.T) {
	useCacheRedis(t)
	var methods []string
	server := newCacheServer(t, func(writer http.ResponseWriter, request *http.Request) {
		methods = append(methods, request.Method)
		_, _ = writer.Write([]byte(`{}`))
	})
	setupCacheChannel(t, server.URL)
	secondBaseURL := server.URL
	secondChannel := &model.Channel{Id: 25, Type: constant.ChannelTypeGemini, Key: "second-key", Models: "gemini-3-pro", BaseURL: &secondBaseURL}
	require.NoError(t, model.DB.Create(secondChannel).Error)
	recent := Resource{Name: "cachedContents/second", Model: "gemini-3-pro", ChannelID: 25, LastUsedAt: time.Now(), ExpireTime: time.Now().Add(time.Hour)}
	require.NoError(t, StoreRecord(KeyFromDigest(25, recent.Model, "second"), recent))
	RenewLoop(t.Context())
	assert.Equal(t, []string{http.MethodPatch}, methods)
}

func TestLookupAndTouchPersistRecord(t *testing.T) {
	server := useCacheRedis(t)
	resource := Resource{Name: "cachedContents/cache-2", Model: "gemini-2.5-pro", CreatedAt: time.Now().Add(-time.Hour).UTC(), LastUsedAt: time.Now().Add(-20 * time.Minute).UTC()}
	prefix := PrefixDigest(resource.Model, []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "same"}}}})
	key := KeyFromDigest(24, resource.Model, prefix)
	require.NoError(t, StoreRecord(key, resource))
	found, ok := Lookup(24, resource.Model, prefix)
	require.True(t, ok)
	require.NotNil(t, found)
	assert.Equal(t, resource.Name, found.Name)
	require.NoError(t, Touch(key))
	touched, ok := Lookup(24, resource.Model, prefix)
	require.True(t, ok)
	assert.WithinDuration(t, time.Now(), touched.LastUsedAt, 2*time.Second)
	assert.Greater(t, server.TTL(key), time.Hour)
}

func TestConfigForUsesChannelBaseURLProxyAndFirstKey(t *testing.T) {
	baseURL := "https://gemini.example.test/"
	setting := `{"proxy":"http://127.0.0.1:8080"}`
	channel := &model.Channel{Id: 24, Key: "first-key\nsecond-key", BaseURL: &baseURL, Models: "gemini-3-pro,gemini-2.5-pro", Setting: &setting}
	config := ConfigFor(channel, "gemini-3-pro")
	assert.Equal(t, "https://gemini.example.test", config.BaseURL)
	assert.Equal(t, "v1beta", config.APIVersion)
	assert.Equal(t, "first-key", config.APIKey)
	assert.Equal(t, "http://127.0.0.1:8080", config.Proxy)
	assert.Equal(t, 24, config.ChannelID)
	assert.Equal(t, "gemini-3-pro", config.Model)
	assert.Equal(t, 30*time.Second, config.Timeout)
}

func TestConfigForHonorsVersionSettings(t *testing.T) {
	settings := model_setting.GetGeminiSettings()
	previous, existed := settings.VersionSettings["gemini-1.0-pro"]
	settings.VersionSettings["gemini-1.0-pro"] = "v1"
	t.Cleanup(func() {
		if existed {
			settings.VersionSettings["gemini-1.0-pro"] = previous
			return
		}
		delete(settings.VersionSettings, "gemini-1.0-pro")
	})
	baseURL := "https://gemini.example.test"
	channel := &model.Channel{Id: 24, Key: "key", BaseURL: &baseURL, Models: "gemini-1.0-pro"}
	assert.Equal(t, "v1", ConfigFor(channel, "gemini-1.0-pro").APIVersion)
}

func TestConfigForChannelUsesRelayInfo(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelId:         91,
		ChannelBaseUrl:    "https://lookup.example.test/",
		ApiKey:            "relay-key",
		ApiVersion:        "v1",
		UpstreamModelName: "gemini-3-pro",
		ChannelSetting:    dto.ChannelSettings{Proxy: "http://127.0.0.1:18080"},
	}}
	config := ConfigForChannel(info)
	assert.Equal(t, "https://lookup.example.test", config.BaseURL)
	assert.Equal(t, "v1", config.APIVersion)
	assert.Equal(t, "relay-key", config.APIKey)
	assert.Equal(t, "http://127.0.0.1:18080", config.Proxy)
	assert.Equal(t, 91, config.ChannelID)
	assert.Equal(t, "gemini-3-pro", config.Model)
	assert.Equal(t, 30*time.Second, config.Timeout)
}

func TestAttachCreatesAndReusesExplicitCache(t *testing.T) {
	useCacheRedis(t)
	setCachePolicy(t, geminicache_setting.Setting{Enabled: true, TTLSeconds: 3600, RenewIntervalMinutes: 5, MinimumTokens: 1})
	var createCount int
	server := newCacheServer(t, func(writer http.ResponseWriter, request *http.Request) {
		createCount++
		_, _ = writer.Write([]byte(`{"name":"cachedContents/attached","expireTime":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano) + `"}`))
	})
	info := cacheAttachInfo(server.URL)
	request := cacheAttachRequest()
	attached, err := Attach(t.Context(), info, request)
	require.NoError(t, err)
	require.NotNil(t, attached)
	assert.Equal(t, "cachedContents/attached", attached.CachedContent)
	assert.Len(t, attached.Contents, 1)
	assert.Equal(t, "latest", attached.Contents[0].Parts[0].Text)
	assert.Equal(t, 1, createCount)

	reused := cacheAttachRequest()
	attached, err = Attach(t.Context(), info, reused)
	require.NoError(t, err)
	require.NotNil(t, attached)
	assert.Equal(t, "cachedContents/attached", attached.CachedContent)
	assert.Equal(t, 1, createCount)
}

func TestAttachOnlyCachesContentsBeforeTheLastTurn(t *testing.T) {
	useCacheRedis(t)
	setCachePolicy(t, geminicache_setting.Setting{Enabled: true, TTLSeconds: 3600, RenewIntervalMinutes: 5, MinimumTokens: 1})
	var created cacheRequest
	server := newCacheServer(t, func(writer http.ResponseWriter, request *http.Request) {
		require.NoError(t, json.NewDecoder(request.Body).Decode(&created))
		_, _ = writer.Write([]byte(`{"name":"cachedContents/prefix-only","expireTime":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano) + `"}`))
	})
	_, err := Attach(t.Context(), cacheAttachInfo(server.URL), cacheAttachRequest())
	require.NoError(t, err)
	require.Len(t, created.Contents, 2)
	assert.Equal(t, "older turn", created.Contents[0].Parts[0].Text)
	assert.Equal(t, "older answer", created.Contents[1].Parts[0].Text)
}

func TestAttachLeavesRequestWhenCreationFails(t *testing.T) {
	useCacheRedis(t)
	setCachePolicy(t, geminicache_setting.Setting{Enabled: true, TTLSeconds: 3600, RenewIntervalMinutes: 5, MinimumTokens: 1})
	server := newCacheServer(t, func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusBadGateway)
	})
	request := cacheAttachRequest()
	attached, err := Attach(t.Context(), cacheAttachInfo(server.URL), request)
	require.NoError(t, err)
	assert.Empty(t, attached.CachedContent)
	assert.Len(t, attached.Contents, 3)
}

func TestMinimumTokensAndPrefixKeys(t *testing.T) {
	assert.Equal(t, 1024, MinimumTokens("gemini-2.5-pro"))
	assert.Equal(t, 4096, MinimumTokens("gemini-3-pro"))
	assert.Zero(t, MinimumTokens("gemini-2.0-flash"))
	contents := []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "same"}}}}
	assert.Equal(t, PrefixKey(24, "gemini-2.5-pro", contents), KeyFromDigest(24, "gemini-2.5-pro", PrefixDigest("gemini-2.5-pro", contents)))
	assert.NotEqual(t, PrefixKey(24, "gemini-2.5-pro", contents), PrefixKey(25, "gemini-2.5-pro", contents))
}

func cacheAttachInfo(baseURL string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:       constant.ChannelTypeGemini,
		ChannelId:         92,
		ChannelBaseUrl:    baseURL,
		ApiKey:            "attach-key",
		ApiVersion:        "v1beta",
		UpstreamModelName: "gemini-2.5-pro",
		ChannelSetting:    dto.ChannelSettings{GeminiExplicitCache: true},
	}}
}

func cacheAttachRequest() *dto.GeminiChatRequest {
	return &dto.GeminiChatRequest{
		SystemInstructions: &dto.GeminiChatContent{Parts: []dto.GeminiPart{{Text: "stable system"}}},
		Contents: []dto.GeminiChatContent{
			{Role: "user", Parts: []dto.GeminiPart{{Text: "older turn"}}},
			{Role: "model", Parts: []dto.GeminiPart{{Text: "older answer"}}},
			{Role: "user", Parts: []dto.GeminiPart{{Text: "latest"}}},
		},
	}
}

func setCachePolicy(t *testing.T, setting geminicache_setting.Setting) {
	t.Helper()
	previous := geminicache_setting.Get()
	registered, ok := config.GlobalConfig.Get("gemini_cache_setting").(*geminicache_setting.Setting)
	require.True(t, ok)
	require.NoError(t, config.UpdateConfigFromMap(registered, map[string]string{
		"enabled":                fmt.Sprintf("%t", setting.Enabled),
		"ttl_seconds":            fmt.Sprintf("%d", setting.TTLSeconds),
		"renew_interval_minutes": fmt.Sprintf("%d", setting.RenewIntervalMinutes),
		"minimum_tokens":         fmt.Sprintf("%d", setting.MinimumTokens),
	}))
	geminicache_setting.UpdateAndSync()
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(registered, map[string]string{
			"enabled":                fmt.Sprintf("%t", previous.Enabled),
			"ttl_seconds":            fmt.Sprintf("%d", previous.TTLSeconds),
			"renew_interval_minutes": fmt.Sprintf("%d", previous.RenewIntervalMinutes),
			"minimum_tokens":         fmt.Sprintf("%d", previous.MinimumTokens),
		}))
		geminicache_setting.UpdateAndSync()
	})
}

func setupCacheChannel(t *testing.T, serverURL string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	previousDB := model.DB
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	channel := &model.Channel{Id: 24, Type: constant.ChannelTypeGemini, Key: "key", Models: "gemini-2.5-pro", BaseURL: &serverURL}
	require.NoError(t, db.Create(channel).Error)
	t.Cleanup(func() { model.DB = previousDB })
}

type recordedRequest struct {
	method string
	path   string
	header string
	body   map[string]json.RawMessage
}

type cacheRequest struct {
	Model             string                  `json:"model"`
	Contents          []dto.GeminiChatContent `json:"contents"`
	SystemInstruction *dto.GeminiChatContent  `json:"systemInstruction"`
	TTL               string                  `json:"ttl"`
}

func newCacheServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func decodeRequest(t *testing.T, request *http.Request) map[string]json.RawMessage {
	t.Helper()
	if request.Body == nil || request.ContentLength == 0 {
		return map[string]json.RawMessage{}
	}
	var body map[string]json.RawMessage
	require.NoError(t, json.NewDecoder(request.Body).Decode(&body))
	return body
}

func useCacheRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	common.RDB = client
	t.Cleanup(func() {
		_ = client.Close()
		common.RDB = previousClient
		common.RedisEnabled = previousEnabled
	})
	return server
}
