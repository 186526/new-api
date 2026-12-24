package controller

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
)

// hookJSTestBodyLimit bounds the body a test run hands a draft script. It is the
// same 1 MiB a live request may carry into a Hook.
const hookJSTestBodyLimit = 1 << 20

// GetHookJSScripts answers the stored `global.hookjs` value.
func GetHookJSScripts(c *gin.Context) {
	common.ApiSuccess(c, gin.H{"hookjs": json.RawMessage(model_setting.GetGlobalSettings().HookJS)})
}

// hookJSSaveRequest carries the whole `global.hookjs` value as the editor holds
// it, in the same {fields,size} shape the option key stores.
type hookJSSaveRequest struct {
	HookJS json.RawMessage `json:"hookjs"`
}

// UpdateHookJSScripts compiles every source before it stores and publishes them,
// so a syntax error is answered with the script key and the author's line while
// the running scripts stay as they were.
func UpdateHookJSScripts(c *gin.Context) {
	var request hookJSSaveRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || len(bytes.TrimSpace(request.HookJS)) == 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if err := saveHookJSScripts(string(request.HookJS)); err != nil {
		answerScriptProblem(c, err)
		return
	}
	recordManageAudit(c, "option.update", map[string]any{"key": "global.hookjs"})
	common.ApiSuccess(c, nil)
}

// saveHookJSScripts validates and compiles one `global.hookjs` value, stores it
// through the ordinary option path and publishes it so the next request already
// runs it.
func saveHookJSScripts(raw string) error {
	sources, err := hookjs.ParseScripts(raw)
	if err != nil {
		return err
	}
	if err := hookjs.Compile(sources); err != nil {
		return err
	}
	if err := model.UpdateOption("global.hookjs", raw); err != nil {
		return err
	}
	if err := hookjs.Load(sources); err != nil {
		return err
	}
	hookjs.BumpEpoch()
	return nil
}

// quickjsError locates a compile failure the embedded QuickJS reports as
// "quickjs compile failed: <file>:<line>: <message>".
var quickjsError = regexp.MustCompile(`:\d+:\s`)

// answerScriptProblem names the script a compile failure belongs to and the
// line the author wrote, which is the QuickJS line less the wrapper's lines.
func answerScriptProblem(c *gin.Context, err error) {
	message := err.Error()
	scriptKey, line := locatingScriptFailure(message)
	answer := gin.H{"success": false, "message": message, "field": scriptKey}
	if line > 0 {
		answer["line"] = line
	}
	c.JSON(http.StatusBadRequest, answer)
}

// hookWrapperLines is how many wrapper lines precede the author's first line,
// taken from the package that writes the wrapper.
const hookWrapperLines = hookjs.CompileOnlyPrefixLines

// locatingScriptFailure finds the key by compiling each script on its own.
func locatingScriptFailure(message string) (string, int) {
	sources, err := hookjs.ParseScripts(string(model_setting.GetGlobalSettings().HookJS))
	if err != nil {
		return "", 0
	}
	key, line := locateDraftFailure(sources, errors.New(message))
	return key, line
}

// authorLine reads the line QuickJS reported and removes the wrapper lines that
// precede the author's first line.
func authorLine(err error) int {
	match := quickjsError.FindString(err.Error())
	if match == "" {
		return 0
	}
	lineText := match[1 : len(match)-2]
	line, convErr := strconv.Atoi(lineText)
	if convErr != nil {
		return 0
	}
	if line > hookWrapperLines {
		return line - hookWrapperLines
	}
	return line
}

// TestHookJSScript answers one question: does the setting or a draft compile,
// and, when a draft carries a key, what does it answer a synthetic request.
type hookJSTestRequest struct {
	Key     string              `json:"key"`
	Body    json.RawMessage     `json:"body"`
	Path    string              `json:"path"`
	Model   string              `json:"model"`
	Group   string              `json:"group"`
	Headers map[string][]string `json:"headers"`
	HookJS  json.RawMessage     `json:"hookjs"`
}

// hookJSTestResult is what a draft answered.
type hookJSTestResult struct {
	Status  string              `json:"status"`
	Key     string              `json:"key,omitempty"`
	Field   string              `json:"field,omitempty"`
	Line    int                 `json:"line,omitempty"`
	Action  string              `json:"action,omitempty"`
	Message string              `json:"message,omitempty"`
	Body    json.RawMessage     `json:"body,omitempty"`
	Model   string              `json:"model,omitempty"`
	Headers map[string][]string `json:"headers,omitempty"`
	Elapsed int64               `json:"elapsed_ms"`
}

// The statuses a test run answers. An invalid draft names the script and the
// line; an error is a script that compiled but threw; skipped means no script
// matched the key.
const (
	hookJSTestOK      = "ok"
	hookJSTestSkipped = "skipped"
	hookJSTestInvalid = "invalid"
	hookJSTestError   = "error"
)

// TestHookJSScript runs one draft script against a synthetic request without
// storing or publishing it.
func TestHookJSScript(c *gin.Context) {
	request, err := readHookJSTestRequest(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
		return
	}
	started := time.Now()
	result := runHookJSTest(request)
	result.Elapsed = time.Since(started).Milliseconds()
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": result})
}

func readHookJSTestRequest(c *gin.Context) (hookJSTestRequest, error) {
	var request hookJSTestRequest
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, hookJSTestBodyLimit+1))
	if err != nil {
		return request, err
	}
	if len(body) > hookJSTestBodyLimit {
		return request, fmt.Errorf("test request exceeds 1 MiB")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return request, fmt.Errorf("test request is empty")
	}
	if err := common.Unmarshal(body, &request); err != nil {
		return request, err
	}
	if len(bytes.TrimSpace(request.HookJS)) == 0 {
		request.HookJS = model_setting.GetGlobalSettings().HookJS
	}
	if len(bytes.TrimSpace(request.Body)) == 0 {
		request.Body = json.RawMessage(`{}`)
	}
	if request.Path == "" {
		request.Path = "/v1/chat/completions"
	}
	return request, nil
}

func runHookJSTest(request hookJSTestRequest) hookJSTestResult {
	sources, err := hookjs.ParseScripts(string(request.HookJS))
	if err != nil {
		return hookJSTestResult{Status: hookJSTestInvalid, Message: err.Error()}
	}
	if err := hookjs.Compile(sources); err != nil {
		key, line := locateDraftFailure(sources, err)
		return hookJSTestResult{Status: hookJSTestInvalid, Field: key, Line: line, Message: err.Error()}
	}
	if request.Key == "" && request.Model == "" {
		return hookJSTestResult{Status: hookJSTestOK, Message: "the setting compiles"}
	}
	scripts, err := hookjs.CompileSet(sources)
	if err != nil {
		return hookJSTestResult{Status: hookJSTestInvalid, Message: err.Error()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookjs.DefaultTimeout*4)
	defer cancel()
	defer scripts.Close(ctx)
	key := scripts.Pick(request.Model, request.Key)
	if _, matched := sources[key]; !matched {
		return hookJSTestResult{Status: hookJSTestSkipped, Message: "no script matches this key or model"}
	}
	answer, err := scripts.Request(ctx, key, hookjs.RequestHookInput{
		Headers: request.Headers,
		Body:    request.Body,
		Info: hookjs.HookInfo{
			Model:  request.Model,
			Group:  request.Group,
			Path:   request.Path,
			Method: http.MethodPost,
			Stream: requestBodyStreams(request.Body),
		},
	})
	if err != nil {
		return hookJSTestResult{Status: hookJSTestError, Key: key, Message: err.Error()}
	}
	action := string(answer.Action)
	if action == "" {
		action = string(hookjs.RequestActionPass)
	}
	return hookJSTestResult{
		Status: hookJSTestOK, Key: key, Action: action, Message: answer.Message,
		Body: answer.Body, Model: answer.Model, Headers: answer.Headers,
	}
}

// locateDraftFailure compiles each source on its own to name the one that does
// not compile.
func locateDraftFailure(sources map[string]string, compileErr error) (string, int) {
	for key, source := range sources {
		if err := hookjs.CompileSources(map[string]string{key: source}); err != nil {
			return key, authorLine(err)
		}
	}
	return "", authorLine(compileErr)
}

func requestBodyStreams(body []byte) bool {
	return bytes.Contains(body, []byte(`"stream":true`)) || bytes.Contains(body, []byte(`"stream": true`))
}

// GetHookJSTypes answers the TypeScript declaration the editor offers for
// download. web/public/hookjs/types.d.ts is the same document, served by the
// dashboard, so the copy a customer opens in an IDE and the copy the editor
// completes from do not drift.
func GetHookJSTypes(c *gin.Context) {
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(hookJSTypesDeclaration))
}

//go:embed types.d.ts
var hookJSTypesDeclaration string
