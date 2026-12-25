package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func resetUserHookCache(t *testing.T) {
	t.Helper()
	userHookCache.Lock()
	userHookCache.entries = map[int]cachedUserHook{}
	userHookCache.Unlock()
	t.Cleanup(func() {
		userHookCache.Lock()
		userHookCache.entries = map[int]cachedUserHook{}
		userHookCache.Unlock()
	})
}

func createUserHookRow(t *testing.T, userId int, name string) *UserHook {
	t.Helper()
	hook := &UserHook{UserId: userId, Name: name, Mode: UserHookModeGateway, Enabled: true, Script: "function requestHook() { return { action: 'pass' } }"}
	require.NoError(t, CreateUserHook(hook))
	return hook
}

func TestUserHookOwnershipAndRevision(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&UserHook{}))
	resetUserHookCache(t)
	hook := createUserHookRow(t, 101, "mine")
	require.EqualValues(t, 1, hook.Revision)
	assert.Positive(t, hook.CreatedTime)

	_, err := GetUserHook(202, hook.Id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	updated, err := UpdateUserHook(101, hook.Id, 1, func(h *UserHook) error {
		h.Name = "renamed"
		h.Script = "function requestHook() { return { action: 'reject', status: 403 } }"
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, "renamed", updated.Name)
	require.EqualValues(t, 2, updated.Revision)

	_, err = UpdateUserHook(101, hook.Id, 1, func(*UserHook) error { return nil })
	require.ErrorIs(t, err, ErrUserHookRevisionConflict)

	stored, err := GetUserHook(101, hook.Id)
	require.NoError(t, err)
	assert.Equal(t, "renamed", stored.Name)
	require.EqualValues(t, 2, stored.Revision)

	_, err = UpdateUserHook(202, hook.Id, 2, func(*UserHook) error { return nil })
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestUserHookCountAndBinding(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&UserHook{}))
	require.NoError(t, DB.Exec("DELETE FROM user_hooks").Error)
	resetUserHookCache(t)
	first := createUserHookRow(t, 101, "first")
	createUserHookRow(t, 101, "second")
	createUserHookRow(t, 202, "other")

	count, err := CountUserHooks(101)
	require.NoError(t, err)
	assert.EqualValues(t, 2, count)
	listed, err := ListUserHooks(101)
	require.NoError(t, err)
	require.Len(t, listed, 2)
	assert.Less(t, listed[0].Id, listed[1].Id)

	token := createReserveTestToken(t, 10)
	require.NoError(t, DB.Model(&Token{}).Where("id = ?", token.Id).Update("user_id", 101).Error)
	token.UserId = 101
	token.HookUserScriptId = first.Id
	token.HookUserScriptEnabled = true
	require.NoError(t, token.Update())

	bound, err := CountUserHookBindings(101, first.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 1, bound)
	foreign, err := CountUserHookBindings(202, first.Id)
	require.NoError(t, err)
	assert.Zero(t, foreign)

	unbound, err := UnbindUserHookFromTokens(101, first.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 1, unbound)
	stored := getTokenFromDB(t, token.Id)
	assert.Zero(t, stored.HookUserScriptId)
	assert.False(t, stored.HookUserScriptEnabled)
}

func TestCachedUserHookForTokenFilters(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&UserHook{}))
	resetUserHookCache(t)
	hook := createUserHookRow(t, 301, "gateway")

	tests := []struct {
		name string
		tok  Token
		want bool
	}{
		{"bound and enabled", Token{UserId: 301, HookUserScriptId: hook.Id, HookUserScriptEnabled: true}, true},
		{"switch off", Token{UserId: 301, HookUserScriptId: hook.Id, HookUserScriptEnabled: false}, false},
		{"no hook", Token{UserId: 301, HookUserScriptEnabled: true}, false},
		{"foreign owner", Token{UserId: 302, HookUserScriptId: hook.Id, HookUserScriptEnabled: true}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CachedUserHookForToken(&tc.tok)
			assert.Equal(t, tc.want, ok)
			if tc.want {
				require.NotNil(t, got)
				assert.Equal(t, hook.Id, got.Id)
			}
		})
	}
	_, ok := CachedUserHookForToken(nil)
	assert.False(t, ok)

	require.NoError(t, DB.Model(&UserHook{}).Where("id = ?", hook.Id).Update("enabled", false).Error)
	InvalidateUserHookCache(hook.Id)
	_, ok = CachedUserHook(301, hook.Id)
	assert.True(t, ok)
	_, ok = CachedUserHookForToken(&Token{UserId: 301, HookUserScriptId: hook.Id, HookUserScriptEnabled: true})
	assert.False(t, ok)
}

func TestUserHookCacheReloadsChangedRevision(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&UserHook{}))
	resetUserHookCache(t)
	hook := createUserHookRow(t, 401, "cached")

	cached, ok := CachedUserHook(401, hook.Id)
	require.True(t, ok)
	assert.Equal(t, "cached", cached.Name)

	expireUserHookCacheEntry(t, hook.Id)
	_, ok = CachedUserHook(401, hook.Id)
	require.True(t, ok)

	require.NoError(t, DB.Model(&UserHook{}).Where("id = ?", hook.Id).Updates(map[string]any{"name": "edited", "revision": 2}).Error)
	expireUserHookCacheEntry(t, hook.Id)
	got, ok := CachedUserHook(401, hook.Id)
	require.True(t, ok)
	assert.Equal(t, "edited", got.Name)
	require.EqualValues(t, 2, got.Revision)
}

func expireUserHookCacheEntry(t *testing.T, id int) {
	t.Helper()
	userHookCache.Lock()
	defer userHookCache.Unlock()
	entry := userHookCache.entries[id]
	entry.loadedAt = time.Now().Add(-userHookCacheTTL)
	userHookCache.entries[id] = entry
}

func TestInvalidateUserHookCacheClearsAndSkipsPublishWithoutRedis(t *testing.T) {
	resetUserHookCache(t)
	storeUserHook(UserHook{Id: 501, UserId: 401, Name: "x", Enabled: true})

	oldEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldEnabled })

	InvalidateUserHookCache(501)
	userHookCache.RLock()
	_, present := userHookCache.entries[501]
	userHookCache.RUnlock()
	assert.False(t, present)

	storeUserHook(UserHook{Id: 502, UserId: 401, Name: "y", Enabled: true})
	applyUserHookSync("502")
	applyUserHookSync("not-a-number")
	userHookCache.RLock()
	_, present = userHookCache.entries[502]
	userHookCache.RUnlock()
	assert.False(t, present)
}
