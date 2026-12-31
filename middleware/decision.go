package middleware

import (
	"net/http"
	"slices"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting/decision_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func DecisionNames(c *gin.Context, groups, names []string) []string {
	available := map[string]bool{}
	for _, group := range groups {
		routes, err := model.EnabledChannelRouteAbilities(group, names, common.MemoryCacheEnabled)
		if err != nil {
			continue
		}
		for _, route := range routes {
			target, ok := common.ResolveDecisionTarget(route.Channel.Type, route.Model, route.Channel.GetSetting().Decision)
			if !ok {
				available[route.Model+"\x00disabled"] = true
			}
			if ok {
				available[route.Model] = true
				available[route.Model+"\x00"+target.Provider] = true
			}
		}
	}
	visible := []string{}
	policy := decision_setting.Get()
	for _, name := range names {
		if tokenAllows(c, name) && ((available[name] || common.IsSystemOneModel(name) && !available[name+"\x00disabled"]) && (policy.Enabled || common.IsSystemOneModel(name))) {
			visible = append(visible, name)
		}
	}
	if policy.Enabled {
		for name, alias := range policy.Aliases {
			if !tokenAllows(c, name) || slices.Contains(names, name) {
				continue
			}
			for _, member := range alias.Members {
				if tokenAllows(c, member.Model) && available[member.Model] && (member.Provider == "" || available[member.Model+"\x00"+member.Provider]) {
					visible = append(visible, name)
					break
				}
			}
		}
	}
	slices.Sort(visible)
	return visible
}
func DecisionModelAllowed(c *gin.Context, name string) bool {
	if !tokenAllows(c, name) {
		return false
	}
	groups := currentGroups(c)
	return slices.Contains(DecisionNames(c, groups, service.GetGroupsEnabledModels(groups)), name)
}
func DecisionBackendAllowed(c *gin.Context, alias, name, provider string, channelID int) bool {
	if !tokenAllows(c, alias) || !tokenAllows(c, name) {
		return false
	}
	if alias != name {
		allowed := slices.ContainsFunc(decision_setting.Get().Aliases[alias].Members, func(m decision_setting.Member) bool {
			return m.Model == name && (m.Provider == "" || m.Provider == provider)
		})
		if !allowed {
			return false
		}
	}
	ch, err := model.CacheGetChannel(channelID)
	if err != nil || ch == nil || ch.Status != common.ChannelStatusEnabled {
		return false
	}
	target, ok := common.ResolveDecisionTarget(ch.Type, name, ch.GetSetting().Decision)
	return ok && target.Provider == provider && slices.ContainsFunc(currentGroups(c), func(group string) bool { return model.IsChannelEnabledForGroupModel(group, name, channelID) })
}
func DecisionEntry(protocol string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !decision_setting.Get().Enabled && protocol != decision.SystemOne {
			abortWithOpenAiMessage(c, 404, http.StatusText(404))
			return
		}
		if declaredContentLength(c) > requestBodyCeiling(true) {
			decisionBodyError(c, common.ErrRequestBodyTooLarge)
			return
		}
		if !common.IsMultipartFormContentType(c.GetHeader("Content-Type")) && c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, requestBodyCeiling(true))
		} else if protocol != decision.SystemOne {
			abortWithOpenAiMessage(c, 415, http.StatusText(415))
			return
		}
		var name string
		if common.IsMultipartFormContentType(c.GetHeader("Content-Type")) {
			request, problems, err := common.ReadSystemOneMultipart(c)
			if err != nil {
				decisionBodyError(c, err)
				return
			}
			if len(problems) > 0 {
				common.WriteTypeSafeValidationError(c, 422, problems)
				c.Abort()
				return
			}
			name = request.Model
		} else {
			storage, err := common.GetBodyStorage(c)
			if err != nil {
				decisionBodyError(c, err)
				return
			}
			raw, err := storage.Bytes()
			if err != nil {
				decisionBodyError(c, err)
				return
			}
			name = gjson.GetBytes(raw, "model").String()
		}
		c.Set("decision_entry", true)
		if name != "" && !tokenAllows(c, name) {
			abortWithOpenAiMessage(c, 403, http.StatusText(403))
			return
		}
		if protocol == decision.SystemOne && name != "" && !common.KnownDecision(name) && !DecisionModelAllowed(c, name) {
			abortWithOpenAiMessage(c, 400, "model is not served by the System One endpoint")
			return
		}
		if !decision_setting.Get().Enabled && !common.IsSystemOneModel(name) {
			abortWithOpenAiMessage(c, 400, http.StatusText(400))
			return
		}
		c.Set("decision_input_model", name)
		c.Set("relay_mode", int(relayconstant.RelayModeSystemOne))
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		service.CaptureGatewayBudget(c)
		c.Next()
	}
}
func decisionBodyError(c *gin.Context, err error) {
	if common.IsRequestBodyTooLargeError(err) {
		abortWithOpenAiMessage(c, 413, systemOneBodyTooLargeMessage())
		return
	}
	abortWithOpenAiMessage(c, 400, http.StatusText(400))
}
func DecisionTokenAllows(c *gin.Context, name string) bool { return tokenAllows(c, name) }
