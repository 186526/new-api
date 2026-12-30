package hookjs

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"
)

type Plugin struct {
	pool    *instancePool[runner]
	factory runnerFactory
	program string
	timeout time.Duration
}

func (p *Plugin) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), instanceCloseTimeout)
	defer cancel()
	return p.pool.close(ctx)
}

type pluginHost = func(string, json.RawMessage) (json.RawMessage, error)

var configuredEngine atomic.Pointer[string]

// SyncPluginEngine also runs on admin nodes that never serve relay requests.
func SyncPluginEngine(raw string) {
	var config scriptConfig
	if json.Unmarshal([]byte(raw), &config) == nil && config.Runtime.validate() == nil {
		engine := config.Runtime.PluginEngine
		configuredEngine.Store(&engine)
	}
}

func PluginEngine() string {
	if engine := configuredEngine.Load(); engine != nil && *engine != "" {
		return *engine
	}
	if scripts := activeScripts.Load(); scripts != nil && scripts.limits.PluginEngine != "" {
		return scripts.limits.PluginEngine
	}
	if Bundled() {
		return "quickjs_worker"
	}
	return "moejs"
}

var ErrRejected = errors.New("gateway policy rejected request")
