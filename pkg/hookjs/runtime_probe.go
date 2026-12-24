package hookjs

// Bundled reports whether this build carries the embedded QuickJS payload. The
// tagged build sets the same variable in runtime_wasi.go.
var bundled bool

// Bundled answers whether this build can run a Hook script itself.
func Bundled() bool {
	return bundled
}
