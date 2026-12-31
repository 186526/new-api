package controller

import (
	"errors"
	"fmt"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"

	"github.com/gin-gonic/gin"
)

// Playground relays a console playground chat completion on the dashboard
// session.
func Playground(c *gin.Context) {
	PlaygroundRelay(c, types.RelayFormatOpenAI)
}

// PlaygroundRelay relays a console playground request in the given relay format.
// The session names the group it relays under, which the middleware has already
// resolved and validated, so the request runs as a temporary token of that group
// and bills the signed-in user.
func PlaygroundRelay(c *gin.Context, relayFormat types.RelayFormat) {
	var newAPIError *types.NewAPIError

	defer func() {
		if newAPIError != nil {
			writePlaygroundError(c, newAPIError)
		}
	}()

	newAPIError = setupPlaygroundContext(c)
	if newAPIError != nil {
		return
	}
	service.CaptureSessionUsage(c)
	Relay(c, relayFormat)
}

// PlaygroundSystemOneModels answers the System One model list for a console
// playground caller. The session has no token of its own, so the listing runs
// under the same temporary token the relay would use.
func PlaygroundSystemOneModels(c *gin.Context) {
	if newAPIError := setupPlaygroundContext(c); newAPIError != nil {
		writePlaygroundError(c, newAPIError)
		return
	}
	ListSystemOneModels(c)
}

// setupPlaygroundContext turns the signed-in user and the group the request
// selected into the context a relay expects: the user cache, then a temporary
// token of that group. The token is never persisted, so it grants nothing
// beyond this request.
func setupPlaygroundContext(c *gin.Context) *types.NewAPIError {
	if c.GetBool("use_access_token") {
		return types.NewError(errors.New(i18n.T(c, i18n.MsgRelayAccessTokenUnsupported)), types.ErrorCodeAccessDenied, types.ErrOptionWithSkipRetry())
	}

	userId := c.GetInt("id")
	userCache, err := model.GetUserCache(userId)
	if err != nil {
		return types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	userCache.WriteContext(c)

	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if group == "" {
		group = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	tempToken := &model.Token{
		UserId: userId,
		Name:   fmt.Sprintf("playground-%s", group),
		Group:  group,
	}
	if err := middleware.SetupContextForToken(c, tempToken); err != nil {
		return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	// The relay reads the group from the context, and SetupContextForToken writes
	// the token's own group there; set the resolved group again so a request that
	// named one keeps it.
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	return nil
}

// writePlaygroundError answers a failed console playground request before the
// relay starts. A System One request answers in its own document family; every
// other one answers in the OpenAI family the console reads.
func writePlaygroundError(c *gin.Context, newAPIError *types.NewAPIError) {
	if common.ErrorShapeOf(c) == common.ErrorShapeGemini {
		common.WriteGeminiError(c, newAPIError.StatusCode, newAPIError.Error())
		return
	}
	if common.AnswersInTypeSafeShape(c) {
		common.WriteTypeSafeError(c, newAPIError.StatusCode, newAPIError.Error())
		return
	}
	c.JSON(newAPIError.StatusCode, gin.H{
		"error": newAPIError.ToOpenAIError(common.UpstreamAddresses(c)...),
	})
}

func RegisterPlaygroundText(relay *gin.RouterGroup) {
	relay.POST("/chat/completions", Playground)
	relay.POST("/responses", func(c *gin.Context) { PlaygroundRelay(c, types.RelayFormatOpenAIResponses) })
	relay.POST("/messages", func(c *gin.Context) { PlaygroundRelay(c, types.RelayFormatClaude) })
	relay.POST("/v1beta/models/*path", func(c *gin.Context) {
		path := c.Request.URL.Path
		if !strings.HasSuffix(path, ":generateContent") && !strings.HasSuffix(path, ":streamGenerateContent") {
			c.AbortWithStatus(404)
			return
		}
		PlaygroundRelay(c, types.RelayFormatGemini)
	})

}
