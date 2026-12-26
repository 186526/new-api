package gemini

import (
	"strings"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relay/channel"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/service/websearch/abstract"
	"github.com/gin-gonic/gin"
)

var _ channel.WebSearchAdaptor = (*Adaptor)(nil)

func (*Adaptor) SearchProviderMeta() abstract.ProviderCapabilities {
	return abstract.ChannelWebSearchCapabilities(constant.ChannelTypeGemini)
}

func (adaptor *Adaptor) PrepareWebSearch(ctx *gin.Context, info *relaycommon.RelayInfo, contract abstract.Contract) (channel.WebSearchUpstream, error) {
	prepared, err := channel.PrepareHostedWebSearch(ctx, info, contract, adaptor, nil)
	if err == nil && (!strings.HasPrefix(prepared.Model, "gemini-") || strings.Contains(prepared.Model, "embedding")) {
		return channel.WebSearchUpstream{}, abstract.ErrUnsupportedChannel
	}
	return prepared, err
}
