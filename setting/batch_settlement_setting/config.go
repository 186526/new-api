// Package batch_settlement_setting configures how forwarded OpenAI batches are
// charged after their output files become available.
package batch_settlement_setting

import (
	"math"
	"sync/atomic"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/setting/config"
)

// Setting is the persisted batch settlement policy.
type Setting struct {
	SettleEnabled       bool    `json:"batch_settle_enabled"`
	PollIntervalSeconds int     `json:"poll_interval_seconds"`
	MaxTrackSeconds     int     `json:"max_track_seconds"`
	PricingVersion      int     `json:"pricing_version"`
	FallbackUSD         float64 `json:"fallback_usd"`
	PrechargePerRequest float64 `json:"precharge_per_request"`
}

// ConfigName is the option-group prefix registered with setting/config.
const ConfigName = "batch_settlement_setting"

var defaultSetting = Setting{
	SettleEnabled:       true,
	PollIntervalSeconds: 60,
	MaxTrackSeconds:     86400,
	PrechargePerRequest: -1,
	FallbackUSD:         0.002,
}

var setting = defaultSetting
var active atomic.Value

func init() {
	active.Store(setting)
	config.GlobalConfig.Register(ConfigName, &setting)
}

// Get returns the active policy as a copy.
func Get() Setting {
	return active.Load().(Setting)
}

// UpdateAndSync publishes validated values after the option group changes.
func UpdateAndSync() {
	next := setting
	if next.PollIntervalSeconds <= 0 {
		next.PollIntervalSeconds = defaultSetting.PollIntervalSeconds
	}
	if next.MaxTrackSeconds <= 0 {
		next.MaxTrackSeconds = defaultSetting.MaxTrackSeconds
	}
	if next.PrechargePerRequest < 0 || math.IsNaN(next.PrechargePerRequest) || math.IsInf(next.PrechargePerRequest, 0) {
		next.PrechargePerRequest = defaultSetting.PrechargePerRequest
	}
	if next.FallbackUSD < 0 || math.IsInf(next.FallbackUSD, 0) || math.IsNaN(next.FallbackUSD) {
		next.FallbackUSD = defaultSetting.FallbackUSD
	}
	active.Store(next)
}

// Version zero distinguishes an explicitly persisted legacy value (including zero)
// from an installation that never configured the old internal quota field.
func (policy Setting) FallbackQuota() (int, error) {
	if policy.PricingVersion != 2 && policy.PrechargePerRequest >= 0 {
		return common.QuotaFromFloatStrict(policy.PrechargePerRequest)
	}
	return common.QuotaFromFloatStrict(policy.FallbackUSD * common.QuotaPerUnit)
}
