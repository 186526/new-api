//go:build hookjs_wasi

package hookjs

import "context"

// bundledRuntime verifies the embedded payload at the package boundary. The
// wazero implementation keeps its wasm imports behind the same build tag so
// the default build does not require the module.
func bundledRuntime(ctx context.Context) (*runtimeBundle, error) {
	return bundledWASIRuntime(ctx)
}
