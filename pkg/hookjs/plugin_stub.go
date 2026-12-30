//go:build !hookjs_wasi

package hookjs

import (
	"context"
	"encoding/json"
	"time"
)

func NewPlugin(context.Context, string, time.Duration, int) (*Plugin, error) {
	return nil, ErrRuntimeNotBundled
}
func (*Plugin) Execute(context.Context, string, []string, json.RawMessage, pluginHost) (json.RawMessage, error) {
	return nil, ErrRuntimeNotBundled
}
