package model

import (
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/setting/decision_setting"
	"github.com/stretchr/testify/require"
)

func TestDecisionAliasCannotShadowChannelModels(t *testing.T) {
	setupChannelStatusTest(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	require.NoError(t, DB.Create(&Ability{Group: "test", Model: "existing", ChannelId: 1, Enabled: true}).Error)
	for _, save := range []func(map[string]string) error{UpdateRequestPolicyOptions, UpdateOptionsBulk} {
		err := save(map[string]string{decision_setting.AliasesKey: `[{"name":"existing","members":[{"model":"jev-example"}]}]`})
		require.ErrorContains(t, err, "conflicts with a channel model")
		var count int64
		require.NoError(t, DB.Model(&Option{}).Where("key = ?", decision_setting.AliasesKey).Count(&count).Error)
		require.Zero(t, count)
	}
}

func TestDecisionBoundLimits(t *testing.T) {
	raw := `{"decision":{"max_questions":40,"media":["image","remote"],"models":{"jev-test":{"max_questions":12,"media":["image"]}}}}`
	bound := BoundChannel{Type: constant.ChannelTypeTypeSafe}
	bound.addDecision("jev-test", &raw)
	require.Len(t, bound.Decisions, 1)
	require.Equal(t, 12, bound.Decisions[0].MaxQuestions)
	require.Equal(t, []string{"image"}, bound.Decisions[0].Media)
}
