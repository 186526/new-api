package middleware

import (
	"bytes"
	"net/http"
	"slices"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	hostdto "github.com/186526/new-api/dto"
	"github.com/186526/new-api/pkg/hookjs"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relay/modelpath"
	"github.com/186526/new-api/relaykit/ir"
	"github.com/186526/new-api/setting/user_hook"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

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
	original := body
	if len(result.Body) > 0 {
		body = result.Body
		// A replacement must never bypass model permissions, including when the
		// caller omits the model or supplies it in both result fields.
		previous, next := gjson.GetBytes(original, "model"), gjson.GetBytes(body, "model")
		if previous.Raw != next.Raw {
			if result.Model == "" && next.Type == gjson.String {
				result.Model = next.String()
			}
			var err error
			if previous.Exists() {
				body, err = sjson.SetRawBytes(body, "model", []byte(previous.Raw))
			} else {
				body, err = sjson.DeleteBytes(body, "model")
			}
			if err != nil {
				setHookRewriteRejection(c, "cannot apply changes to the request")
				return original
			}
		}
	}
	preferred := recordRoutingHints(c, item, result, capabilities)
	if preferred != "" {
		result.Model = preferred
	}
	body = applyModelRewrite(c, item, body, result.Model, capabilities)
	if !bytes.Equal(original, body) {
		applyBodyRewrite(c, body)
	}
	applyHeaderRewrite(c, result.Headers, capabilities.headers)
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
	rewritten, err := rewriteModelPayload(c, body, modelName)
	if err != nil {
		logUserHookError(c, "the request hook's model rewrite is ignored: "+err.Error())
		return body
	}
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	c.Set("original_model", modelName)
	c.Set(hookModelVerifiedKey, modelName)
	modelpath.Apply(c)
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
	if hookRoute(c).Family == ir.Decision {
		if !DecisionModelAllowed(c, modelName) {
			return "the gateway's request hook selected an unauthorized decision model"
		}
		return ""
	}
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

// The transport commits its own envelope once after all scopes have run.
func applyBodyRewrite(c *gin.Context, body []byte) {
	if transportOf(c) != nil {
		return
	}
	storage, err := common.CreateBodyStorage(body)
	if err != nil || installHookBody(c, storage) != nil {
		setHookRewriteRejection(c, "cannot store the rewritten request")
	}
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

// recordRoutingHints selects the group before checking the requested model.
func recordRoutingHints(c *gin.Context, item hookScope, result hookjs.RequestHookResult, capabilities hookCapabilities) string {
	var ignored []string
	preferred := strings.TrimSpace(result.PreferModel)
	if result.PreferGroup != "" && result.PreferGroup != common.GetContextKeyString(c, constant.ContextKeyUsingGroup) {
		if !capabilities.routing || !hookPrefersGroup(c, result.PreferGroup) {
			ignored = append(ignored, "prefer_group")
		} else {
			dropAutoGroupState(c)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, result.PreferGroup)
		}
	}
	if preferred != "" && (!capabilities.modelRewrite || (item.user && !hookPrefersModel(c, preferred))) {
		ignored = append(ignored, "prefer_model")
		preferred = ""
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
	return preferred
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
	return c.Request.Method != http.MethodGet && !UpstreamHookIsWebSocket(c)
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
