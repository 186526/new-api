package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	hostdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/modelpath"
	relaykittypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/QuantumNous/new-api/setting/user_hook"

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

// GatewayHook runs the administrator's JavaScript hooks and the token's user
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
		service.CaptureGatewayBudget(c)
		refreshHookScripts()
		chain := resolveHookChain(c)
		if len(chain) == 0 {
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
		if c.GetBool(HookSkipResponseBufferKey) {
			c.Next()
			return
		}
		model := c.GetString("original_model")
		facts, _ := readHookFacts(c)
		writer := &hookResponseWriter{
			ResponseWriter: c.Writer,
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

// resolver answers the administrator fields that may run for a request: the
// selected key, then the model, then the empty fallback, each once, and never
// a channel-bound upstream field.
func resolveHookChain(c *gin.Context) []hookScope {
	var chain []hookScope
	seen := map[string]bool{}
	for _, key := range []string{
		hookjs.Select(requestModel(c), c.GetString(string(constant.ContextKeyUsingGroup))),
	} {
		if !hookjs.Loaded(key) || seen[key] {
			continue
		}
		seen[key] = true
		field, _ := hookjs.FieldFor(key)
		if field.Key == "" && !hookjs.Loaded(key) {
			// A runtime this build cannot create leaves the field unnamed; only
			// the empty fallback key may answer without one.
			for _, saved := range hookjs.SourceKeys() {
				if saved == key {
					field.Key = key
					break
				}
			}
		}
		if strings.HasPrefix(field.Binding, hookjs.BindingChannelPrefix) || field.Mode == hookjs.ModeUpstreamRequest || field.Mode == hookjs.ModeUpstreamError {
			continue
		}
		chain = append(chain, hookScope{scope: hookjs.Scope{Level: hookjs.ScopeGlobal, Key: key}, field: field})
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
		ctx, cancel := context.WithTimeout(context.Background(), hookCallTimeout)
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
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, nil
	}
	body, err := storage.Bytes()
	if err != nil || !jsonObject(body) {
		return nil, nil
	}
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
		synthetic := &hookjs.SyntheticRespond{Protocol: SyntheticProtocolOf(c), Body: result.Body, Stream: requestStreams(body)}
		return nil, synthetic, body
	case hookjs.RequestActionRewrite:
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

// hookCapabilities is what a scope's level may do to a request.
type hookCapabilities struct {
	modelRewrite bool
	respond      bool
	routing      bool
	headers      bool
}

func capabilitiesFor(item hookScope) hookCapabilities {
	if !item.user {
		return hookCapabilities{modelRewrite: true, respond: true, routing: true, headers: true}
	}
	setting := user_hook.Get()
	return hookCapabilities{
		modelRewrite: setting.AllowModelRewrite,
		respond:      setting.AllowRespond,
		routing:      setting.AllowRoutingHints,
	}
}

// applyHookRewrite applies what the scope may change and answers the body the
// next scope sees.
func applyHookRewrite(c *gin.Context, item hookScope, body []byte, result hookjs.RequestHookResult, capabilities hookCapabilities) []byte {
	body = applyModelRewrite(c, item, body, result.Model, capabilities)
	body = applyBodyRewrite(c, body, result.Body)
	applyHeaderRewrite(c, result.Headers, capabilities.headers)
	applyRoutingHints(c, item, result, capabilities)
	applyPolicyOverride(c, item, result.Policy)
	return body
}

// applyModelRewrite changes the request's model when the scope may, then
// re-checks the new name against the token, the group and the System One guard.
func applyModelRewrite(c *gin.Context, item hookScope, body []byte, modelName string, capabilities hookCapabilities) []byte {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return body
	}
	if !capabilities.modelRewrite {
		logUserHookError(c, "model rewrite is disabled for this script")
		return body
	}
	if modelName == requestModel(c) {
		return body
	}
	if reason := modelRewriteRejected(c, modelName); reason != "" {
		setHookRewriteRejection(c, reason)
		return body
	}
	rewritten, err := setModelMember(body, modelName)
	if err != nil {
		logUserHookError(c, "the request hook's model rewrite is ignored: "+err.Error())
		return body
	}
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	c.Set("original_model", modelName)
	c.Set(hookModelVerifiedKey, modelName)
	modelpath.Apply(c)
	// The body under KeyBodyStorage is also what a later reader opens, so the
	// model rewrite stores it here instead of only returning it.
	applyBodyRewrite(c, rewritten, nil)
	return rewritten
}

// hookRewriteMessageKey carries the message of a rejection a rewrite caused.
// The helper that applies the rewrite records it, and the hook that called
// the helper turns it into the request's answer.
const hookRewriteMessageKey = "gateway_hook_rewrite_rejection"

func setHookRewriteRejection(c *gin.Context, message string) {
	c.Set(hookRewriteMessageKey, message)
}

func hookRewriteMessageOf(c *gin.Context) (string, bool) {
	message, found := c.Get(hookRewriteMessageKey)
	text, isText := message.(string)
	return text, found && isText && text != ""
}

// modelRewriteRejected answers why a rewritten model may not be used, or an
// empty string. It applies the same rules the distributor applies to the
// original model.
func modelRewriteRejected(c *gin.Context, modelName string) string {
	if common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		limits, _ := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
		allowed, _ := limits.(map[string]bool)
		if !TokenModelLimitAllows(allowed, modelName) {
			return "the gateway's request hook selected a model this key may not use"
		}
	}
	group := c.GetString(string(constant.ContextKeyUsingGroup))
	if group == "" {
		group = c.GetString(string(constant.ContextKeyUserGroup))
	}
	if !slices.Contains(VirtualModels(c, currentGroups(c)), modelName) && !modelNameOfferedInGroup(group, modelName) {
		return "the gateway's request hook selected a model this group does not offer"
	}
	if common.IsSystemOneModel(modelName) && !relayconstant.IsSystemOnePath(c.Request.URL.Path) {
		return "the gateway's request hook selected a model this route does not serve"
	}
	return ""
}

// rewriteRejection answers the rejection a rewrite caused, when the model it
// chose is one the key may not use: the request stops instead of continuing
// with the model the script asked for.
func rewriteRejection(c *gin.Context) *hookRejection {
	reason, rejected := hookRewriteMessageOf(c)
	if !rejected {
		return nil
	}
	c.Set(hookRejectionKey, true)
	return &hookRejection{status: http.StatusForbidden, message: reason}
}

// applyRequestRewrite applies every rewrite of one administrator scope: the
// body, the model, the headers and the routing hints.
func applyRequestRewrite(c *gin.Context, original []byte, result hookjs.RequestHookResult) {
	item := hookScope{scope: hookjs.Scope{Level: hookjs.ScopeGlobal}}
	applyHookRewrite(c, item, original, result, capabilitiesFor(item))
}

// applyBodyRewrite stores replacement as the request body, or body when the
// scope sent none, and answers what it stored. A model rewrite has already
// stored its own body, so the caller passes the body it currently holds.
func applyBodyRewrite(c *gin.Context, body, replacement []byte) []byte {
	if len(replacement) > 0 {
		body = replacement
	}
	storage, err := common.CreateBodyStorage(body)
	if err != nil {
		return body
	}
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRawBodyStorage, storage)
	c.Set(common.KeyRequestBody, nil)
	if reader, readErr := storage.NewReader(); readErr == nil {
		c.Request.Body = reader
		c.Request.ContentLength = storage.Size()
		c.Request.GetBody = storage.NewReader
	}
	return body
}

// applyHeaderRewrite applies the headers a scope may change. A user script's
// request headers are ignored: they could rewrite the credentials the gateway
// authenticated with.
func applyHeaderRewrite(c *gin.Context, headers map[string][]string, allowed bool) {
	if len(headers) == 0 {
		return
	}
	if !allowed {
		logUserHookError(c, "request header rewrite is ignored for a user script")
		return
	}
	for name, values := range headers {
		c.Request.Header.Del(name)
		for _, value := range values {
			c.Request.Header.Add(name, value)
		}
	}
}

// applyRoutingHints narrows the channels the distributor may select.
func applyRoutingHints(c *gin.Context, item hookScope, result hookjs.RequestHookResult, capabilities hookCapabilities) {
	var ignored []string
	if result.PreferModel != "" && result.PreferModel != requestModel(c) {
		if item.user && !hookPrefersModel(c, result.PreferModel) {
			// A user's preferred model stays inside the key and its group whatever
			// the model rewrite setting says; an unlisted name is ignored.
			ignored = append(ignored, "prefer_model")
		} else {
			body, err := common.GetBodyStorage(c)
			if err == nil {
				if raw, readErr := body.Bytes(); readErr == nil {
					if rewritten, setErr := setModelMember(raw, result.PreferModel); setErr == nil {
						applyBodyRewrite(c, raw, rewritten)
						common.SetContextKey(c, constant.ContextKeyOriginalModel, result.PreferModel)
						c.Set("original_model", result.PreferModel)
						c.Set(hookModelVerifiedKey, result.PreferModel)
						modelpath.Apply(c)
					}
				}
			}
		}
	}
	if result.PreferGroup != "" && result.PreferGroup != common.GetContextKeyString(c, constant.ContextKeyUsingGroup) {
		if item.user && !hookPrefersGroup(c, result.PreferGroup) {
			ignored = append(ignored, "prefer_group")
		} else {
			dropAutoGroupState(c)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, result.PreferGroup)
		}
	}
	if len(result.ChannelTags) > 0 || len(result.ExcludeChannels) > 0 {
		if !capabilities.routing {
			ignored = append(ignored, "channel_tags", "exclude_channels")
		} else {
			applyChannelHints(c, result.ChannelTags, result.ExcludeChannels)
		}
	}
	if len(ignored) > 0 {
		setAdminInfo(c, hookjs.RoutingIgnoredAdminKey, map[string]any{"scope": item.scope.String(), "ignored": ignored})
	}
	if result.PreferModel != "" || result.PreferGroup != "" || len(result.ChannelTags) > 0 || len(result.ExcludeChannels) > 0 {
		setAdminInfo(c, hookjs.RoutingHintsAdminKey, map[string]any{
			"scope": item.scope.String(), "prefer_model": result.PreferModel, "prefer_group": result.PreferGroup,
			"channel_tags": result.ChannelTags, "exclude_channels": result.ExcludeChannels,
		})
	}
}

// applyChannelHints writes the tag and exclusion filters the distributor and
// the retry loop honour without naming a channel's credentials.
func applyChannelHints(c *gin.Context, tags []string, excluded []int) {
	constraints := channelConstraintsOf(c)
	if constraints == nil {
		return
	}
	if len(tags) > 0 {
		constraints.AddFilter(hostdto.ChannelFilter{Kind: hostdto.FilterChannelTags, ChannelTags: tags, MatchChannelTags: true})
	}
	if len(excluded) > 0 {
		constraints.AddFilter(hostdto.ChannelFilter{Kind: hostdto.FilterExcludedChannels, ExcludedChannelIDs: excluded})
	}
}

// applyPolicyOverride stores what a script chose. A user's choice only
// narrows the gateway's own limits, so the relay reads it beside them: a user
// may ask for the classifier, never skip it.
func applyPolicyOverride(c *gin.Context, item hookScope, policy *hookjs.PolicyOverride) {
	if policy == nil {
		return
	}
	current := hookPolicyOf(c)
	if policy.Safeguard == HookSafeguardSkip && item.user {
		logUserHookError(c, "a user script may not skip the safeguard classifier")
	}
	if policy.Safeguard != "" && !(item.user && policy.Safeguard == HookSafeguardSkip) {
		current.safeguard = policy.Safeguard
		c.Set(hookPolicySafeguardKey, policy.Safeguard)
	}
	if policy.MaxRetries != nil && (current.retries == nil || *policy.MaxRetries < *current.retries) {
		retries := *policy.MaxRetries
		current.retries = &retries
	}
	if policy.TimeoutMs != nil && (current.timeout == nil || *policy.TimeoutMs < *current.timeout) {
		timeout := *policy.TimeoutMs
		current.timeout = &timeout
	}
	c.Set(hookPolicyDataKey, current)
}

// HookPolicy is the request-scoped policy a request Hook set.
type HookPolicy struct {
	Safeguard  string `json:"safeguard,omitempty"`
	MaxRetries *int   `json:"max_retries,omitempty"`
	TimeoutMs  *int   `json:"timeout_ms,omitempty"`
}

// hookPolicyDataKey carries the whole policy a script answered for the relay.
const hookPolicyDataKey = "gateway_hook_policy"

// HookPolicyOf answers the policy a request Hook set on this request.
func HookPolicyOf(c *gin.Context) (HookPolicy, bool) {
	if c == nil {
		return HookPolicy{}, false
	}
	value, found := c.Get(hookPolicyDataKey)
	if !found {
		return HookPolicy{}, false
	}
	policy, ok := value.(hookPolicyAccumulator)
	return policy.toHookPolicy(), ok
}

type hookPolicyAccumulator struct {
	safeguard string
	retries   *int
	timeout   *int
}

func (acc hookPolicyAccumulator) toHookPolicy() HookPolicy {
	return HookPolicy{Safeguard: acc.safeguard, MaxRetries: acc.retries, TimeoutMs: acc.timeout}
}

func hookPolicyOf(c *gin.Context) hookPolicyAccumulator {
	if value, found := c.Get(hookPolicyDataKey); found {
		if policy, ok := value.(hookPolicyAccumulator); ok {
			return policy
		}
	}
	return hookPolicyAccumulator{}
}

// respondAllowedOnTransport reports whether a transport can write a 200 answer
// from the request Hook. The Responses WebSocket delivers its own frames, so
// the relay writes a synthetic answer there in the completion shape.
func respondAllowedOnTransport(c *gin.Context) bool {
	return !UpstreamHookIsWebSocket(c)
}

// hookPrefersModel reports whether a user's preferred model stays inside the
// models the token and its group allow.
func hookPrefersModel(c *gin.Context, modelName string) bool {
	if modelRewriteRejected(c, modelName) != "" {
		return false
	}
	return true
}

// hookPrefersGroup reports whether the token may switch to a group.
func hookPrefersGroup(c *gin.Context, group string) bool {
	if group == "" {
		return false
	}
	if current := c.GetString(string(constant.ContextKeyUsingGroup)); group == current {
		return true
	}
	return serviceUsableGroup(c.GetString(string(constant.ContextKeyUserGroup)), group)
}

// dropAutoGroupState clears the auto-group rotation a preferred group replaces,
// and merges the new group into the affinity key so the session follows it.
func dropAutoGroupState(c *gin.Context) {
	common.SetContextKey(c, constant.ContextKeyAutoGroup, "")
	c.Set(string(constant.ContextKeyAutoGroup), "")
	common.SetContextKey(c, constant.ContextKeyAutoGroupIndex, 0)
	common.SetContextKey(c, constant.ContextKeyAutoGroupRetryIndex, 0)
}

// hookResponseWriter buffers a complete answer so the response hooks can
// rewrite it before the client sees a byte of it. A streamed answer is passed
// straight through.
type hookResponseWriter struct {
	gin.ResponseWriter
	responseChain []hookScope
	model         string
	group         string
	facts         hookFacts
	overflow      bool
	streamed      bool
	buffer        bytes.Buffer
	status        int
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

// finish offers a complete buffered answer to the response chain and writes
// what the chain answered.
func (writer *hookResponseWriter) finish(ctx context.Context, c *gin.Context) {
	if writer.overflow || writer.streamed {
		return
	}
	status, body := writer.statusOrOK(), writer.buffer.Bytes()
	if len(body) > 0 && jsonObject(body) {
		outcome := applyResponseChain(ctx, c, writer.responseChain, writer.model, writer.group, writer.facts, status, body, writer.Header())
		if outcome.rejected != nil {
			writer.writeRejection(c, outcome.rejected)
			return
		}
		status, body = outcome.status, outcome.body
	}
	writer.Header().Set("Content-Length", jsonNumber(len(body)))
	writer.ResponseWriter.WriteHeader(status)
	if len(body) > 0 {
		_, _ = writer.ResponseWriter.Write(body)
	}
}

// responseOutcome is what the response chain answered.
type responseOutcome struct {
	status   int
	body     []byte
	rejected *hookRejection
}

// applyResponseChain offers the answer to each scope, the administrator's
// first. A rejection replaces the answer with the protocol's error body.
func applyResponseChain(ctx context.Context, c *gin.Context, chain []hookScope, modelName, group string, facts hookFacts, status int, body []byte, header http.Header) responseOutcome {
	for _, item := range chain {
		if item.scope.Key == "" {
			continue
		}
		input := hookjs.ResponseHookInput{
			Headers:    cloneResponseHeaders(header),
			Body:       body,
			StatusCode: status,
			Info:       facts.fill(hookjs.HookInfo{Model: modelName, Group: group}),
		}
		if item.user {
			input.ScopeLevel = hookjs.ScopeUser
		}
		result, called := hookjs.RunResponseScope(ctx, item.scope, input)
		if !called {
			continue
		}
		switch result.Action {
		case hookjs.ResponseActionReject:
			message := strings.TrimSpace(result.Message)
			if message == "" {
				message = "the gateway's response hook refused this answer"
			}
			setAdminInfo(c, hookjs.HookRejectAdminKey, map[string]any{"scope": item.scope.String(), "status": result.Status})
			return responseOutcome{rejected: &hookRejection{status: responseRejectStatus(result.Status), message: message}}
		case hookjs.ResponseActionRewrite:
			body = result.Body
			if item.user {
				header = applyResponseHeaders(header, result.Headers, true)
			} else {
				header = applyResponseHeaders(header, result.Headers, false)
			}
		}
	}
	return responseOutcome{status: status, body: body}
}

// applyResponseHeaders replaces a response's headers, keeping a user to the
// X-* names it may add.
func applyResponseHeaders(header http.Header, values map[string][]string, userOnly bool) http.Header {
	for name, entries := range values {
		if userOnly && !strings.HasPrefix(strings.ToLower(name), "x-hook-") {
			continue
		}
		header.Del(name)
		for _, value := range entries {
			header.Add(name, value)
		}
	}
	return header
}

// responseRejectStatus keeps a rejection inside 4xx.
func responseRejectStatus(status int) int {
	if status < 400 || status > 499 {
		return http.StatusUnprocessableEntity
	}
	return status
}

// writeRejection answers the client with the error body of its protocol.
func (writer *hookResponseWriter) writeRejection(c *gin.Context, rejection *hookRejection) {
	body := hookjs.SyntheticErrorBody(SyntheticProtocolOf(c), rejection.status, rejection.message)
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Content-Length", jsonNumber(len(body)))
	writer.ResponseWriter.WriteHeader(rejection.status)
	_, _ = writer.ResponseWriter.Write(body)
}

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
	budget := hookCallTimeout
	if item.user {
		budget = hookjs.UserCallBudget
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), budget)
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
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return facts, false
	}
	body, err := storage.Bytes()
	if err != nil {
		return facts, false
	}
	read := hookjs.BodyFactsFor(body)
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
