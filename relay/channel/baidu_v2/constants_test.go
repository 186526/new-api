package baidu_v2

import (
	"testing"

	"github.com/QuantumNous/new-api/relay/channel/volcengine"
	"github.com/stretchr/testify/assert"
)

// The channel name decides the model owner reported by /v1/models and the
// channel-owner resolution in controller/model.go. Baidu Qianfan V2 shares no
// upstream with VolcEngine, so reusing its name made the two channels
// indistinguishable wherever the name is the only identity.
func TestChannelNameIsBaiduV2AndNotVolcengine(t *testing.T) {
	assert.Equal(t, "baidu_v2", (&Adaptor{}).GetChannelName())
	assert.NotEqual(t, volcengine.ChannelName, ChannelName,
		"Baidu Qianfan V2 must not report VolcEngine as its owner")
}
