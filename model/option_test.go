package model

import (
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/setting/config"
	"github.com/186526/new-api/setting/user_hook"
	"github.com/186526/new-api/setting/websearch_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateOptionMapRepublishesWebSearchCandidateOrder checks that the layered
// config branch of updateOptionMap reaches websearch_setting.UpdateAndSync, so
// the new order is readable without a restart.
func TestUpdateOptionMapRepublishesWebSearchCandidateOrder(t *testing.T) {
	originalMap := common.OptionMap
	savedConfigs := config.GlobalConfig.ExportAllConfigs()
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		common.OptionMap = originalMap
		require.NoError(t, config.GlobalConfig.LoadFromDB(savedConfigs))
		// LoadFromDB writes the struct but does not publish it.
		require.NoError(t, websearch_setting.UpdateAndSync())
	})

	require.NoError(t, updateOptionMap("websearch_setting.candidate_order", "exa,local"))

	assert.Equal(t, "exa,local", common.OptionMap["websearch_setting.candidate_order"])
	assert.Equal(t, []string{"exa", "local"}, websearch_setting.ProviderOrder())
}

func TestWebSearchInvalidBulkOptionsKeepPublishedSettings(t *testing.T) {
	originalMap := common.OptionMap
	savedConfigs := config.GlobalConfig.ExportAllConfigs()
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		common.OptionMap = originalMap
		require.NoError(t, config.GlobalConfig.LoadFromDB(savedConfigs))
		require.NoError(t, websearch_setting.UpdateAndSync())
	})

	const ttlKey = "websearch_setting.search_cache_ttl_seconds"
	const retryKey = "websearch_setting.retry_attempts"
	require.NoError(t, applyWebSearchOptions(map[string]string{ttlKey: "-1", retryKey: "0"}))
	require.ErrorContains(t, UpdateOptionsBulk(map[string]string{ttlKey: "30", retryKey: "1.5"}), "retry_attempts")
	require.ErrorContains(t, updateOptionMap(ttlKey, "-2"), "search_cache_ttl_seconds")
	assert.Equal(t, "-1", common.OptionMap[ttlKey])
	assert.Equal(t, "0", common.OptionMap[retryKey])
	assert.Equal(t, -1, websearch_setting.Get().SearchCacheTTLSeconds)
	assert.Zero(t, websearch_setting.Get().RetryAttempts)
}

func TestWebSearchGroupPoliciesInvalidSyncKeepsPublishedRules(t *testing.T) {
	previousOptions := common.OptionMap
	previousPolicies := websearch_setting.Get().GroupPolicies
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		common.OptionMap = previousOptions
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{websearch_setting.GroupPoliciesOptionKey: previousPolicies}))
		require.NoError(t, websearch_setting.UpdateAndSync())
	})

	key := websearch_setting.GroupPoliciesOptionKey
	const valid = `{"default":{"tools/fetch":{"mode":"disabled"}}}`
	require.NoError(t, updateOptionMap(key, valid))
	require.Error(t, updateOptionMap(key, `{"default":{"tools/fetch":{"mode":"wrong"}}}`))
	assert.Equal(t, valid, common.OptionMap[key])
	assert.Equal(t, websearch_setting.GroupPolicyDisabled, websearch_setting.Get().GroupPolicyMode("default", "tools/fetch"))

	require.NoError(t, updateOptionMap(key, `{}`))
	assert.Equal(t, websearch_setting.GroupPolicyInherit, websearch_setting.Get().GroupPolicyMode("default", "tools/fetch"))
}

// TestUpdateOptionMapPublishesUserHookSwitch checks that a saved user_hook
// option reaches the live policy without waiting for the reload interval.
func TestUpdateOptionMapPublishesUserHookSwitch(t *testing.T) {
	isolateUserHookOptions(t)
	require.NoError(t, updateOptionMap("user_hook.enabled", "true"))

	assert.Equal(t, "true", common.OptionMap["user_hook.enabled"])
	assert.True(t, user_hook.Get().Enabled)
}

func isolateUserHookOptions(t *testing.T) {
	t.Helper()
	originalMap := common.OptionMap
	savedConfigs := config.GlobalConfig.ExportAllConfigs()
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		common.OptionMap = originalMap
		require.NoError(t, config.GlobalConfig.LoadFromDB(savedConfigs))
		user_hook.UpdateAndSync()
	})
}

func TestUserHookPolicyBatchValidation(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	isolateUserHookOptions(t)
	before := user_hook.Get()
	for _, options := range []map[string]string{
		{"user_hook.enabled": "true", "user_hook.allowed_groups": `["vip",42]`},
		{"user_hook.enabled": "true", "user_hook.allowed_groups": `[null]`},
		{"user_hook.enabled": "invalid", "user_hook.allowed_groups": `["vip"]`},
	} {
		require.Error(t, UpdateOptionsBulk(options))
		requireOptionMissing(t, db, "user_hook.enabled")
		requireOptionMissing(t, db, "user_hook.allowed_groups")
		require.Empty(t, common.OptionMap)
		require.Equal(t, before, user_hook.Get())
	}
}

func TestUserHookPolicyReloadKeepsLastValidPolicy(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	isolateUserHookOptions(t)
	previousPolicy := CurrentRequestPolicy()
	t.Cleanup(func() { require.NoError(t, publishRequestPolicy(previousPolicy)) })
	require.NoError(t, UpdateOptionsBulk(map[string]string{
		"user_hook.enabled": "false", "user_hook.allowed_groups": "[]",
	}))
	require.NoError(t, db.Save(&Option{Key: "user_hook.enabled", Value: "true"}).Error)
	require.NoError(t, db.Save(&Option{Key: "user_hook.allowed_groups", Value: `["vip",42]`}).Error)
	loadOptionsFromDatabase()
	require.False(t, user_hook.Get().Enabled)
	require.Equal(t, "false", common.OptionMap["user_hook.enabled"])
	require.Equal(t, "[]", common.OptionMap["user_hook.allowed_groups"])

	require.NoError(t, db.Save(&Option{Key: "user_hook.allowed_groups", Value: `["vip"]`}).Error)
	loadOptionsFromDatabase()
	require.True(t, user_hook.AvailableFor("vip"))
	require.False(t, user_hook.AvailableFor("default"))
}

func TestUserHookPolicyBatchRollbackAndRetry(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	isolateUserHookOptions(t)
	require.NoError(t, UpdateOptionsBulk(map[string]string{
		"user_hook.enabled": "false", "user_hook.allowed_groups": "null",
	}))
	require.NoError(t, db.Exec(`CREATE TRIGGER deny_groups BEFORE UPDATE ON options
		WHEN NEW.key = 'user_hook.allowed_groups' BEGIN SELECT RAISE(ABORT, 'denied'); END`).Error)
	policy := map[string]string{"user_hook.enabled": "true", "user_hook.allowed_groups": `["vip"]`}
	require.ErrorContains(t, UpdateOptionsBulk(policy), "denied")
	require.Equal(t, "false", requireOptionValue(t, db, "user_hook.enabled"))
	require.Equal(t, "null", requireOptionValue(t, db, "user_hook.allowed_groups"))
	require.False(t, user_hook.Get().Enabled)
	require.Equal(t, "false", common.OptionMap["user_hook.enabled"])

	require.NoError(t, db.Exec("DROP TRIGGER deny_groups").Error)
	require.NoError(t, UpdateOptionsBulk(policy))
	require.Equal(t, policy, common.OptionMap)
	require.True(t, user_hook.AvailableFor("vip"))
	require.False(t, user_hook.AvailableFor("default"))
}
