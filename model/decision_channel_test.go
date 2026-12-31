package model

import (
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestDecisionChannelRoundTrip(t *testing.T) {
	setupChannelStatusTest(t)
	source := Channel{
		Type: constant.ChannelTypeOpenAI, Key: "test-a\ntest-b", Name: "local", Group: "team,default", Models: "jev-latest,jev-v2", UsedQuota: 992,
		BaseURL: common.GetPointer("https://local.invalid"), Weight: common.GetPointer(uint(14)), Priority: common.GetPointer(int64(6)), Tag: common.GetPointer("fast"),
		ModelMapping: common.GetPointer(`{"jev-latest":"jev-v2"}`), ParamOverride: common.GetPointer(`{"a":1}`), HeaderOverride: common.GetPointer(`{"X-Test":"yes"}`), StatusCodeMapping: common.GetPointer(`{"501":"502"}`),
		ChannelInfo: ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyPollingIndex: 1, MultiKeyStatusList: map[int]int{0: 2}, MultiKeyMode: constant.MultiKeyModePolling},
	}
	require.NoError(t, DB.Create(&source).Error)
	prior, err := GetChannelById(source.Id, true)
	require.NoError(t, err)
	for _, restore := range []bool{false, true} {
		require.NoError(t, ConvertTypeSafeChannel(source.Id, restore))
		channel, err := GetChannelById(source.Id, true)
		require.NoError(t, err)
		expected := *prior
		if !restore {
			expected.Type = constant.ChannelTypeTypeSafe
		}
		require.Equal(t, &expected, channel)
		for _, group := range source.GetGroups() {
			for _, name := range source.GetModels() {
				require.True(t, IsChannelEnabledForGroupModel(group, name, source.Id))
			}
		}
		require.Error(t, ConvertTypeSafeChannel(source.Id, restore))
	}
}

func TestDecisionChannelMigrationRefusesMixedOrOtherChannels(t *testing.T) {
	setupChannelStatusTest(t)
	for _, source := range []Channel{
		{Type: constant.ChannelTypeOpenAI, Models: "jev-latest,gpt-6-luna"},
		{Type: constant.ChannelTypeNewAPI, Models: "jev-latest"},
		{Type: constant.ChannelTypeAdvancedCustom, Models: "jev-latest"},
		{Type: constant.ChannelTypeOpenAI, Models: ""},
	} {
		require.NoError(t, DB.Create(&source).Error)
		require.Error(t, ConvertTypeSafeChannel(source.Id, false))
		actual, err := GetChannelById(source.Id, true)
		require.NoError(t, err)
		require.Equal(t, source.Type, actual.Type)
	}
}

func TestDecisionChannelMigrationRollsBackAbilities(t *testing.T) {
	setupChannelStatusTest(t)
	source := Channel{Type: constant.ChannelTypeOpenAI, Models: "jev-latest", Group: "default"}
	require.NoError(t, DB.Create(&source).Error)
	require.NoError(t, source.UpdateAbilities(nil))
	require.NoError(t, DB.Exec(`CREATE TRIGGER fail_decision_abilities BEFORE INSERT ON abilities BEGIN SELECT RAISE(ABORT,'unable to refresh abilities'); END`).Error)
	t.Cleanup(func() { require.NoError(t, DB.Exec("DROP TRIGGER fail_decision_abilities").Error) })
	require.ErrorContains(t, ConvertTypeSafeChannel(source.Id, false), "unable to refresh abilities")
	actual, err := GetChannelById(source.Id, true)
	require.NoError(t, err)
	require.Equal(t, constant.ChannelTypeOpenAI, actual.Type)
	require.True(t, IsChannelEnabledForGroupModel("default", "jev-latest", source.Id))
}
