package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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

// playgroundHookTestPath is the path a Playground draft sees as info.path.
const playgroundHookTestPath = "/pg/hookjs/test"

type playgroundHookTestRequest struct {
	Mode     string              `json:"mode"`
	Script   string              `json:"script"`
	Body     json.RawMessage     `json:"body"`
	Model    string              `json:"model"`
	Group    string              `json:"group"`
	Headers  map[string][]string `json:"headers"`
	Status   int                 `json:"status"`
	Terminal string              `json:"terminal"`
	Stream   bool                `json:"stream"`
}

// TestUserHookJs runs one draft script for the Playground without storing,
// publishing or billing it. The user-level limits apply to the draft.
func TestUserHookJs(c *gin.Context) {
	if !playgroundHookAvailable(c) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Hook scripts are not available for your account"))
		return
	}
	request, err := readPlaygroundHookTest(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
		return
	}
	if strings.TrimSpace(request.Script) == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The script is empty"))
		return
	}
	if len(request.Script) > user_hook.MaxScriptBytes() {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The script is too large"))
		return
	}
	started := time.Now()
	result, err := runPlaygroundHook(request)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(playgroundHookFailure(err)), gin.H{"line": authorLine(err)})
		return
	}
	common.ApiSuccess(c, gin.H{"result": result, "duration_ms": time.Since(started).Milliseconds()})
}

// playgroundHookFailure answers what the user reads: a draft that does not
// compile is named as such, a draft that threw keeps its own message.
func playgroundHookFailure(err error) string {
	if line := authorLine(err); line > 0 {
		return fmt.Sprintf("The script does not compile (line %d)", line)
	}
	if strings.Contains(err.Error(), "quickjs compile failed") {
		return "The script does not compile"
	}
	return err.Error()
}

func playgroundHookAvailable(c *gin.Context) bool {
	group := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	if group == "" {
		group, _ = model.GetUserGroup(c.GetInt("id"), true)
	}
	return userHookAvailable(group)
}

func readPlaygroundHookTest(c *gin.Context) (playgroundHookTestRequest, error) {
	var request playgroundHookTestRequest
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, hookJSTestBodyLimit+1))
	if err != nil {
		return request, err
	}
	if len(body) > hookJSTestBodyLimit {
		return request, errors.New("test request exceeds 1 MiB")
	}
	if err := common.Unmarshal(body, &request); err != nil {
		return request, err
	}
	if len(bytes.TrimSpace(request.Body)) == 0 {
		request.Body = json.RawMessage(`{}`)
	}
	if request.Mode == "" {
		request.Mode = hookJSTestModeRequest
	}
	return request, nil
}

func runPlaygroundHook(request playgroundHookTestRequest) (any, error) {
	scripts, err := hookjs.CompileUserSet(map[string]string{"user": request.Script})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), user_hook.Timeout())
	defer cancel()
	defer scripts.Close(ctx)
	info := hookjs.HookInfo{Model: request.Model, Group: request.Group, Path: playgroundHookTestPath, Method: http.MethodPost, Stream: request.Stream}
	// The draft is stored under "user", so a set whose selection falls back to
	// the model or the empty key holds no runnable script.
	if scripts.Pick(request.Model, "user") != "user" {
		return nil, errors.New("no script matches this key or model")
	}
	switch request.Mode {
	case hookJSTestModeResponse:
		return scripts.Response(ctx, "user", hookjs.ResponseHookInput{
			Headers: request.Headers, Body: request.Body, Info: info, StatusCode: request.Status,
			Stream: request.Stream, Terminal: request.Terminal, ScopeLevel: hookjs.ScopeUser,
		})
	case hookJSTestModeRedact:
		return scripts.Redact(ctx, "user", hookjs.RedactHookInput{Items: playgroundRedactItems(request.Body), Info: info})
	default:
		return scripts.Request(ctx, "user", hookjs.RequestHookInput{
			Headers: request.Headers, Body: request.Body, Info: info, ScopeLevel: hookjs.ScopeUser,
		})
	}
}

// playgroundRedactItems reads {"texts":[...]} as several items and any other
// body as one text item owned by id 0.
func playgroundRedactItems(body json.RawMessage) []hookjs.RedactItem {
	var document struct {
		Texts []string `json:"texts"`
	}
	if json.Unmarshal(body, &document) == nil && document.Texts != nil {
		items := make([]hookjs.RedactItem, 0, len(document.Texts))
		for index, text := range document.Texts {
			items = append(items, hookjs.RedactItem{ID: index, Scope: "user_messages", Path: "texts/" + strconv.Itoa(index), Text: text})
		}
		return items
	}
	var text string
	_ = json.Unmarshal(body, &text)
	return []hookjs.RedactItem{{ID: 0, Scope: "user_messages", Path: "body", Text: text}}
}
