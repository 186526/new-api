package batch_settlement_setting

import (
	"testing"

	"github.com/186526/new-api/setting/config"
	"github.com/stretchr/testify/require"
)

func TestDefaultsAndValidation(t *testing.T) {
	setting = defaultSetting
	UpdateAndSync()

	require.Equal(t, defaultSetting, Get())
	require.NotNil(t, config.GlobalConfig.Get(ConfigName))

	setting = Setting{
		SettleEnabled:       false,
		PollIntervalSeconds: 0,
		MaxTrackSeconds:     -1,
		PrechargePerRequest: -1,
	}
	UpdateAndSync()
	require.Equal(t, Setting{
		SettleEnabled:       false,
		PollIntervalSeconds: defaultSetting.PollIntervalSeconds,
		MaxTrackSeconds:     defaultSetting.MaxTrackSeconds,
		PrechargePerRequest: defaultSetting.PrechargePerRequest,
	}, Get())

	setting = defaultSetting
	UpdateAndSync()
}
func TestDefaultDollarsPreserveOldInternalQuota(t *testing.T) {
	policy := defaultSetting
	amount, err := policy.FallbackQuota()
	require.NoError(t, err)
	require.Equal(t, 1000, amount)
	policy.PrechargePerRequest = 17
	amount, err = policy.FallbackQuota()
	require.NoError(t, err)
	require.Equal(t, 17, amount)
	policy.PricingVersion = 2
	amount, err = policy.FallbackQuota()
	require.NoError(t, err)
	require.Equal(t, 1000, amount)
}
