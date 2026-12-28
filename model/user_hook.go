package model

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

const (
	UserHookModeGateway = "gateway"
	UserHookModeRedact  = "redact"

	userHookSyncChannel = "user_hook_sync"
	userHookCacheTTL    = 30 * time.Second
)

// ErrUserHookRevisionConflict reports that another writer changed the script
// after the caller read it.
var ErrUserHookRevisionConflict = errors.New("user hook was changed by another save")

// UserHook is a script a user wrote for their own API keys. Global scripts live
// in the hookjs option group instead, so a user save never touches them.
type UserHook struct {
	Id          int    `json:"id"`
	UserId      int    `json:"user_id" gorm:"index;not null"`
	Name        string `json:"name" gorm:"size:128;not null"`
	Description string `json:"description" gorm:"size:512"`
	Mode        string `json:"mode" gorm:"size:32;not null"`
	Enabled     bool   `json:"enabled" gorm:"not null;default:true"`
	Script      string `json:"script" gorm:"type:text;not null"`
	Revision    int64  `json:"revision" gorm:"not null;default:1"`
	CreatedTime int64  `json:"created_time"`
	UpdatedTime int64  `json:"updated_time"`
}

func CountUserHooks(userId int) (int64, error) {
	var count int64
	err := DB.Model(&UserHook{}).Where("user_id = ?", userId).Count(&count).Error
	return count, err
}

func CreateUserHook(hook *UserHook) error {
	now := time.Now().Unix()
	hook.CreatedTime = now
	hook.UpdatedTime = now
	if hook.Revision <= 0 {
		hook.Revision = 1
	}
	if hook.Enabled {
		return DB.Create(hook).Error
	}
	// GORM replaces false with the column default on insert. Restore the
	// explicit choice before the new script becomes visible to other readers.
	draft := *hook
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&draft).Error; err != nil {
			return err
		}
		draft.Enabled = false
		return tx.Model(&draft).UpdateColumn("enabled", false).Error
	})
	if err == nil {
		*hook = draft
	}
	return err
}

func ListUserHooks(userId int) ([]UserHook, error) {
	var hooks []UserHook
	err := DB.Where("user_id = ?", userId).Order("id").Find(&hooks).Error
	return hooks, err
}

func GetUserHook(userId, id int) (*UserHook, error) {
	var hook UserHook
	err := DB.Where("id = ? AND user_id = ?", id, userId).Take(&hook).Error
	if err != nil {
		return nil, err
	}
	return &hook, nil
}

// UpdateUserHook applies update to a copy and writes it only while the row
// still carries expectedRevision, so two editors cannot silently overwrite each
// other.
func UpdateUserHook(userId, id int, expectedRevision int64, update func(*UserHook) error) (*UserHook, error) {
	current, err := GetUserHook(userId, id)
	if err != nil {
		return nil, err
	}
	next := *current
	if err := update(&next); err != nil {
		return nil, err
	}
	next.Revision = expectedRevision + 1
	next.UpdatedTime = time.Now().Unix()
	result := DB.Model(&UserHook{}).
		Where("id = ? AND user_id = ? AND revision = ?", id, userId, expectedRevision).
		Select("name", "description", "mode", "enabled", "script", "revision", "updated_time").
		Updates(&next)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrUserHookRevisionConflict
	}
	InvalidateUserHookCache(id)
	return &next, nil
}

func DeleteUserHook(userId, id int) error {
	if err := DB.Where("id = ? AND user_id = ?", id, userId).Delete(&UserHook{}).Error; err != nil {
		return err
	}
	InvalidateUserHookCache(id)
	return nil
}

func UnbindUserHookFromTokens(userId, hookId int) (int64, error) {
	var keys []string
	if err := DB.Model(&Token{}).Where("user_id = ? AND hook_user_script_id = ?", userId, hookId).Pluck("key", &keys).Error; err != nil {
		return 0, err
	}
	for _, key := range keys {
		if err := invalidateTokenCacheForMutation(key); err != nil {
			common.SysLog(common.LogText("failed to invalidate token cache before unbinding hook: %s", err.Error()))
		}
	}
	result := DB.Model(&Token{}).
		Where("user_id = ? AND hook_user_script_id = ?", userId, hookId).
		Updates(map[string]any{"hook_user_script_id": 0, "hook_user_script_enabled": false})
	return result.RowsAffected, result.Error
}

func CountUserHookBindings(userId, hookId int) (int64, error) {
	var count int64
	err := DB.Model(&Token{}).Where("user_id = ? AND hook_user_script_id = ?", userId, hookId).Count(&count).Error
	return count, err
}

type cachedUserHook struct {
	revision int64
	hook     UserHook
	loadedAt time.Time
}

var userHookCache = struct {
	sync.RWMutex
	entries map[int]cachedUserHook
}{
	entries: map[int]cachedUserHook{},
}

// InvalidateUserHookCache drops the local copy and tells the other replicas. A
// publish failure is logged only: the row is already written, and the other
// replicas re-read its revision when their copy turns 30 seconds old.
func InvalidateUserHookCache(id int) {
	if id <= 0 {
		return
	}
	userHookCache.Lock()
	delete(userHookCache.entries, id)
	userHookCache.Unlock()
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := common.RDB.Publish(ctx, userHookSyncChannel, strconv.Itoa(id)).Err(); err != nil {
		common.SysLog(common.LogText("failed to publish user hook invalidation: %s", err.Error()))
	}
}

// applyUserHookSync drops the copy named by a published id. StartUserHookSync
// feeds it from the sync channel; a replica that missed the publish still
// reloads after 30 seconds.
func applyUserHookSync(payload string) {
	id, err := strconv.Atoi(payload)
	if err != nil || id <= 0 {
		return
	}
	userHookCache.Lock()
	delete(userHookCache.entries, id)
	userHookCache.Unlock()
}

// StartUserHookSync keeps every replica's user Hook cache in step with the
// writer. It never blocks the caller and does nothing without Redis.
func StartUserHookSync(ctx context.Context) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	go consumeUserHookSync(ctx, common.RDB.Subscribe(ctx, userHookSyncChannel))
}

func consumeUserHookSync(ctx context.Context, subscription *redis.PubSub) {
	defer subscription.Close()
	messages := subscription.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case message, ok := <-messages:
			if ok {
				applyUserHookSync(message.Payload)
			}
		}
	}
}

// CachedUserHookForToken returns the enabled script bound to the token, or
// false when the token has none or it no longer belongs to the token's owner.
func CachedUserHookForToken(token *Token) (*UserHook, bool) {
	if token == nil || !token.HookUserScriptEnabled || token.HookUserScriptId <= 0 {
		return nil, false
	}
	hook, ok := CachedUserHook(token.UserId, token.HookUserScriptId)
	if !ok || hook.UserId != token.UserId || !hook.Enabled {
		return nil, false
	}
	return hook, true
}

// CachedUserHook answers from the local copy while it is fresh. Passed the
// freshness window only the revision column is read, because the hot path
// needs to notice an edit without loading the script on every request.
func CachedUserHook(userId, id int) (*UserHook, bool) {
	if userId <= 0 || id <= 0 {
		return nil, false
	}
	if hook, found := readUserHookCache(id, userId, time.Now()); found {
		return hook, hook != nil
	}
	return loadUserHook(userId, id)
}

func readUserHookCache(id, userId int, now time.Time) (hook *UserHook, done bool) {
	userHookCache.RLock()
	entry, ok := userHookCache.entries[id]
	userHookCache.RUnlock()
	if !ok || entry.hook.UserId != userId {
		return nil, ok
	}
	if now.Sub(entry.loadedAt) < userHookCacheTTL || userHookRevisionUnchanged(id, entry.revision) {
		copy := entry.hook
		return &copy, true
	}
	return nil, false
}

func loadUserHook(userId, id int) (*UserHook, bool) {
	hook, err := GetUserHook(userId, id)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			common.SysLog(common.LogText("failed to load user hook: %s", err.Error()))
		}
		forgetUserHook(id, userId)
		return nil, false
	}
	storeUserHook(*hook)
	return hook, true
}

// forgetUserHook only drops an entry that still belongs to userId, so a miss
// for one owner cannot evict another owner's id.
func forgetUserHook(id, userId int) {
	userHookCache.Lock()
	defer userHookCache.Unlock()
	if entry, ok := userHookCache.entries[id]; ok && entry.hook.UserId == userId {
		delete(userHookCache.entries, id)
	}
}

func storeUserHook(hook UserHook) {
	userHookCache.Lock()
	userHookCache.entries[hook.Id] = cachedUserHook{revision: hook.Revision, hook: hook, loadedAt: time.Now()}
	userHookCache.Unlock()
}

func userHookRevisionUnchanged(id int, revision int64) bool {
	var row struct {
		Revision int64
	}
	err := DB.Model(&UserHook{}).Where("id = ?", id).Select("revision").Take(&row).Error
	return err == nil && row.Revision == revision
}
