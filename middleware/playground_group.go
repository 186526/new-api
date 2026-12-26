package middleware

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	requestdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// playgroundGroupHeader names the group a console playground request wants to
// relay under. The header and the group query parameter are read for every
// playground path; the JSON body's group field is read only for chat
// completions, so a tools or System One body reaches its handler unmodified.
const playgroundGroupHeader = "X-Playground-Group"

// A console pin must satisfy the same group and model check as a random
// channel. A comparison must never silently retry on a different channel.
func selectPlaygroundChannel(c *gin.Context, modelName string) bool {
	raw := c.GetHeader("X-Playground-Channel")
	if raw == "" {
		return true
	}
	if c.GetInt("role") < common.RoleAdminUser || c.GetBool("use_access_token") {
		return false
	}
	id, err := strconv.Atoi(raw)
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if err != nil || id < 1 || !model.IsChannelEnabledForGroupModel(group, modelName, id) {
		return false
	}
	service.GetChannelConstraints(c).AddPin(requestdto.ChannelPin{ChannelId: id, Source: requestdto.PinSourceToken, Rank: requestdto.PinRankToken, RetryMode: requestdto.PinRetrySingleAttempt})
	return true
}

// PlaygroundGroup resolves the group a console playground request names and
// reports whether the caller may relay under it. The session and the body are
// left alone; only the group the request selects is written to the context,
// which is what channel selection and billing read.
//
// It answers the HTTP status to refuse with when the group is not the caller's
// own and not one of the caller's usable groups.
func PlaygroundGroup(c *gin.Context) (int, bool) {
	path := relayconstant.PlaygroundAPIPath(c.Request.URL.Path)
	group := strings.TrimSpace(c.GetHeader(playgroundGroupHeader))
	if group == "" {
		group = strings.TrimSpace(c.Query("group"))
	}
	if group == "" && path == "/v1/chat/completions" {
		request := &dto.PlayGroundRequest{}
		if err := common.UnmarshalBodyReusable(c, request); err != nil {
			return http.StatusBadRequest, false
		}
		group = strings.TrimSpace(request.Group)
	}

	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	if group == "" {
		group = userGroup
	}
	if group == "" {
		return http.StatusForbidden, false
	}
	if group != userGroup && !service.GroupInUserUsableGroups(userGroup, group) {
		return http.StatusForbidden, false
	}
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	common.SetContextKey(c, constant.ContextKeyTokenGroup, group)
	return 0, true
}

// ResolvePlaygroundGroup answers the console playground group in the OpenAI
// error family, for a route that authenticates with a dashboard session and
// therefore has no token group of its own. It passes every other path through,
// so the relay groups can keep it in front of channel selection.
func ResolvePlaygroundGroup(c *gin.Context) (int, bool) {
	if !relayconstant.IsPlaygroundPath(c.Request.URL.Path) {
		return 0, true
	}
	return PlaygroundGroup(c)
}

// PlaygroundGroupMiddleware resolves the playground group for a route that has
// no distributor of its own, such as the System One model list. A refusal goes
// through abortWithOpenAiMessage, which writes the error family the route has
// set, so the System One sub-group still answers in its own family.
func PlaygroundGroupMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if status, resolved := ResolvePlaygroundGroup(c); !resolved {
			abortWithOpenAiMessage(c, status, i18n.T(c, i18n.MsgDistributorGroupAccessDenied))
			c.Abort()
			return
		}
		c.Next()
	}
}
