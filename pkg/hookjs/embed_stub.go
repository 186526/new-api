//go:build !hookjs_wasi

package hookjs

import "context"

// bundledRuntime keeps the default build free of the QuickJS payload. Build
// with the hookjs_wasi tag only after quickjs.wasm is present beside this file.
func bundledRuntime(context.Context) (*runtimeBundle, error) {
	return nil, ErrRuntimeNotBundled
}

// bundledRuntimeAt keeps the untagged build free of the payload at every scope.
func bundledRuntimeAt(context.Context, ScopeLevel) (*runtimeBundle, error) {
	return nil, ErrRuntimeNotBundled
}
