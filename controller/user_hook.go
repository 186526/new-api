package controller

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/QuantumNous/new-api/setting/user_hook"
	"github.com/gin-gonic/gin"
)

// userHookListEntry is one row of the script library: the metadata the list
// shows, without the source that only the detail read carries.
type userHookListEntry struct {
	Id          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Mode        string `json:"mode"`
	Enabled     bool   `json:"enabled"`
	Revision    int64  `json:"revision"`
	CreatedTime int64  `json:"created_time"`
	UpdatedTime int64  `json:"updated_time"`
	BoundTokens int64  `json:"bound_tokens"`
}

type userHookSaveRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Mode        string `json:"mode"`
	// Enabled is read only when the update names it: a token bound to a script
	// that an accidental update disabled would stop running its hook.
	Enabled  *bool  `json:"enabled"`
	Script   string `json:"script"`
	Revision int64  `json:"revision"`
}

type userHookBinding struct {
	Id   int    `json:"id"`
	Name string `json:"name"`
}

// userHookGroup answers the group the guardrails and the run limits apply to:
// the group request context already names, else the stored one.
func userHookGroup(c *gin.Context) string {
	if group := common.GetContextKeyString(c, constant.ContextKeyUserGroup); group != "" {
		return group
	}
	group, _ := model.GetUserGroup(c.GetInt("id"), true)
	return group
}

// userHookAvailable reports whether the administrator turned user Hook scripts
// on for group.
func userHookAvailable(group string) bool {
	settings := user_hook.Get()
	return settings.Enabled && (len(settings.AllowedGroups) == 0 || slices.Contains(settings.AllowedGroups, group))
}

// GetUserHookGuardrails answers what the current user may do with Hook scripts.
func GetUserHookGuardrails(c *gin.Context) {
	settings := user_hook.Get()
	common.ApiSuccess(c, gin.H{
		"available":           userHookAvailable(userHookGroup(c)),
		"max_scripts":         settings.MaxScriptsPerUser,
		"max_script_bytes":    settings.MaxScriptBytes,
		"timeout_ms":          settings.TimeoutMs,
		"allow_model_rewrite": settings.AllowModelRewrite,
		"allow_respond":       settings.AllowRespond,
		"allow_routing_hints": settings.AllowRoutingHints,
		"allow_search":        settings.AllowSearch, "allow_fetch": settings.AllowFetch, "allow_safeguard": settings.AllowSafeguard,
		"runtime_bundled": hookjs.Bundled(),
	})
}

// ListUserHooks answers the caller's scripts, each with the number of keys
// bound to it.
func ListUserHooks(c *gin.Context) {
	userId := c.GetInt("id")
	hooks, err := model.ListUserHooks(userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	entries := make([]userHookListEntry, 0, len(hooks))
	for _, hook := range hooks {
		bound, err := model.CountUserHookBindings(userId, hook.Id)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		entries = append(entries, userHookListEntry{
			Id: hook.Id, Name: hook.Name, Description: hook.Description, Mode: hook.Mode,
			Enabled: hook.Enabled, Revision: hook.Revision, CreatedTime: hook.CreatedTime,
			UpdatedTime: hook.UpdatedTime, BoundTokens: bound,
		})
	}
	common.ApiSuccess(c, gin.H{"hooks": entries})
}

// CreateUserHook stores a new draft after it compiles and stays inside the
// user's script count and the source limit.
func CreateUserHook(c *gin.Context) {
	userId := c.GetInt("id")
	if !userHookAvailable(userHookGroup(c)) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Hook scripts are not available for your account"))
		return
	}
	request, ok := bindUserHookSave(c)
	if !ok {
		return
	}
	if !userHookHasRoom(c, userId) {
		return
	}
	enabled := request.Enabled == nil || *request.Enabled
	hook := &model.UserHook{
		UserId: userId, Name: request.Name, Description: request.Description,
		Mode: request.Mode, Enabled: enabled, Script: request.Script,
	}
	if !saveUserHook(c, hook) {
		return
	}
	common.ApiSuccess(c, hook)
}

// GetUserHook answers one script of the caller, source included.
func GetUserHook(c *gin.Context) {
	hook, ok := readUserHook(c)
	if !ok {
		return
	}
	common.ApiSuccess(c, hook)
}

// UpdateUserHook saves an edit while the revision it read is still current.
func UpdateUserHook(c *gin.Context) {
	userId := c.GetInt("id")
	if !userHookAvailable(userHookGroup(c)) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Hook scripts are not available for your account"))
		return
	}
	request, ok := bindUserHookSave(c)
	if !ok {
		return
	}
	hook, err := model.UpdateUserHook(userId, c.GetInt("hook_id"), request.Revision, func(hook *model.UserHook) error {
		hook.Name, hook.Description = request.Name, request.Description
		hook.Mode, hook.Script = request.Mode, request.Script
		if request.Enabled != nil {
			hook.Enabled = *request.Enabled
		}
		return nil
	})
	if errors.Is(err, model.ErrUserHookRevisionConflict) {
		writeUserHookRevisionConflict(c, userId)
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, hook)
}

// DeleteUserHook removes a script. A key still bound to it refuses the delete
// unless the caller asked for the bindings to be cleared too.
func DeleteUserHook(c *gin.Context) {
	userId := c.GetInt("id")
	hookId := c.GetInt("hook_id")
	bound, err := userHookBindings(userId, hookId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(bound) > 0 && c.Query("force") != "true" {
		c.JSON(http.StatusConflict, gin.H{
			"success":     false,
			"code":        "user_hook_still_bound",
			"message":     "This script is still bound to API keys. Delete it and clear the bindings?",
			"message_key": "This script is still bound to API keys. Delete it and clear the bindings?",
			"data":        gin.H{"tokens": bound},
		})
		return
	}
	if len(bound) > 0 {
		if _, err := model.UnbindUserHookFromTokens(userId, hookId); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	if err := model.DeleteUserHook(userId, hookId); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

// TestUserHook runs a draft under the user limits without storing it.
func TestUserHook(c *gin.Context) {
	request, ok := readUserHookTestDraft(c)
	if !ok {
		return
	}
	started := time.Now()
	result := runHookJSTest(request, true)
	result.StartedAt = started.Format(time.RFC3339Nano)
	result.ElapsedMs = time.Since(started).Milliseconds()
	result.Elapsed = result.ElapsedMs
	common.ApiSuccess(c, result)
}

// readUserHookTestDraft reads a user draft to run. Unlike a save, the draft is
// not compiled here: a draft that does not compile answers an invalid result
// with the line the editor marks, not a plain error.
func readUserHookTestDraft(c *gin.Context) (hookJSTestRequest, bool) {
	if !userHookAvailable(userHookGroup(c)) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Hook scripts are not available for your account"))
		return hookJSTestRequest{}, false
	}
	request, err := readUserHookTestRequest(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
		return request, false
	}
	if len(request.Script) > user_hook.MaxScriptBytes() {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The script is too large"))
		return request, false
	}
	return request, true
}

// readUserHookTestRequest reads a user draft, which has no setting to fall back
// to, so an empty source is refused instead of borrowing the administrator's.
func readUserHookTestRequest(c *gin.Context) (hookJSTestRequest, error) {
	request, err := readHookJSTestRequest(c)
	if err != nil {
		return request, err
	}
	request.HookJS = nil
	request.Key = "user"
	if request.Group == "" {
		request.Group = userHookGroup(c)
	}
	if request.Path == "" {
		request.Path = playgroundHookTestPath
	}
	return request, nil
}

func bindUserHookSave(c *gin.Context) (userHookSaveRequest, bool) {
	var request userHookSaveRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return request, false
	}
	if strings.TrimSpace(request.Script) == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The script is empty"))
		return request, false
	}
	request.Name = strings.TrimSpace(request.Name)
	if request.Name == "" || len([]byte(request.Name)) > 128 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The script needs a name of at most 128 bytes"))
		return request, false
	}
	if request.Mode != model.UserHookModeGateway && request.Mode != model.UserHookModeRedact {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The mode must be gateway or redact"))
		return request, false
	}
	if !saveUserHookSource(c, request.Script) {
		return request, false
	}
	return request, true
}

// userHookHasRoom answers whether the user may add one more script, after the
// draft it adds has been checked.
func userHookHasRoom(c *gin.Context, userId int) bool {
	count, err := model.CountUserHooks(userId)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	if count >= int64(user_hook.Get().MaxScriptsPerUser) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("You have reached the script limit"))
		return false
	}
	return true
}

func saveUserHookSource(c *gin.Context, source string) bool {
	if len(source) > user_hook.MaxScriptBytes() {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The script is too large"))
		return false
	}
	if err := hookjs.CompileUserSource(source, ""); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(scriptProblemMessage(err)), gin.H{"line": authorLine(err)})
		return false
	}
	return true
}

func saveUserHook(c *gin.Context, hook *model.UserHook) bool {
	if err := model.CreateUserHook(hook); err != nil {
		common.ApiError(c, err)
		return false
	}
	return true
}

func readUserHook(c *gin.Context) (*model.UserHook, bool) {
	hook, err := model.GetUserHook(c.GetInt("id"), c.GetInt("hook_id"))
	if err != nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Hook script not found"))
		return nil, false
	}
	return hook, true
}

func writeUserHookRevisionConflict(c *gin.Context, userId int) {
	current, err := model.GetUserHook(userId, c.GetInt("hook_id"))
	fields := gin.H{"code": "user_hook_revision_conflict"}
	if err == nil {
		fields["data"] = gin.H{"revision": current.Revision}
	}
	common.ApiErrorStatus(c, http.StatusConflict, model.ErrUserHookRevisionConflict, fields)
}

func userHookBindings(userId, hookId int) ([]userHookBinding, error) {
	var tokens []model.Token
	if err := model.DB.Select("id", "name").Where("user_id = ? AND hook_user_script_id = ?", userId, hookId).Find(&tokens).Error; err != nil {
		return nil, err
	}
	bound := make([]userHookBinding, 0, len(tokens))
	for _, token := range tokens {
		bound = append(bound, userHookBinding{Id: token.Id, Name: token.Name})
	}
	return bound, nil
}

// ParseUserHookId reads the :id parameter the shared routes use, naming the
// parameter the handler reads as hook_id.
func ParseUserHookId(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid parameters"})
		return
	}
	c.Set("hook_id", id)
}

// GetUserHookTypes answers the TypeScript declaration a user script is written
// against, which leaves out the administrator-only members.
func GetUserHookTypes(c *gin.Context) {
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(hookjsUserTypesDeclaration))
}
