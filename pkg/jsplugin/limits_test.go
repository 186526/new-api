package jsplugin

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/MoeForge/moejs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfiguredPool(t *testing.T) {
	t.Cleanup(common.LoadPluginLimits)
	t.Setenv("PLUGIN_CONCURRENCY", "4")
	t.Setenv("PLUGIN_MAX_PARKED", "17")
	t.Setenv("PLUGIN_IDLE_POOL_SIZE", "3")
	common.LoadPluginLimits()
	plugin, err := Compile("export function value(){return 42}", Options{})
	require.NoError(t, err)
	require.Equal(t, RuntimeStats{Concurrency: 4, IdleLimit: 3, ParkedLimit: 17, Idle: 1}, plugin.Stats())
}

func TestEngineMemoryLimitFollowsSetting(t *testing.T) {
	previous := constant.PluginMemoryLimitMB
	t.Cleanup(func() { constant.PluginMemoryLimitMB = previous })
	// Many small objects: past the limit the runtime stops the call, where a
	// single large ArrayBuffer would throw a RangeError instead.
	const source = `export function run(n) { const keep = []; for (let i = 0; i < n; i++) keep.push({i}); return keep.length; }`

	constant.PluginMemoryLimitMB = 8
	limited, err := Compile(source, Options{Key: "memory", Version: "1", Concurrency: 1})
	require.NoError(t, err)
	_, err = limited.Call(t.Context(), "run", 400_000)
	require.ErrorIs(t, err, moejs.ErrMemoryLimit)

	constant.PluginMemoryLimitMB = 0
	unlimited, err := Compile(source, Options{Key: "memory", Version: "1", Concurrency: 1})
	require.NoError(t, err)
	value, err := unlimited.Call(t.Context(), "run", 400_000)
	require.NoError(t, err, "0 means no limit")
	assert.Equal(t, int64(400_000), value)
}

func TestEngineLimitsFollowSettingsAfterCompile(t *testing.T) {
	prevConcurrency := constant.PluginConcurrency
	prevMaxParked := constant.PluginMaxParked
	prevIdlePool := constant.PluginIdlePoolSize
	t.Cleanup(func() {
		constant.PluginConcurrency = prevConcurrency
		constant.PluginMaxParked = prevMaxParked
		constant.PluginIdlePoolSize = prevIdlePool
	})

	// Compile before host env settings are loaded, as embedded built-in plugins
	// do in init() before common.InitEnv().
	var initialized atomic.Int64
	entered := make(chan struct{}, 4)
	releaseNow := make(chan struct{})
	engine, err := Compile(`
console.log("init");
export function slow() { utils.unixNow(); return 1; }
export function fetchOnce() { return utils.fetch({url: "https://api.example/slow"}).status; }
export function plain() { return 42; }
`, Options{
		Key:     "host-limits",
		Version: "1",
		Log:     func(string) { initialized.Add(1) },
		Now: func() time.Time {
			entered <- struct{}{}
			<-releaseNow
			return time.Unix(1, 0)
		},
	})
	require.NoError(t, err)

	constant.PluginConcurrency = 2
	constant.PluginMaxParked = 3
	constant.PluginIdlePoolSize = 1

	// Concurrency setting caps active JS calls at 2 even though engine was
	// compiled before PluginConcurrency was set.
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			_, callErr := engine.Call(t.Context(), "slow")
			assert.NoError(t, callErr)
		})
	}
	for range 2 {
		<-entered
	}
	_, err = engine.CallPathWithAdmissionTimeout(t.Context(), time.Nanosecond, "plain", nil)
	require.ErrorIs(t, err, ErrCallAdmissionTimeout)
	close(releaseNow)
	wg.Wait()

	// IdlePoolSize = 1 retained only one of the two runtimes; running 2
	// concurrent calls again must initialize one new runtime.
	assert.Equal(t, int64(2), initialized.Load())
	releaseNow = make(chan struct{})
	for range 2 {
		wg.Go(func() {
			_, callErr := engine.Call(t.Context(), "slow")
			assert.NoError(t, callErr)
		})
	}
	for range 2 {
		<-entered
	}
	close(releaseNow)
	wg.Wait()
	assert.Equal(t, int64(3), initialized.Load())

	// MaxParked = 3 lets 3 fetches park concurrently while both JS slots stay
	// free; 2 more fetches fill the 2 JS slots and block a 6th call.
	fetchEntered := make(chan struct{}, 5)
	fetchRelease := make(chan struct{})
	fetchCtx := WithFetcher(t.Context(), func(context.Context, FetchRequest) (FetchResponse, error) {
		fetchEntered <- struct{}{}
		<-fetchRelease
		return FetchResponse{Status: http.StatusOK}, nil
	})
	var fetchWG sync.WaitGroup
	for range 3 {
		fetchWG.Go(func() {
			_, callErr := engine.Call(fetchCtx, "fetchOnce")
			assert.NoError(t, callErr)
		})
	}
	for range 3 {
		<-fetchEntered
	}

	releaseNow = make(chan struct{})
	for range 2 {
		wg.Go(func() {
			_, callErr := engine.Call(t.Context(), "slow")
			assert.NoError(t, callErr)
		})
	}
	for range 2 {
		<-entered
	}
	close(releaseNow)
	wg.Wait()

	for range 2 {
		fetchWG.Go(func() {
			_, callErr := engine.Call(fetchCtx, "fetchOnce")
			assert.NoError(t, callErr)
		})
	}
	for range 2 {
		<-fetchEntered
	}
	_, err = engine.CallPathWithAdmissionTimeout(t.Context(), time.Nanosecond, "plain", nil)
	require.ErrorIs(t, err, ErrCallAdmissionTimeout)

	close(fetchRelease)
	fetchWG.Wait()
	value, err := engine.Call(t.Context(), "plain")
	require.NoError(t, err)
	assert.Equal(t, int64(42), value)
}
