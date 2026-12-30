package pluginworker

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/186526/new-api/pluginkit"
)

// Validate all hooks during one module initialization. A loaded plugin's
// declarative exports are immutable. Request results never enter this cache.
type manifest struct {
	Exports      json.RawMessage
	Callable     [][]string
	Meta         json.RawMessage
	ConfigSchema json.RawMessage
	Samples      json.RawMessage
	Protocols    json.RawMessage
	Native       json.RawMessage
}

func (m manifest) export(name string) json.RawMessage {
	switch name {
	case "meta":
		return m.Meta
	case "configSchema":
		return m.ConfigSchema
	case "samples":
		return m.Samples
	case "protocols":
		return m.Protocols
	case "native":
		return m.Native
	}
	return nil
}

func (plugin *sandbox) Execute(ctx context.Context, call pluginkit.SandboxCall, host pluginkit.SandboxHost) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch call.Operation {
	case "exports":
		call.Operation = "inspect"
		raw, err := plugin.invoke(ctx, call, host)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &plugin.manifest); err != nil {
			return nil, err
		}
		return plugin.manifest.Exports, nil
	case "export":
		if raw := plugin.manifest.export(call.Path[0]); len(raw) > 0 {
			return raw, nil
		}
	case "callable":
		if len(call.Path) <= 3 {
			for _, path := range plugin.manifest.Callable {
				if slices.Equal(path, call.Path) {
					return json.RawMessage("true"), nil
				}
			}
			return json.RawMessage("false"), nil
		}
	}
	return plugin.invoke(ctx, call, host)
}
