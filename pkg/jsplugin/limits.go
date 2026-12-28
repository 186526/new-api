package jsplugin

import (
	"math"
	"runtime"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pluginkit"
)

func pluginMemoryLimit() int64 {
	return min(int64(max(constant.PluginMemoryLimitMB, 0)), math.MaxInt64>>20) << 20
}

func pluginConcurrency() int {
	if constant.PluginConcurrency > 0 {
		return min(constant.PluginConcurrency, 65536)
	}
	return min(32, max(DefaultConcurrency, runtime.GOMAXPROCS(0)))
}

func pluginIdle(concurrency int) int {
	if constant.PluginIdlePoolSize > 0 {
		return min(constant.PluginIdlePoolSize, 65536)
	}
	return concurrency
}

func pluginParked(concurrency int) int {
	if constant.PluginMaxParked > 0 {
		return min(constant.PluginMaxParked, 65536)
	}
	return max(64, min(concurrency, math.MaxInt/4)*4)
}

func ConfigureHost(paramOverride pluginkit.ParamOverrideFunc) {
	pluginkit.Configure(pluginkit.Host{
		ParamOverride:           paramOverride,
		MemoryLimit:             pluginMemoryLimit,
		Concurrency:             pluginConcurrency,
		IdlePoolSize:            func() int { return min(constant.PluginIdlePoolSize, 65536) },
		MaxParked:               func() int { return min(constant.PluginMaxParked, 65536) },
		MaxRequestBodyBytes:     func() int { return constant.MaxRequestBodyMB << 20 },
		MaxStreamEventBytes:     func() int { return constant.StreamScannerMaxBufferMB << 20 },
		ReservedRouteNamespaces: reservedRouteNamespaces,
		ReservedKeys:            []string{"api"},
	})
}

type RuntimeStats struct {
	Running     int    `json:"running"`
	Waiting     int64  `json:"waiting"`
	Rejected    uint64 `json:"rejected"`
	Parked      int    `json:"parked"`
	Idle        int    `json:"idle"`
	Concurrency int    `json:"concurrency"`
	IdleLimit   int    `json:"idle_limit"`
	ParkedLimit int    `json:"parked_limit"`
}

func (engine *Engine) Stats() RuntimeStats {
	engine.slotMu.Lock()
	running, waiting, parked := engine.active, len(engine.waiters), engine.parked
	engine.slotMu.Unlock()
	engine.poolMu.Lock()
	idle := len(engine.idle)
	engine.poolMu.Unlock()
	return RuntimeStats{Running: running, Waiting: int64(waiting), Rejected: engine.rejected.Load(),
		Parked: parked, Idle: idle, Concurrency: engine.concurrencyLimit(), IdleLimit: engine.idlePoolLimit(), ParkedLimit: engine.maxParkedLimit()}
}
