package batch_settlement_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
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
