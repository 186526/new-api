package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
)

const (
	// hookLoadInterval bounds how often the edited script setting is re-read.
	// The option sync already runs every SYNC_FREQUENCY seconds; this only
	// decides how quickly a changed setting reaches the running scripts.
	hookLoadInterval = 30 * time.Second
	// hookCallTimeout is the wall-clock budget of one Hook call. The runtime
	// keeps its own tighter limit; this one also covers script loading.
	hookCallTimeout = time.Second
	// hookRunningKey marks a request whose hooks already ran. An upstream that
	// came through POST /responses reaches the relay as a fresh context, so the
	// relay asks the same middleware again on that route.
	hookRunningKey = "gateway_hook_running"
	// hookResponseRewriteLimit is the largest non-streaming answer a Hook may
	// rewrite. A larger answer is passed through as the upstream wrote it.
	hookResponseRewriteLimit = 4 << 20
	// hookFactsKey caches the read-only request facts on the gin context so the
	// response hook and the stream observation reuse the request hook's view.
	hookFactsKey = "gateway_hook_facts"
)

// hookFacts are the read-only request facts a script reads through HookInfo.
type hookFacts struct {
	tokenGroup   string
	tokenID      int
	hasTools     bool
	contextChars int
}

var (
	hookLoadMu   sync.Mutex
	hookLoadedAt time.Time
	hookLoaded   string
	hookEpoch    uint64
)

// GatewayHook runs the administrator's JavaScript hooks against the relay
// request body and the body of a non-streaming answer.
//
// It sits before the distributor, so a script may change the model the request
// is routed with. Streamed requests and streamed answers keep their bytes: the
// response hook is only offered a complete body.
func GatewayHook() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetBool(hookRunningKey) {
			c.Next()
			return
		}
		refreshHookScripts()
		// The key names a group, then a model, then the empty fallback; the
		// request's model is what the setting matches before the distributor
		// starts.
		model := c.GetString("original_model")
		if model == "" {
			model = c.GetString("model")
		}
		group := c.GetString(string(constant.ContextKeyUserGroup))
		key := hookjs.Select(model, group)
		if key == "" && !hookjs.Loaded(key) {
			c.Next()
			return
		}
		c.Set(hookRunningKey, true)
		c.Set(hookjs.ContextKeyHookKey, key)
		// The two calls get a deadline each: one context shared across the
		// whole upstream call would be expired before a slow model answers,
		// and the response hook would then never run.
		requestCtx, cancelRequest := context.WithTimeout(c.Request.Context(), hookCallTimeout)
		rejection := applyRequestHook(c, requestCtx, key, model, group)
		cancelRequest()
		if rejection != nil {
			answerHookRejection(c, rejection)
			return
		}
		model = c.GetString("original_model")

		facts, _ := readHookFacts(c)
		writer := &hookResponseWriter{ResponseWriter: c.Writer, key: key, model: model, group: group, facts: facts}
		c.Writer = writer
		c.Next()
		writer.finish(c.Request.Context())
	}
}

// hookResponseWriter buffers a complete answer so the response hook can rewrite
// it before the client sees a byte of it. A streamed answer is passed straight
// through.
type hookResponseWriter struct {
	gin.ResponseWriter
	key      string
	model    string
	group    string
	facts    hookFacts
	overflow bool
	streamed bool
	buffer   bytes.Buffer
	status   int
}

func (writer *hookResponseWriter) WriteHeader(status int) {
	if writer.status == 0 {
		writer.status = status
	}
}

func (writer *hookResponseWriter) Write(data []byte) (int, error) {
	if writer.overflow {
		return writer.ResponseWriter.Write(data)
	}
	if writer.buffer.Len()+len(data) > hookResponseRewriteLimit {
		writer.overflow = true
		writer.ResponseWriter.WriteHeader(writer.statusOrOK())
		if _, err := writer.ResponseWriter.Write(writer.buffer.Bytes()); err != nil {
			return 0, err
		}
		writer.buffer.Reset()
		return writer.ResponseWriter.Write(data)
	}
	if !writer.streamed {
		writer.buffer.Write(data)
		return len(data), nil
	}
	return writer.ResponseWriter.Write(data)
}

func (writer *hookResponseWriter) WriteString(text string) (int, error) {
	return writer.Write([]byte(text))
}

func (writer *hookResponseWriter) Flush() {
	writer.streamed = true
	writer.ResponseWriter.WriteHeader(writer.statusOrOK())
	if writer.buffer.Len() > 0 {
		_, _ = writer.ResponseWriter.Write(writer.buffer.Bytes())
		writer.buffer.Reset()
	}
	writer.ResponseWriter.Flush()
}

func (writer *hookResponseWriter) statusOrOK() int {
	if writer.status == 0 {
		return http.StatusOK
	}
	return writer.status
}

// finish delivers the buffered answer, rewritten by the response hook when one
// applies.
func (writer *hookResponseWriter) finish(client context.Context) {
	if writer.streamed || writer.overflow {
		return
	}
	body := writer.buffer.Bytes()
	ctx, cancel := context.WithTimeout(client, hookCallTimeout)
	defer cancel()
	rewritten := applyResponseHook(ctx, writer.key, writer.model, writer.group, writer.facts, writer.statusOrOK(), body, writer.Header())
	if rewritten != nil {
		body = rewritten
		writer.Header().Set("Content-Length", jsonNumber(len(body)))
	} else if len(body) > 0 {
		writer.Header().Set("Content-Length", jsonNumber(len(body)))
	}
	writer.ResponseWriter.WriteHeader(writer.statusOrOK())
	if len(body) > 0 {
		_, _ = writer.ResponseWriter.Write(body)
	}
}

// refreshHookScripts re-reads the script setting when it changed and enough time
// has passed since the last load. A saved setting bumps the scripts epoch, which
// skips the interval so the next request already runs the new script.
func refreshHookScripts() {
	hookLoadMu.Lock()
	defer hookLoadMu.Unlock()
	epoch := hookjs.Epoch()
	if epoch == hookEpoch && time.Since(hookLoadedAt) < hookLoadInterval {
		return
	}
	hookEpoch = epoch
	hookLoadedAt = time.Now()
	raw := string(model_setting.GetGlobalSettings().HookJS)
	if raw == hookLoaded {
		// A save of the same text still leaves the published set in place.
		return
	}
	if published, ok := hookjs.LoadedSetting(); ok && published == raw {
		// The save already compiled and published this text.
		hookLoaded = raw
		return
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

// applyRequestHook offers the stored request body to the request hook. It
// answers the rejection to write, and the body to forward with it.
func applyRequestHook(c *gin.Context, ctx context.Context, key, model, group string) *hookRejection {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil
	}
	body, err := storage.Bytes()
	if err != nil || !jsonObject(body) {
		return nil
	}
	input := hookjs.RequestHookInput{
		Headers: c.Request.Header.Clone(),
		Body:    body,
		Info:    requestHookInfo(c, model, group, body),
	}
	result, called := hookjs.RunRequest(ctx, key, input)
	if !called {
		return nil
	}
	switch result.Action {
	case hookjs.RequestActionReject:
		reason := result.Message
		if reason == "" {
			reason = "the gateway's request hook refused this request"
		}
		return &hookRejection{status: hookStatusCode(result.Status), message: reason}
	case hookjs.RequestActionRewrite:
		applyRequestRewrite(c, body, result)
	}
	return nil
}

func requestHookInfo(c *gin.Context, model, group string, body []byte) hookjs.HookInfo {
	facts, _ := readHookFacts(c)
	return facts.fill(hookjs.HookInfo{
		Model:     model,
		Group:     group,
		Path:      c.Request.URL.Path,
		Method:    c.Request.Method,
		Stream:    requestStreams(body),
		RequestID: c.GetString(common.RequestIdKey),
	})
}

// readHookFacts computes the read-only request facts from the stored body once
// and caches them on the context. An unreadable body is not cached, so a later
// phase can still read it.
func readHookFacts(c *gin.Context) (hookFacts, bool) {
	if cached, found := c.Get(hookFactsKey); found {
		if facts, ok := cached.(hookFacts); ok {
			return facts, true
		}
	}
	facts := hookFacts{
		tokenGroup: c.GetString(string(constant.ContextKeyUserGroup)),
		tokenID:    c.GetInt(string(constant.ContextKeyTokenId)),
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return facts, false
	}
	body, err := storage.Bytes()
	if err != nil {
		return facts, false
	}
	facts.hasTools, facts.contextChars = hookjs.BodyFacts(body)
	c.Set(hookFactsKey, facts)
	return facts, true
}

// fill copies the facts into a HookInfo handed to a script.
func (facts hookFacts) fill(info hookjs.HookInfo) hookjs.HookInfo {
	info.TokenGroup = facts.tokenGroup
	info.TokenID = facts.tokenID
	info.HasTools = facts.hasTools
	info.ContextChars = facts.contextChars
	return info
}

// applyRequestRewrite stores the rewritten body and headers for the rest of
// the request.
func applyRequestRewrite(c *gin.Context, original []byte, result hookjs.RequestHookResult) {
	body := original
	if len(result.Body) > 0 {
		body = result.Body
	}
	if result.Model != "" {
		if rewritten, err := setModelMember(body, result.Model); err == nil {
			body = rewritten
		}
	}
	if result.Model != "" {
		common.SetContextKey(c, constant.ContextKeyOriginalModel, result.Model)
		c.Set("original_model", result.Model)
	}
	if !bytes.Equal(body, original) {
		if storage, err := common.CreateBodyStorage(body); err == nil {
			c.Set(common.KeyBodyStorage, storage)
			c.Set(common.KeyRawBodyStorage, storage)
			c.Set(common.KeyRequestBody, nil)
			if reader, readErr := storage.NewReader(); readErr == nil {
				c.Request.Body = reader
				c.Request.ContentLength = storage.Size()
				c.Request.GetBody = storage.NewReader
			}
		}
	}
	for name, values := range result.Headers {
		c.Request.Header.Del(name)
		for _, value := range values {
			c.Request.Header.Add(name, value)
		}
	}
}

// applyResponseHook offers a complete answer to the response hook and answers
// the bytes to deliver.
func applyResponseHook(ctx context.Context, key, model, group string, facts hookFacts, status int, body []byte, header http.Header) []byte {
	if len(body) == 0 || !jsonObject(body) {
		return nil
	}
	input := hookjs.ResponseHookInput{
		Headers:    cloneResponseHeaders(header),
		Body:       body,
		StatusCode: status,
		Info:       facts.fill(hookjs.HookInfo{Model: model, Group: group}),
	}
	result, called := hookjs.RunResponse(ctx, key, input)
	if !called || result.Action != hookjs.ResponseActionRewrite || len(result.Body) == 0 {
		return nil
	}
	for name, values := range result.Headers {
		header.Del(name)
		for _, value := range values {
			header.Add(name, value)
		}
	}
	return result.Body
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
	if strings.Contains(c.Request.URL.Path, "/v1/messages") {
		c.AbortWithStatusJSON(rejection.status, gin.H{"type": "error", "error": gin.H{"type": "permission_error", "message": rejection.message}})
		return
	}
	body := types.OpenAIError{Message: rejection.message, Type: "invalid_request_error", Code: "hook_rejected"}
	c.AbortWithStatusJSON(rejection.status, gin.H{"error": body})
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
			offset := int(decoder.InputOffset())
			before := body[:offset-len(value)]
			// The raw value sits at the end of what the decoder consumed; keep
			// every earlier byte and replace only that value.
			return append(append(append([]byte{}, before...), encoded...), body[offset:]...), nil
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
