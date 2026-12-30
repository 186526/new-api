//go:build hookjs_wasi

package hookjs

import (
	"context"
	_ "embed"
	"encoding/json"

	"github.com/tetratelabs/wazero/api"
)

//go:embed rules.js
var ruleProgram string

type utilityKey struct{}
type utilityCallScope struct {
	utilities hostUtility
	calls     int
	actions   int
	request   bool
	dispatch  bool
}

func callUtility(ctx context.Context, module api.Module, pointer, size, output, capacity uint32) int32 {
	if call, ok := ctx.Value(utilityKey{}).(*pluginInvocation); ok {
		return call.exchange(module, pointer, size, output, capacity)
	}
	scope, ok := ctx.Value(utilityKey{}).(*utilityCallScope)
	if !ok || size > 2*utilityInputLimit+256 || scope.calls >= utilityUDPLimit {
		return -1
	}
	scope.calls++
	data, ok := module.Memory().Read(pointer, size)
	if !ok {
		return -1
	}
	var args []string
	if json.Unmarshal(data, &args) != nil || len(args) != 3 {
		return -1
	}
	if ctx.Value(previewKey{}) == true && (args[0] == "kv_set" || args[0] == "kv_delete") {
		return -1
	}
	if args[0] == "tool" || args[0] == "kv_set" || args[0] == "kv_delete" {
		limit, _ := ctx.Value(actionLimitKey{}).(int)
		scope.actions++
		if scope.actions > 32 || limit > 0 && scope.actions > limit {
			return -1
		}
	}
	var value string
	if args[0] == "view" && scope.dispatch {
		view, _ := ctx.Value(lazyViewKey{}).(*lazyView)
		value, ok = view.read()
	} else if args[0] == "tool" && scope.request {
		value, ok = invokeTool(ctx, args[1], args[2])
	} else {
		value, ok = scope.utilities.call(args[0], args[1], args[2])
	}
	if !ok || len(value) > int(capacity) || !module.Memory().WriteString(output, value) {
		return -1
	}
	return int32(len(value))
}
