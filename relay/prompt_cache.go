package relay

import (
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/setting/cache_setting"
)

// promptCachePolicy reads the gateway's cache setting for one request. The
// breakpoint limit stays at Anthropic's four whatever the setting stores: the
// upstream answers 400 to a fifth marker.
func promptCachePolicy() relayconvert.CachePolicy {
	setting := cache_setting.Get()
	return relayconvert.CachePolicy{
		Inject:       setting.AutoInject,
		System:       setting.InjectSystem,
		Tools:        setting.InjectTools,
		Turn:         setting.InjectTurn,
		MinimumToken: setting.MinimumTokens,
		Limit:        setting.MaxBreakpoints,
	}
}
