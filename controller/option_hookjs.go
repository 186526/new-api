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

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/186526/new-api/setting/user_hook"

	"github.com/gin-gonic/gin"
)

// hookJSTestBodyLimit bounds the body a test run hands a draft script. It is the
// same 1 MiB a live request may carry into a Hook.
const hookJSTestBodyLimit = 1 << 20

// hookJSSaveBodyLimit bounds the whole {fields,size} value one save carries.
const hookJSSaveBodyLimit = 1 << 20

// GetHookJSScripts answers the stored `global.hookjs` value.
func GetHookJSScripts(c *gin.Context) {
	common.ApiSuccess(c, gin.H{"hookjs": json.RawMessage(model_setting.GetGlobalSettings().HookJSValue())})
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
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, hookJSSaveBodyLimit+1))
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if len(body) > hookJSSaveBodyLimit {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The Hook setting exceeds 1 MiB"))
		return
	}
	if err := common.Unmarshal(body, &request); err != nil || len(bytes.TrimSpace(request.HookJS)) == 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if err := saveHookJSScripts(string(request.HookJS)); err != nil {
		answerScriptProblem(c, request.HookJS, err)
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
	// Publishing remembers the saved text, so the next request finds this set
	// instead of compiling it a second time. The draft was compiled above, so
	// the publish path reuses that check.
	return hookjs.LoadSettingChecked(raw, sources)
}

// quickjsError reads the line a compile failure names, which the embedded
// QuickJS reports as "quickjs compile failed: <file>:<line>[:<column>]: <text>".
var quickjsError = regexp.MustCompile(`^.*?:(\d+)(?::\d+)?: `)

func authorLine(err error) int {
	match := quickjsError.FindStringSubmatch(err.Error())
	if match == nil {
		return 0
	}
	line, convErr := strconv.Atoi(match[1])
	if convErr != nil {
		return 0
	}
	return line
}

// scriptProblemMessage keeps the sentence a user reads and answers the
// compiler's location beside it, so a dialog never shows the sandbox's stack.
func scriptProblemMessage(err error) string {
	if line := authorLine(err); line > 0 {
		return fmt.Sprintf("The script does not compile (line %d)", line)
	}
	return "The script does not compile"
}

func answerScriptProblem(c *gin.Context, draft json.RawMessage, err error) {
	message := err.Error()
	scriptKey, line := locatingScriptFailure(draft, message)
	answer := gin.H{"success": false, "message": message, "field": scriptKey}
	if line > 0 {
		answer["line"] = line
	}
	c.JSON(http.StatusBadRequest, answer)
}

// locatingScriptFailure finds the key by compiling each script of the draft the
// administrator submitted, not the one currently stored: the stored scripts
// compile, which is why the save got this far.
func locatingScriptFailure(draft json.RawMessage, message string) (string, int) {
	sources, err := hookjs.ParseScripts(string(draft))
	if err != nil {
		return "", 0
	}
	return locateDraftFailure(sources, errors.New(message), hookjs.CompileSources)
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
	// Mode selects the sample: request (the default), response or redact.
	Mode string `json:"mode"`
	// Script is a draft source a user test runs under the key "user", instead
	// of the administrator setting HookJS carries.
	Script string          `json:"script"`
	HookJS json.RawMessage `json:"hookjs"`
}

const (
	hookJSTestModeRequest  = "request"
	hookJSTestModeResponse = "response"
	hookJSTestModeRedact   = "redact"
)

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
	// Mode names the sample a test ran: request, response or redact.
	Mode string `json:"mode,omitempty"`
	// Matches is the answer of a redact sample.
	Matches []hookjs.RedactMatch `json:"matches,omitempty"`
	// ElapsedMs is how long the draft took; StartedAt says when it ran.
	StartedAt string `json:"started_at,omitempty"`
	ElapsedMs int64  `json:"elapsed_ms,omitempty"`
	// Elapsed carries the same duration under the field name the editor read
	// before the redact sample was added.
	Elapsed int64 `json:"elapsed,omitempty"`
}

// hookJSTestRedactSample is the redact sample's text: Chinese, an emoji, an
// email address and an API key, so a script's offsets can be read against
// UTF-16 code units.
const hookJSTestRedactSample = "你好🙂 联系 alice@example.invalid，密钥 sk-abcdefghijklmnopqrstuvwxyz0123"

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
	result := runHookJSTest(request, false)
	result.StartedAt = started.Format(time.RFC3339Nano)
	result.ElapsedMs = time.Since(started).Milliseconds()
	result.Elapsed = result.ElapsedMs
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
	if len(bytes.TrimSpace(request.HookJS)) == 0 && request.Script == "" {
		request.HookJS = json.RawMessage(model_setting.GetGlobalSettings().HookJSValue())
	}
	if len(bytes.TrimSpace(request.Body)) == 0 {
		request.Body = json.RawMessage(`{}`)
	}
	if request.Mode == "" {
		request.Mode = hookJSTestModeRequest
	}
	if request.Path == "" {
		request.Path = "/v1/chat/completions"
	}
	return request, nil
}

func runHookJSTest(request hookJSTestRequest, userScope bool) hookJSTestResult {
	sources := map[string]string{"user": request.Script}
	if request.Script == "" {
		parsed, err := hookjs.ParseScripts(string(request.HookJS))
		if err != nil {
			return hookJSTestResult{Status: hookJSTestInvalid, Message: err.Error()}
		}
		sources = parsed
	}
	check := hookjs.Compile
	compileOne := hookjs.CompileSources
	if userScope {
		check = func(sources map[string]string) error {
			for _, source := range sources {
				return hookjs.CompileUserSource(source, "")
			}
			return nil
		}
		compileOne = func(sources map[string]string) error {
			for _, source := range sources {
				return hookjs.CompileUserSource(source, "")
			}
			return nil
		}
	}
	if err := check(sources); err != nil {
		key, line := locateDraftFailure(sources, err, compileOne)
		return hookJSTestResult{Status: hookJSTestInvalid, Field: key, Line: line, Message: err.Error()}
	}
	if request.Key == "" && request.Model == "" {
		return hookJSTestResult{Status: hookJSTestOK, Message: "the setting compiles"}
	}
	compile := func(sources map[string]string) (*hookjs.ScriptSet, error) {
		return hookjs.CompileSetLike(sources, string(request.HookJS))
	}
	timeout := 2 * time.Second
	if userScope {
		compile = hookjs.CompileUserSet
		timeout = user_hook.Timeout()
	}
	scripts, err := compile(sources)
	if err != nil {
		return hookJSTestResult{Status: hookJSTestInvalid, Message: err.Error()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	defer scripts.Close(ctx)
	key := scripts.Pick(request.Model, request.Key)
	if _, matched := sources[key]; !matched {
		return hookJSTestResult{Status: hookJSTestSkipped, Message: "no script matches this key or model"}
	}
	if hookjs.IsLifecycle(request.Mode) {
		input, err := lifecycleInput(request)
		if err != nil {
			return hookJSTestResult{Status: hookJSTestInvalid, Key: key, Mode: request.Mode, Message: err.Error()}
		}
		result, err := scripts.Preview(ctx, key, hookjs.PreviewInput{Name: request.Mode, Data: input, Resolve: resolveLifecyclePreview})
		if err != nil {
			return hookJSTestResult{Status: hookJSTestError, Key: key, Mode: request.Mode, Message: err.Error()}
		}
		return hookJSTestResult{Status: hookJSTestOK, Key: key, Mode: request.Mode, Body: result}
	}
	if request.Mode == hookJSTestModeRedact {
		return runHookJSRedactSample(ctx, scripts, key, request)
	}
	if request.Mode == hookJSTestModeResponse {
		return runHookJSResponseSample(ctx, scripts, key, request, userScope)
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
		ScopeLevel: scopeLevelForTest(userScope),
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
		Body: answer.Body, Model: answer.Model, Headers: answer.Headers, Mode: request.Mode,
	}
}

// scopeLevelForTest reports the scope a draft runs at: a user test never reads
// the administrator's config or utilities.
func scopeLevelForTest(userScope bool) hookjs.ScopeLevel {
	if userScope {
		return hookjs.ScopeUser
	}
	return hookjs.ScopeGlobal
}

// hookJSResponseSample stands in for the answer a relayed request receives,
// so a rule that only defines responseHook is run instead of its request side.
var hookJSResponseSample = json.RawMessage(`{"id":"chatcmpl-sample","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}]}`)

// runHookJSResponseSample runs the draft's responseHook against the sample
// answer and reports the action it answered.
func runHookJSResponseSample(ctx context.Context, scripts *hookjs.ScriptSet, key string, request hookJSTestRequest, userScope bool) hookJSTestResult {
	scope := hookjs.ScopeGlobal
	if userScope {
		scope = hookjs.ScopeUser
	}
	answer, err := scripts.Response(ctx, key, hookjs.ResponseHookInput{
		Headers:    request.Headers,
		Body:       hookJSResponseSample,
		Info:       hookjs.HookInfo{Model: request.Model, Group: request.Group, Path: request.Path, Method: http.MethodPost},
		StatusCode: http.StatusOK, ScopeLevel: scope,
	})
	if err != nil {
		return hookJSTestResult{Status: hookJSTestError, Key: key, Mode: hookJSTestModeResponse, Message: err.Error()}
	}
	action := string(answer.Action)
	if action == "" {
		action = string(hookjs.ResponseActionPass)
	}
	return hookJSTestResult{
		Status: hookJSTestOK, Key: key, Action: action, Message: answer.Message,
		Body: answer.Body, Model: answer.Model, Headers: answer.Headers, Mode: hookJSTestModeResponse,
	}
}

// runHookJSRedactSample offers one sample string to the draft's redactHook and
// answers the spans it reported.
func runHookJSRedactSample(ctx context.Context, scripts *hookjs.ScriptSet, key string, request hookJSTestRequest) hookJSTestResult {
	matches, err := scripts.Redact(ctx, key, hookjs.RedactHookInput{
		Items: []hookjs.RedactItem{{ID: 0, Scope: "user_messages", Path: "messages/0/content", Text: hookJSTestRedactSample}},
		Info:  hookjs.HookInfo{Model: request.Model, Group: request.Group, Path: request.Path, Method: http.MethodPost},
	})
	if err != nil {
		return hookJSTestResult{Status: hookJSTestError, Key: key, Mode: hookJSTestModeRedact, Message: err.Error()}
	}
	return hookJSTestResult{Status: hookJSTestOK, Key: key, Mode: hookJSTestModeRedact, Matches: matches}
}

// locateDraftFailure compiles each source on its own to name the one that does
// not compile.
func locateDraftFailure(sources map[string]string, compileErr error, compileOne func(map[string]string) error) (string, int) {
	for key, source := range sources {
		if err := compileOne(map[string]string{key: source}); err != nil {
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
	declaration := hookJSTypesDeclaration
	if c.Query("scope") == "user" {
		declaration = hookjsUserTypesDeclaration
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(declaration))
}

//go:embed types.d.ts
var hookJSTypesDeclaration string

//go:embed types.user.d.ts
var hookjsUserTypesDeclaration string
