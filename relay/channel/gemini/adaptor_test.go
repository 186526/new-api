package gemini

import (
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestDubiasUpstreamModelPath(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://fixture.invalid"}}
	for _, name := range []string{"a b", "a?b", "a#b", "a/../b", "a%252fb", "a//b", "a\\b"} {
		info.UpstreamModelName = name
		_, err := new(Adaptor).GetRequestURL(info)
		require.Error(t, err, name)
	}
	for _, name := range []string{"qwen3:32b", "google/gemini-2.5-pro:free"} {
		info.UpstreamModelName = name
		path, err := new(Adaptor).GetRequestURL(info)
		require.NoError(t, err)
		require.Contains(t, path, "/models/"+name+":generateContent")
	}
}
