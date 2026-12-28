package advancedcustom

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/186526/new-api/pluginkit"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
)

// PreviewProvider runs only the local JSON hooks. No channel, binding or upstream credentials are loaded.
func PreviewProvider(ctx context.Context, plugin *pluginkit.LoadedPlugin, config, body json.RawMessage) (json.RawMessage, bool) {
	var input struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if json.Unmarshal(body, &input) != nil || strings.TrimSpace(input.Model) == "" {
		return nil, false
	}
	configured := plugin.Meta.ChannelRelayConfig(config, nil)
	for _, route := range plugin.Meta.ChannelRelayRoutes(nil) {
		path := strings.TrimSpace(route.IncomingPath)
		if path == dto.AdvancedCustomBalancePath || path == dto.AdvancedCustomModelListPath || !route.AcceptsModel(input.Model) {
			continue
		}
		selected, ok := configured.MatchPathForModel(path, input.Model)
		if !ok {
			continue
		}
		_, convert := pluginkit.SplitProviderConverter(route.Converter)
		attempt := providerAttempt{
			plugin: plugin, convert: convert, path: selected.UpstreamPath,
			hook: pluginkit.HookContext{Config: config, Path: path},
		}
		info := relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: input.Model},
			OriginModelName: input.Model, IsStream: input.Stream,
		}
		return attempt.convertBody(ctx, &info, body)
	}
	return nil, false
}
