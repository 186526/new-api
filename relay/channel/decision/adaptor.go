// Package decision registers the two dedicated decision channels. Their wire
// transport and schemas are shared with other decision-capable channels.
package decision

import (
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relay/channel/openai"
)

type Adaptor struct {
	openai.Adaptor
	Compatible bool
}

func (a *Adaptor) GetChannelName() string {
	if a.Compatible {
		return constant.GetChannelTypeName(constant.ChannelTypeSystemOneCompatible)
	}
	return constant.GetChannelTypeName(constant.ChannelTypeTypeSafe)
}
func (a *Adaptor) GetModelList() []string {
	if a.Compatible {
		return nil
	}
	return []string{"jev-latest"}
}
