package claude

import (
	"testing"

	"github.com/186526/new-api/relay/channel/channeltest"
	"github.com/186526/new-api/relaykit/dto"
)

func TestRerankIsAnsweredWithARejection(t *testing.T) {
	converted, err := (&Adaptor{}).ConvertRerankRequest(nil, 0, dto.RerankRequest{Model: "claude-sonnet-4-5"})
	channeltest.AssertUnsupportedEndpoint(t, converted, err)
}
