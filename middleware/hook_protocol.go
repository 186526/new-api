package middleware

import (
	"strings"

	hostdto "github.com/186526/new-api/dto"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/hookjs"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/service"

	"github.com/gin-gonic/gin"
)

// SyntheticProtocolOf answers the protocol a route answers in, so a request
// Hook that answers the client itself writes the shape its client reads.
func SyntheticProtocolOf(c *gin.Context) hookjs.SyntheticProtocol {
	if c == nil {
		return hookjs.SyntheticOpenAIChat
	}
	path := c.Request.URL.Path
	if UpstreamHookIsWebSocket(c) {
		return hookjs.SyntheticOpenAIResponses
	}
	switch {
	case relayconstant.PlaygroundAPIPath(path) == "/v1/decisions":
		return hookjs.SyntheticOpenAIDecisions
	case relayconstant.PlaygroundAPIPath(path) == "/v1beta/decisions":
		return hookjs.SyntheticGeminiDecisions
	case relayconstant.IsSystemOnePath(path):
		return hookjs.SyntheticSystemOne
	case strings.HasPrefix(path, "/v1beta/") || strings.HasPrefix(path, "/v1/models/"):
		return hookjs.SyntheticGemini
	case strings.Contains(path, "/messages"):
		return hookjs.SyntheticClaude
	case strings.Contains(path, "/responses"):
		return hookjs.SyntheticOpenAIResponses
	default:
		return hookjs.SyntheticOpenAIChat
	}
}

// UpstreamHookIsWebSocket reports whether the request is the Responses
// WebSocket, whose frames the relay writes itself. The upgrade header names the
// socket only while the handshake runs; each frame arrives as a plain POST with
// the marker MarkResponsesWSFrame sets, so the marker decides once it is there.
func UpstreamHookIsWebSocket(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if IsResponsesWSFrame(c) {
		return true
	}
	path := c.Request.URL.Path
	return (path == "/v1/responses" || path == "/responses") && strings.EqualFold(c.Request.Header.Get("Upgrade"), "websocket")
}

// modelNameOfferedInGroup reports whether the group's channels serve the model.
func modelNameOfferedInGroup(group, modelName string) bool {
	if group == "" {
		return true
	}
	// A model an administrator configured for this group counts even while no
	// channel serves it, so a rewritten request reaches the distributor's own
	// "no channel" answer instead of being refused here.
	if configured, err := model.IsModelConfiguredForGroups([]string{group}, modelName); err == nil && configured {
		return true
	}
	for _, enabled := range model.GetGroupEnabledModels(group) {
		if enabled == modelName {
			return true
		}
	}
	return false
}

// serviceUsableGroup reports whether the user's group may switch to group.
func serviceUsableGroup(userGroup, group string) bool {
	if userGroup == "" || group == "" || group == "auto" {
		return true
	}
	_, ok := service.GetUserUsableGroups(userGroup)[group]
	return ok
}

// channelConstraintsOf answers the request's channel constraints, so a Hook can
// narrow them. A missing value means the caller never selects a channel here.
func channelConstraintsOf(c *gin.Context) *hostdto.ChannelConstraints {
	if c == nil {
		return nil
	}
	return service.GetChannelConstraints(c)
}
