package openai

import (
	"bytes"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/service/upstreamobject"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type responseIdentity struct {
	channelID int
	id        string
}

func storedStreamIdentity(ctx *gin.Context, info *relaycommon.RelayInfo) responseIdentity {
	switch info.GetChannelType() {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure:
	default:
		return responseIdentity{}
	}
	if request, ok := info.Request.(*dto.OpenAIResponsesRequest); ok && request != nil && bytes.Equal(bytes.TrimSpace(request.Store), []byte("false")) {
		return responseIdentity{}
	}
	channelID := info.GetChannelID()
	if channelID <= 0 {
		channelID = common.GetContextKeyInt(ctx, constant.ContextKeyChannelId)
	}
	return responseIdentity{channelID: channelID}
}

func (identity *responseIdentity) rewrite(data string, event dto.ResponsesStreamResponse) string {
	if identity.channelID <= 0 {
		return data
	}
	if event.Response != nil && event.Response.Store != nil && !*event.Response.Store && identity.id == "" {
		identity.channelID = 0
		return data
	}
	reference := gjson.Get(data, "response_id")
	if identity.id == "" {
		raw := reference.Str
		if event.Response != nil && event.Response.ID != "" {
			raw = event.Response.ID
		}
		if raw == "" {
			return data
		}
		identity.id = upstreamobject.WrapID("response", raw, identity.channelID)
		upstreamobject.Remember("response", raw, identity.channelID)
	}
	if event.Response != nil {
		if updated, err := sjson.Set(data, "response.id", identity.id); err == nil {
			data = updated
		}
	}
	if reference.Type == gjson.String {
		if updated, err := sjson.Set(data, "response_id", identity.id); err == nil {
			data = updated
		}
	}
	return data
}
