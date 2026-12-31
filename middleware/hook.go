package middleware

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/pkg/telemetry"
	"github.com/186526/new-api/relaykit/ir"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/186526/new-api/setting/safeguard_setting"
	"github.com/186526/new-api/setting/user_hook"
	"github.com/gin-gonic/gin"
)

const (
	// hookLoadInterval bounds how often the edited script setting is re-read.
	// The option sync already runs every SYNC_FREQUENCY seconds; this only
	// decides how quickly a changed setting reaches the running scripts.
	hookLoadInterval = 30 * time.Second
	// hookCallTimeout is the wall-clock budget of one administrator Hook call.
	// The runtime keeps its own tighter limit; this one also covers loading.
	hookCallTimeout = time.Second
	// hookRunningKey marks a request whose hooks already ran. An upstream that
	// came through POST /responses reaches the relay as a fresh context, so the
	// relay asks the same middleware again on that route.
	hookRunningKey = "gateway_hook_running"
	// hookResponseRewriteLimit is the largest non-streaming answer a Hook may
	// rewrite. It matches the sandbox input ceiling: a larger answer could be
	// buffered but never reach the script.
	hookResponseRewriteLimit = 1 << 20
	// hookFactsKey caches the read-only request facts on the gin context so the
	// response hook and the stream observation reuse the request hook's view.
	hookFactsKey = "gateway_hook_facts"
	// hookSkipResponseBuffer lets a transport that writes its own frames (the
	// Responses WebSocket) run the request Hook without the body buffering.
	HookSkipResponseBufferKey = "gateway_hook_skip_response_buffer"
	// hookUserScriptKey carries the token's bound user script for the stream
	// observation, which runs after the middleware's context is gone.
	hookUserScriptKey = "gateway_hook_user_script"
	// hookModelVerifiedKey records a model the Hook already checked against the
	// token's limits, so the distributor does not charge or check it twice.
	hookModelVerifiedKey = "gateway_hook_model_verified"
	// hookRejectionKey marks a request the Hook already answered, so the relay
	// does not bill it.
	hookRejectionKey = "gateway_hook_rejected"
	// hookPolicySafeguardKey carries a request's policy override of the
	// automatic classifier: "force" judges every request, "skip" judges none.
	hookPolicySafeguardKey = "gateway_hook_safeguard_policy"
)

// ContextKeyHookSafeguardPolicy is the gin key the relay reads the classifier
// override from.
const ContextKeyHookSafeguardPolicy = hookPolicySafeguardKey

// HookSafeguard decisions a request Hook asked for.
const (
	HookSafeguardForce = "force"
	HookSafeguardSkip  = "skip"
)

// HookSafeguardOverride answers the classifier decision a request Hook set, or
// an empty string when no request Hook set one.
func HookSafeguardOverride(c *gin.Context) string {
	value, _ := c.Get(hookPolicySafeguardKey)
	decision, _ := value.(string)
	return decision
}

// hookFacts are the read-only request facts a script reads through HookInfo.
type hookFacts struct {
	tokenGroup   string
	tokenID      int
	tokenName    string
	hasTools     bool
	contextChars int
	hasImages    bool
	hasAudio     bool
	toolNames    []string
}

// hookScope is one script a request runs: an administrator field or the
// token's bound user script.
type hookScope struct {
	scope hookjs.Scope
	field hookjs.HookField
	user  bool
	// run answers the scope's request Hook; the zero value runs the published
	// runtime the scope names.
	run func(hookjs.RequestHookInput) (hookjs.RequestHookResult, bool)
}

var (
	hookLoadMu   sync.Mutex
	hookLoadedAt time.Time
	hookLoaded   string
	hookEpoch    uint64
)

// GatewayHook runs the administrator's TypeScript hooks and the token's user
// script against the relay request and the body of a non-streaming answer.
//
// It sits before the distributor, so a script may change the model or narrow
// the channels the request is routed with. Streamed answers keep their bytes:
// the response hook is only offered a complete body, and the stream's end is
// observed beside the answer.
func GatewayHook() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetBool(hookRunningKey) {
			c.Next()
			return
		}
		finishObservation := service.BeginGatewayObservation(c, IsResponsesWSFrame(c))
		defer finishObservation()
		service.CaptureSessionUsage(c)
		service.CaptureGatewayBudget(c)
		refreshHookScripts()
		var chain []hookScope
		if hookjs.HasGatewayScripts() || hasInboundPolicy() || c.GetBool(string(constant.ContextKeyTokenHookScriptEnabled)) {
			prepareHookTransport(c)
			if requestModel(c) == "" && transportOf(c) == nil {
				resolveInitialHookModel(c)
			}
			chain = resolveHookChain(c)
		}
		if len(chain) > 0 || hookjs.HasUpstreamScripts() {
			c.Request = c.Request.WithContext(hookjs.WithExecutionRoute(c.Request.Context(), service.ReadSessionUsage(c), hookRoute(c)))
		}
		if len(chain) == 0 && !hasInboundPolicy() {
			c.Next()
			return
		}
		c.Set(hookRunningKey, true)

		keys := make([]hookjs.Scope, 0, len(chain))
		for _, item := range chain {
			keys = append(keys, item.scope)
		}
		c.Set(hookjs.ContextKeyHookChain, keys)
		if user := userScopeOf(chain); user.Key != "" {
			c.Set(hookUserScriptKey, user)
			c.Set(hookjs.ContextKeyHookKey, user)
		}
		// The chain runs before channel selection, so a respond answers a model
		// that no channel serves; the scripts of a request with a channel see
		// the same body either way.
		rejection, synthetic := runRequestChain(c, chain)
		if rejection != nil {
			answerHookRejection(c, rejection)
			return
		}
		if synthetic != nil {
			answerSynthetic(c, synthetic)
			return
		}
		if len(chain) == 0 || c.GetBool(HookSkipResponseBufferKey) || c.Request.Method == http.MethodGet {
			c.Next()
			return
		}
		model := c.GetString("original_model")
		facts, _ := readHookFacts(c)
		writer := &hookResponseWriter{
			ResponseWriter: c.Writer,
			request:        c,
			responseChain:  responseChainOf(chain),
			model:          model,
			group:          c.GetString(string(constant.ContextKeyUserGroup)),
			facts:          facts,
		}
		c.Writer = writer
		c.Next()
		writer.finish(c.Request.Context(), c)
	}
}

// Channel bindings only run on an upstream attempt.
func resolveHookChain(c *gin.Context) []hookScope {
	var chain []hookScope
	key := hookjs.Select(requestModel(c), c.GetString(string(constant.ContextKeyUsingGroup)))
	if hookjs.Loaded(key) {
		field, _ := hookjs.FieldFor(key)
		if !strings.HasPrefix(field.Binding, hookjs.BindingChannelPrefix) && field.Mode != hookjs.ModeUpstreamRequest && field.Mode != hookjs.ModeUpstreamError {
			chain = append(chain, hookScope{scope: hookjs.Scope{Level: hookjs.ScopeGlobal, Key: key}, field: field})
		}
	}
	if user := boundUserScope(c); user.Key != "" {
		chain = append(chain, hookScope{scope: user, user: true})
	}
	return chain
}

// requestModel answers the model the request names before the distributor runs.
func requestModel(c *gin.Context) string {
	if model := c.GetString("original_model"); model != "" {
		return model
	}
	return c.GetString("model")
}

// boundUserScope answers the user script the token bound, when the
// administrator enabled user scripts for the caller's group.
func boundUserScope(c *gin.Context) hookjs.Scope {
	setting := user_hook.Get()
	if !setting.Enabled || !user_hook.AvailableFor(c.GetString(string(constant.ContextKeyUserGroup))) {
		return hookjs.Scope{}
	}
	hook, ok := model.CachedUserHookForToken(tokenFromContext(c))
	if !ok {
		return hookjs.Scope{}
	}
	// An edited script replaces its entry, so the process runs the revision it
	// holds. A registry that lost the entry (eviction) or never held it loads the
	// current source before the request continues.
	registry := hookjs.ProcessUserRegistry()
	if !registry.Holds(hook.Id, hook.Script) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), hookCallTimeout)
		defer cancel()
		if err := registry.Install(ctx, hook.Id, hook.Name, hook.Script); err != nil {
			common.SysError(fmt.Sprintf("gateway hook: user script %d not loaded: %s", hook.Id, err.Error()))
			return hookjs.Scope{}
		}
	}
	return hookjs.Scope{Level: hookjs.ScopeUser, Key: fmt.Sprintf("%d", hook.Id), Name: hook.Name}
}

// tokenFromContext answers a token carrying the user script the request was
// authenticated with, without another database read.
func tokenFromContext(c *gin.Context) *model.Token {
	hookId, _ := c.Get(string(constant.ContextKeyTokenHookScriptId))
	enabled, _ := c.Get(string(constant.ContextKeyTokenHookScriptEnabled))
	token := &model.Token{
		Id:     c.GetInt(string(constant.ContextKeyTokenId)),
		UserId: c.GetInt(string(constant.ContextKeyUserId)),
	}
	if id, ok := hookId.(int); ok {
		token.HookUserScriptId = id
	}
	if flag, ok := enabled.(bool); ok {
		token.HookUserScriptEnabled = flag
	}
	return token
}

// userScopeOf answers the chain's user scope, or an empty scope.
func userScopeOf(chain []hookScope) hookjs.Scope {
	for _, item := range chain {
		if item.user {
			return item.scope
		}
	}
	return hookjs.Scope{}
}

// responseChainOf answers the scopes a non-streaming answer runs, the
// administrator's first and the user's last.
func responseChainOf(chain []hookScope) []hookScope {
	ordered := make([]hookScope, 0, len(chain))
	for _, item := range chain {
		if !item.user {
			ordered = append(ordered, item)
		}
	}
	if user := userScopeOf(chain); user.Key != "" {
		ordered = append(ordered, hookScope{scope: user, user: true})
	}
	return ordered
}

// runRequestChain runs the request phase, the user's script first so the
// administrator's rules judge its rewrite, and answers the rejection or the
// synthetic body to write. It stops at the first answer.
func runRequestChain(c *gin.Context, chain []hookScope) (*hookRejection, *hookjs.SyntheticRespond) {
	defer telemetry.Step(c, "hook.request")()
	transport := transportOf(c)
	var body []byte
	if transport != nil {
		body = transport.document
	} else {
		if c.Request.Method == http.MethodGet || c.Request.Body == nil || common.IsMultipartFormContentType(c.GetHeader("Content-Type")) {
			return nil, nil
		}
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, nil
		}
		c.Request.Body = io.NopCloser(storage)
		body, err = storage.Bytes()
		if err != nil {
			return nil, nil
		}
	}
	if !jsonObject(body) {
		return nil, nil
	}
	original := body
	requestOrder := make([]hookScope, 0, len(chain))
	for _, item := range chain {
		if item.user {
			requestOrder = append(requestOrder, item)
		}
	}
	for _, item := range chain {
		if !item.user {
			requestOrder = append(requestOrder, item)
		}
	}
	// A user's synthetic answer waits until the administrator's rules have run:
	// a global reject or its own synthetic answer still governs what the client
	// reads, and a global rewrite of the body drops the user's answer because the
	// rewritten request is the one that travels upstream.
	var answer *hookjs.SyntheticRespond
	for _, item := range requestOrder {
		if item.user && answer != nil {
			continue
		}
		rejection, synthetic, next := runOneRequestHook(c, item, body)
		if rejection != nil {
			return rejection, nil
		}
		if synthetic != nil && item.user {
			answer = synthetic
		} else if synthetic != nil {
			return nil, synthetic
		}
		if !item.user && !bytes.Equal(next, body) {
			answer = nil
		}
		body = next
	}
	if answer == nil && hasInboundPolicy() {
		var rejection *hookRejection
		body, rejection = applyInboundPolicy(c, body)
		if rejection != nil {
			return rejection, nil
		}
	}
	if transport != nil && !bytes.Equal(original, body) && answer == nil {
		transport.document = body
		if err := transport.commit(c); err != nil {
			return &hookRejection{status: http.StatusBadRequest, message: "cannot apply changes to the request"}, nil
		}
	}
	return nil, answer
}

// runOneRequestHook offers the current body to one scope and applies the
// capability its level allows.
func runOneRequestHook(c *gin.Context, item hookScope, body []byte) (*hookRejection, *hookjs.SyntheticRespond, []byte) {
	result, called := callRequestHook(c, item, body)
	if !called {
		return nil, nil, body
	}
	capabilities := capabilitiesFor(item)
	switch result.Action {
	case hookjs.RequestActionReject:
		message := strings.TrimSpace(result.Message)
		if message == "" {
			message = "the gateway's request hook refused this request"
		}
		c.Set(hookRejectionKey, true)
		return &hookRejection{status: hookStatusCode(result.Status), message: message}, nil, body
	case hookjs.RequestActionRespond:
		if !capabilities.respond {
			logUserHookError(c, "respond is disabled for this script")
			return nil, nil, body
		}
		if !respondAllowedOnTransport(c) {
			return nil, nil, body
		}
		c.Set(hookRejectionKey, true)
		synthetic := &hookjs.SyntheticRespond{Protocol: SyntheticProtocolOf(c), Body: result.Body, Stream: hookRoute(c).Family != ir.Decision && requestStreams(body)}
		return nil, synthetic, body
	case hookjs.RequestActionRewrite, hookjs.RequestActionPass:
		if result.Action == hookjs.RequestActionPass {
			result.Body, result.Model, result.Headers = nil, "", nil
		}
		next := applyHookRewrite(c, item, body, result, capabilities)
		if rejection := rewriteRejection(c); rejection != nil {
			return rejection, nil, body
		}
		return nil, nil, next
	}
	return nil, nil, body
}

// requestHookInput builds the contract input for one scope.
func requestHookInput(c *gin.Context, item hookScope, body []byte) hookjs.RequestHookInput {
	info := requestHookInfo(c, requestModel(c), c.GetString(string(constant.ContextKeyUserGroup)), body)
	info.Protocol = string(SyntheticProtocolOf(c))
	if item.user {
		return hookjs.RequestHookInput{
			Headers:    requestHeadersForUser(c.Request.Header),
			Body:       body,
			Info:       info,
			ScopeLevel: hookjs.ScopeUser,
		}
	}
	policy := safeguard_setting.Get()
	return hookjs.RequestHookInput{
		Headers:    c.Request.Header.Clone(),
		Body:       body,
		Info:       info,
		ScopeLevel: hookjs.ScopeGlobal,
		Config:     hookjs.GlobalConfig(model_setting.GetGlobalSettings().HookJSValue()),
		Policy:     &hookjs.HookPolicyState{SafeguardEnabled: policy.Enabled, HasTools: info.HasTools},
	}
}

// requestHeadersForUser answers the headers a user script may read. Credentials
// and forwarding metadata stay with the gateway.
func requestHeadersForUser(header http.Header) map[string][]string {
	visible := make(map[string][]string, len(header))
	for name, values := range header {
		if hookjs.IsCredentialHeader(name) {
			continue
		}
		visible[name] = append([]string(nil), values...)
	}
	return visible
}
