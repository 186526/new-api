package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/setting/user_hook"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const userHookTestScript = `function requestHook(input) { return { action: "pass" }; }`

// setupUserHookTestDB gives a case its own SQLite file carrying the tables the
// user Hook routes read, and publishes a Hook switch of its own.
func setupUserHookTestDB(t *testing.T) {
	t.Helper()
	if !hookjs.Bundled() {
		t.Skip("script saving needs the Hook runtime; build with -tags hookjs_wasi to run these cases")
	}
	previousSetting := user_hook.Get()
	t.Cleanup(func() { user_hook.Publish(previousSetting) })
	database, err := gorm.Open(sqlite.Open(t.TempDir()+"/user-hook.db"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.UserHook{}, &model.Token{}))
	previous := model.DB
	previousRedisEnabled := common.RedisEnabled
	model.DB = database
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = previous
		common.RedisEnabled = previousRedisEnabled
		sqlDB, err := database.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	publishUserHookSetting(true, 10, 100)
}

// publishUserHookSetting pins the switch for tests that do not want to write
// the process-wide option group.
func publishUserHookSetting(enabled bool, maxScripts, timeoutMs int) {
	publishUserHookLimits(enabled, maxScripts, 32768, timeoutMs)
}

func publishUserHookLimits(enabled bool, maxScripts, maxBytes, timeoutMs int) {
	user_hook.Publish(user_hook.Setting{
		Enabled: enabled, MaxScriptsPerUser: maxScripts, MaxScriptBytes: maxBytes, TimeoutMs: timeoutMs,
	})
}

func userHookTestContext(t *testing.T, method, path, body string, userId int) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", userId)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	return c, recorder
}

// setUserHookId takes the place of the ParseUserHookId route middleware.
func setUserHookId(c *gin.Context, id int) {
	c.Set("hook_id", id)
}

type userHookPayload struct {
	Success bool `json:"success"`
	Data    struct {
		Id         int    `json:"id"`
		Script     string `json:"script"`
		Revision   int64  `json:"revision"`
		Enabled    *bool  `json:"enabled"`
		Available  bool   `json:"available"`
		MaxScripts int    `json:"max_scripts"`
		Hooks      []struct {
			Id int `json:"id"`
		} `json:"hooks"`
		Scripts []string `json:"scripts"`
		User    []struct {
			Id int `json:"id"`
		} `json:"user"`
	} `json:"data"`
}

func decodeUserHookPayload(t *testing.T, recorder *httptest.ResponseRecorder) userHookPayload {
	t.Helper()
	var payload userHookPayload
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload), recorder.Body.String())
	return payload
}

func createUserHookThroughHandler(t *testing.T, userId int, name, mode, script string) int {
	t.Helper()
	body, err := json.Marshal(map[string]any{"name": name, "mode": mode, "enabled": true, "script": script})
	require.NoError(t, err)
	c, recorder := userHookTestContext(t, http.MethodPost, "/api/user/hooks", string(body), userId)
	CreateUserHook(c)
	payload := decodeUserHookPayload(t, recorder)
	require.True(t, payload.Success, recorder.Body.String())
	require.NotZero(t, payload.Data.Id)
	return payload.Data.Id
}

func TestUserHookGuardrailsDistinguishDisabledAndExcludedGroups(t *testing.T) {
	previous := user_hook.Get()
	t.Cleanup(func() { user_hook.Publish(previous) })
	for _, test := range []struct {
		name               string
		enabled, available bool
		groups             []string
	}{
		{"disabled", false, false, nil},
		{"excluded", true, false, []string{"vip"}},
		{"permitted", true, true, []string{"default"}},
		{"unrestricted", true, true, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			user_hook.Publish(user_hook.Setting{Enabled: test.enabled, AllowedGroups: test.groups})
			ctx, recorder := userHookTestContext(t, http.MethodGet, "/api/user/hooks/guardrails", "", 7)
			GetUserHookGuardrails(ctx)
			var result struct {
				Data map[string]any `json:"data"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &result))
			assert.Equal(t, test.enabled, result.Data["enabled"])
			assert.Equal(t, test.available, result.Data["available"])
			assert.NotContains(t, result.Data, "allowed_groups")
		})
	}
}

func TestUserHookCreateListGetAndGuardrails(t *testing.T) {
	setupUserHookTestDB(t)
	first := createUserHookThroughHandler(t, 7, "gateway draft", model.UserHookModeGateway, userHookTestScript)
	second := createUserHookThroughHandler(t, 7, "redaction draft", model.UserHookModeRedact, userHookTestScript)

	c, recorder := userHookTestContext(t, http.MethodGet, "/api/user/hooks", "", 7)
	ListUserHooks(c)
	list := decodeUserHookPayload(t, recorder)
	require.True(t, list.Success)
	require.Len(t, list.Data.Hooks, 2)
	assert.Equal(t, []int{first, second}, []int{list.Data.Hooks[0].Id, list.Data.Hooks[1].Id})

	c, recorder = userHookTestContext(t, http.MethodGet, fmt.Sprintf("/api/user/hooks/%d", first), "", 7)
	setUserHookId(c, first)
	GetUserHook(c)
	assert.Equal(t, userHookTestScript, decodeUserHookPayload(t, recorder).Data.Script)

	c, recorder = userHookTestContext(t, http.MethodGet, "/api/user/hooks/guardrails", "", 7)
	GetUserHookGuardrails(c)
	guardrails := decodeUserHookPayload(t, recorder).Data
	assert.True(t, guardrails.Available)
	assert.Equal(t, 10, guardrails.MaxScripts)
}

func TestUserHookPreservesDisabledOnCreateAndUpdate(t *testing.T) {
	setupUserHookTestDB(t)
	draft := map[string]any{
		"name": "Example", "mode": model.UserHookModeGateway,
		"script": `request.on().addHook(() => ({ action: 'pass' }))`,
	}
	method, path := http.MethodPost, "/api/user/hooks"
	var id int
	for _, enabled := range []bool{false, true, false} {
		draft["enabled"] = enabled
		body, err := json.Marshal(draft)
		require.NoError(t, err)
		ctx, recorder := userHookTestContext(t, method, path, string(body), 7)
		if id == 0 {
			CreateUserHook(ctx)
		} else {
			setUserHookId(ctx, id)
			UpdateUserHook(ctx)
		}
		payload := decodeUserHookPayload(t, recorder)
		require.True(t, payload.Success, recorder.Body.String())
		require.NotNil(t, payload.Data.Enabled)
		assert.Equal(t, enabled, *payload.Data.Enabled)
		id = payload.Data.Id
		persisted, err := model.GetUserHook(7, id)
		require.NoError(t, err)
		assert.Equal(t, enabled, persisted.Enabled)
		draft["revision"] = payload.Data.Revision
		method, path = http.MethodPut, fmt.Sprintf("/api/user/hooks/%d", id)
	}
}

func TestUserHookCreateRefusesInvalidInputAndForeignScripts(t *testing.T) {
	setupUserHookTestDB(t)
	for _, test := range []struct {
		name string
		body string
		code int
	}{
		{"invalid mode", `{"name":"x","mode":"observe","script":""}`, http.StatusBadRequest},
		{"does not compile", `{"name":"x","mode":"gateway","script":"function requestHook("}`, http.StatusBadRequest},
		{"missing name", `{"name":" ","mode":"gateway","script":""}`, http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, recorder := userHookTestContext(t, http.MethodPost, "/api/user/hooks", test.body, 7)
			CreateUserHook(c)
			assert.Equal(t, test.code, recorder.Code, recorder.Body.String())
		})
	}
	id := createUserHookThroughHandler(t, 7, "mine", model.UserHookModeGateway, userHookTestScript)
	c, recorder := userHookTestContext(t, http.MethodGet, fmt.Sprintf("/api/user/hooks/%d", id), "", 8)
	setUserHookId(c, id)
	GetUserHook(c)
	assert.Equal(t, http.StatusNotFound, recorder.Code, recorder.Body.String())
}

func TestUserHookRoutesRefuseWhenTheAdministratorDisabledThem(t *testing.T) {
	setupUserHookTestDB(t)
	id := createUserHookThroughHandler(t, 7, "kept", model.UserHookModeGateway, userHookTestScript)
	publishUserHookSetting(false, 10, 100)

	c, recorder := userHookTestContext(t, http.MethodGet, "/api/user/hooks/guardrails", "", 7)
	GetUserHookGuardrails(c)
	assert.False(t, decodeUserHookPayload(t, recorder).Data.Available)

	c, recorder = userHookTestContext(t, http.MethodPost, "/api/user/hooks", `{"name":"y","mode":"gateway","script":""}`, 7)
	CreateUserHook(c)
	assert.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())

	c, recorder = userHookTestContext(t, http.MethodPut, fmt.Sprintf("/api/user/hooks/%d", id), `{"name":"y","mode":"gateway","script":"","revision":1}`, 7)
	setUserHookId(c, id)
	UpdateUserHook(c)
	assert.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
}

func TestUserHookCreateRefusesWhenTheScriptCountIsReached(t *testing.T) {
	setupUserHookTestDB(t)
	publishUserHookSetting(true, 1, 100)
	createUserHookThroughHandler(t, 7, "first", model.UserHookModeGateway, userHookTestScript)
	c, recorder := userHookTestContext(t, http.MethodPost, "/api/user/hooks", `{"name":"second","mode":"gateway","script":"function requestHook() { return { action: \"pass\" }; }"}`, 7)
	CreateUserHook(c)
	assert.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
}

func TestUserHookUpdateRefusesAStaleRevision(t *testing.T) {
	setupUserHookTestDB(t)
	id := createUserHookThroughHandler(t, 7, "draft", model.UserHookModeGateway, userHookTestScript)
	update := func(revision int64) (*gin.Context, *httptest.ResponseRecorder) {
		body := fmt.Sprintf(`{"name":"renamed","mode":"gateway","enabled":true,"script":%q,"revision":%d}`, userHookTestScript, revision)
		c, recorder := userHookTestContext(t, http.MethodPut, fmt.Sprintf("/api/user/hooks/%d", id), body, 7)
		setUserHookId(c, id)
		return c, recorder
	}
	c, recorder := update(1)
	UpdateUserHook(c)
	first := decodeUserHookPayload(t, recorder)
	require.True(t, first.Success, recorder.Body.String())
	assert.Equal(t, int64(2), first.Data.Revision)
	c, recorder = update(1)
	UpdateUserHook(c)
	assert.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
	assert.Equal(t, int64(2), decodeUserHookPayload(t, recorder).Data.Revision)
}

func TestUserHookDeleteNamesBoundKeysAndForceUnbindsThem(t *testing.T) {
	setupUserHookTestDB(t)
	id := createUserHookThroughHandler(t, 7, "bound", model.UserHookModeGateway, userHookTestScript)
	token := model.Token{UserId: 7, Key: "sk-bound", Name: "cli key", HookUserScriptId: id}
	require.NoError(t, model.DB.Create(&token).Error)

	c, recorder := userHookTestContext(t, http.MethodDelete, fmt.Sprintf("/api/user/hooks/%d", id), "", 7)
	setUserHookId(c, id)
	DeleteUserHook(c)
	require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), "cli key")

	c, recorder = userHookTestContext(t, http.MethodDelete, fmt.Sprintf("/api/user/hooks/%d?force=true", id), "", 7)
	setUserHookId(c, id)
	DeleteUserHook(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	_, err := model.GetUserHook(7, id)
	require.Error(t, err)
	var stored model.Token
	require.NoError(t, model.DB.First(&stored, token.Id).Error)
	assert.Zero(t, stored.HookUserScriptId)
}

func TestTokenRedactionHookScriptsGroupGlobalAndUserKeys(t *testing.T) {
	setupUserHookTestDB(t)
	redact := createUserHookThroughHandler(t, 7, "my redaction", model.UserHookModeRedact, userHookTestScript)
	createUserHookThroughHandler(t, 7, "my gateway", model.UserHookModeGateway, userHookTestScript)

	c, recorder := userHookTestContext(t, http.MethodGet, "/api/token/redaction/hook-scripts", "", 7)
	GetTokenRedactionHookScripts(c)
	payload := decodeUserHookPayload(t, recorder)
	require.Len(t, payload.Data.User, 1)
	assert.Equal(t, redact, payload.Data.User[0].Id)
	assert.Contains(t, payload.Data.Scripts, fmt.Sprintf("user:%d", redact))
}

func TestUserHookSwitchBoundsTokenBindings(t *testing.T) {
	setupUserHookTestDB(t)
	hookId := createUserHookThroughHandler(t, 7, "gateway", model.UserHookModeGateway, userHookTestScript)
	createUserHookThroughHandler(t, 7, "redaction", model.UserHookModeRedact, userHookTestScript)
	unbound := seedToken(t, model.DB, 7, "unbound", "token-unbound")
	bound := seedToken(t, model.DB, 7, "bound", "token-bound")
	bound.HookUserScriptId, bound.HookUserScriptEnabled = hookId, true
	require.NoError(t, model.DB.Save(bound).Error)

	create := func(name, key string, id int, enabled bool) (*httptest.ResponseRecorder, *model.Token) {
		body := map[string]any{
			"name": name, "key": key, "expired_time": -1, "remain_quota": 100,
			"group": "default", "hook_user_script_id": id, "hook_user_script_enabled": enabled,
		}
		c, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/token/", body, 7)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		AddToken(c)
		if recorder.Code != http.StatusOK || !decodeAPIResponse(t, recorder).Success {
			return recorder, nil
		}
		var stored model.Token
		require.NoError(t, model.DB.Where("name = ?", name).First(&stored).Error)
		return recorder, &stored
	}
	update := func(token *model.Token, fields map[string]any) (*gin.Context, *httptest.ResponseRecorder) {
		body := map[string]any{
			"id": token.Id, "name": token.Name, "expired_time": -1, "remain_quota": 100,
			"unlimited_quota": true, "group": "default",
		}
		for key, value := range fields {
			body[key] = value
		}
		c, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/token/", body, 7)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		return c, recorder
	}

	recorder, enabled := create("enabled", "token-enabled", hookId, true)
	require.True(t, decodeAPIResponse(t, recorder).Success, recorder.Body.String())
	assert.Equal(t, hookId, enabled.HookUserScriptId)
	assert.True(t, enabled.HookUserScriptEnabled)

	publishUserHookSetting(false, 10, 100)
	recorder, _ = create("rejected", "token-rejected", hookId, true)
	assert.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())

	c, recorder := update(bound, map[string]any{"hook_user_script_enabled": false})
	UpdateToken(c)
	require.True(t, decodeAPIResponse(t, recorder).Success, recorder.Body.String())
	require.NoError(t, model.DB.First(bound, bound.Id).Error)
	assert.Equal(t, hookId, bound.HookUserScriptId)
	assert.False(t, bound.HookUserScriptEnabled)

	c, recorder = update(bound, map[string]any{"name": "renamed"})
	UpdateToken(c)
	require.True(t, decodeAPIResponse(t, recorder).Success, recorder.Body.String())
	require.NoError(t, model.DB.First(bound, bound.Id).Error)
	assert.Equal(t, "renamed", bound.Name)
	assert.Equal(t, hookId, bound.HookUserScriptId)
	assert.False(t, bound.HookUserScriptEnabled)

	c, recorder = update(bound, map[string]any{"hook_user_script_enabled": true})
	UpdateToken(c)
	assert.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())

	c, recorder = update(unbound, map[string]any{"hook_user_script_id": hookId, "hook_user_script_enabled": true})
	UpdateToken(c)
	assert.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
	require.NoError(t, model.DB.First(unbound, unbound.Id).Error)
	assert.Zero(t, unbound.HookUserScriptId)
}

func TestUserHookTypesAnswerTheUserDeclaration(t *testing.T) {
	c, recorder := userHookTestContext(t, http.MethodGet, "/api/user/hooks/types", "", 7)
	GetUserHookTypes(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "HookInfo")
	assert.NotContains(t, recorder.Body.String(), "hookKV")
}
