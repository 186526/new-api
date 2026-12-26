package perplexity

import (
	"testing"

	"github.com/186526/new-api/relay/channel/channeltest"
	"github.com/186526/new-api/relaykit/dto"
)

func TestRerankIsAnsweredWithARejection(t *testing.T) {
	converted, err := (&Adaptor{}).ConvertRerankRequest(nil, 0, dto.RerankRequest{Model: "sonar-pro"})
	channeltest.AssertUnsupportedEndpoint(t, converted, err)
}
