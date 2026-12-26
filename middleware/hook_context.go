package middleware

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	relaykittypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// refreshHookScripts re-reads the script setting when it changed and enough
// time has passed since the last load. A saved setting bumps the scripts
// epoch, which skips the interval so the next request already runs the new
// script.
func refreshHookScripts() {
	hookLoadMu.Lock()
	defer hookLoadMu.Unlock()
	epoch := hookjs.Epoch()
	if epoch == hookEpoch && time.Since(hookLoadedAt) < hookLoadInterval {
		return
	}
	hookEpoch = epoch
	hookLoadedAt = time.Now()
	raw := model_setting.GetGlobalSettings().HookJSValue()
	if raw == hookLoaded {
		return
	}
	if published, ok := hookjs.LoadedSetting(); ok && published == raw {
		// A save already compiled this text. A build without the runtime cannot
		// create a runtime for it, so the reload is left for a build that can.
		if hookjs.Bundled() {
			hookLoaded = raw
			return
		}
	}
	sources, err := hookjs.ParseScripts(raw)
	if err != nil {
		common.SysLog("gateway hook: invalid hookjs setting ignored: " + err.Error())
		return
	}
	if err := hookjs.LoadSetting(raw, sources); err != nil {
		common.SysLog("gateway hook: scripts not loaded: " + err.Error())
		return
	}
	hookLoaded = raw
}

// callRequestHook runs one scope's request Hook with a deadline of its own.
func callRequestHook(c *gin.Context, item hookScope, body []byte) (hookjs.RequestHookResult, bool) {
	ctx, cancel := requestHookContext(c, item, body)
	defer cancel()
	input := requestHookInput(c, item, body)
	if item.run != nil {
		return item.run(input)
	}
	return hookjs.RunRequestScope(ctx, item.scope, input)
}

// requestHookInfo answers the read-only facts a script reads.
func requestHookInfo(c *gin.Context, modelName, group string, body []byte) hookjs.HookInfo {
	facts, _ := readHookFacts(c)
	return facts.fill(hookjs.HookInfo{
		Model:     modelName,
		Group:     group,
		Path:      c.Request.URL.Path,
		Method:    c.Request.Method,
		Stream:    requestStreams(body),
		RequestID: c.GetString(common.RequestIdKey),
	})
}

// readHookFacts computes the read-only request facts from the stored body once
// and caches them on the context.
func readHookFacts(c *gin.Context) (hookFacts, bool) {
	if cached, found := c.Get(hookFactsKey); found {
		if facts, ok := cached.(hookFacts); ok {
			return facts, true
		}
	}
	facts := hookFacts{
		tokenGroup: c.GetString(string(constant.ContextKeyUserGroup)),
		tokenID:    c.GetInt(string(constant.ContextKeyTokenId)),
		tokenName:  c.GetString("token_name"),
	}
	if transportOf(c) != nil || c.Request.Method == http.MethodGet || c.Request.Body == nil {
		return facts, true
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return facts, false
	}
	body, err := storage.Bytes()
	if err != nil {
		return facts, false
	}
	read := hookjs.BodyFactsFor(body)
	c.Set(hookjs.ContextKeyRequestFacts, read)
	facts.hasTools, facts.contextChars = read.HasTools, read.ContextChars
	facts.hasImages, facts.hasAudio, facts.toolNames = read.HasImages, read.HasAudio, read.ToolNames
	c.Set(hookFactsKey, facts)
	return facts, true
}

// fill copies the facts into a HookInfo handed to a script.
func (facts hookFacts) fill(info hookjs.HookInfo) hookjs.HookInfo {
	info.TokenGroup = facts.tokenGroup
	info.TokenID = facts.tokenID
	info.TokenName = facts.tokenName
	info.HasTools = facts.hasTools
	info.ContextChars = facts.contextChars
	info.HasImages = facts.hasImages
	info.HasAudio = facts.hasAudio
	info.ToolNames = facts.toolNames
	return info
}

type hookRejection struct {
	status  int
	message string
}

func hookStatusCode(status int) int {
	if status < 400 || status > 599 {
		return http.StatusForbidden
	}
	return status
}

// answerHookRejection writes the rejection in the error shape of the inbound
// protocol.
func answerHookRejection(c *gin.Context, rejection *hookRejection) {
	body := hookjs.SyntheticErrorBody(SyntheticProtocolOf(c), rejection.status, rejection.message)
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Header("Content-Length", jsonNumber(len(body)))
	c.Status(rejection.status)
	_, _ = c.Writer.Write(body)
	c.Abort()
}

// answerSynthetic writes the request Hook's own answer and stops the chain.
func answerSynthetic(c *gin.Context, synthetic *hookjs.SyntheticRespond) {
	if err := hookjs.WriteSyntheticResponse(c, synthetic.Protocol, synthetic.Body, synthetic.Stream); err != nil {
		c.Header("Content-Type", "application/json; charset=utf-8")
		body := hookjs.SyntheticErrorBody(SyntheticProtocolOf(c), http.StatusBadRequest, "the gateway's request hook answered an invalid body")
		c.Status(http.StatusBadRequest)
		_, _ = c.Writer.Write(body)
	}
	c.Abort()
}

// setModelMember replaces the top-level model value and keeps every other byte
// of the body as the client wrote it.
func setModelMember(body []byte, model string) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, fmt.Errorf("the body is not a JSON object")
	}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := keyToken.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if key == "model" {
			encoded, err := json.Marshal(model)
			if err != nil {
				return nil, err
			}
			// InputOffset counts the value itself, so the value starts as many
			// bytes before it as the raw message is long.
			start := int(decoder.InputOffset()) - len(value)
			rewritten := make([]byte, 0, len(body)-len(value)+len(encoded))
			rewritten = append(rewritten, body[:start]...)
			rewritten = append(rewritten, encoded...)
			return append(rewritten, body[start+len(value):]...), nil
		}
	}
	return nil, fmt.Errorf("the body has no model member")
}

func jsonObject(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

func requestStreams(body []byte) bool {
	return bytes.Contains(body, []byte(`"stream":true`)) || bytes.Contains(body, []byte(`"stream": true`))
}

func cloneResponseHeaders(header http.Header) map[string][]string {
	clone := make(map[string][]string, len(header))
	for name, values := range header {
		clone[name] = append([]string(nil), values...)
	}
	return clone
}

func jsonNumber(value int) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// logUserHookError records a limitation a user script hit, so the operator can
// explain it while the request itself is unaffected.
func logUserHookError(c *gin.Context, message string) {
	setAdminInfo(c, hookjs.UserHookErrorAdminKey, map[string]any{"message": message})
}

// setAdminInfo records one entry of other.admin_info that the consume log
// publishes. Only an administrator reads it.
func setAdminInfo(c *gin.Context, key string, value any) {
	entries, _ := c.Get(hookAdminInfoKey)
	current, _ := entries.(map[string]any)
	if current == nil {
		current = map[string]any{}
	}
	if _, exists := current[key]; exists && key != hookjs.UserHookErrorAdminKey {
		return
	}
	current[key] = value
	c.Set(hookAdminInfoKey, current)
}

// HookAdminInfo answers the entries the Hook recorded for other.admin_info.
func HookAdminInfo(c *gin.Context) map[string]any {
	entries, _ := c.Get(hookAdminInfoKey)
	current, _ := entries.(map[string]any)
	return current
}

// UpstreamErrorAttempt applies an upstream_error verdict to the retry loop. A
// retry marks the channel as retryable, and a fail replaces the message the
// client reads. It answers the error unchanged when the Hook said nothing.
func UpstreamErrorAttempt(c *gin.Context, apiErr *relaykittypes.NewAPIError, channelId int, body []byte) *relaykittypes.NewAPIError {
	if c == nil || apiErr == nil {
		return apiErr
	}
	status := apiErr.StatusCode
	result, called := UpstreamErrorHook(c, channelId, status, body)
	if !called {
		return apiErr
	}
	switch result.Action {
	case hookjs.UpstreamErrorRetry:
		retried := relaykittypes.NewErrorWithStatusCode(fmt.Errorf("%s", apiErr.Error()), relaykittypes.ErrorCodeDoRequestFailed, apiErr.StatusCode)
		retried.RelayError = apiErr.RelayError
		return retried
	case hookjs.UpstreamErrorFail:
		return relaykittypes.NewError(fmt.Errorf("%s", result.Message), apiErr.GetErrorCode(), relaykittypes.ErrOptionWithStatusCode(apiErr.StatusCode), relaykittypes.ErrOptionWithSkipRetry())
	default:
		return apiErr
	}
}

const hookAdminInfoKey = "gateway_hook_admin_info"
