package constant

import "strings"

// IsSystemOnePath reports whether a request path belongs to the System One
// contract, the legacy alias and the console playground namespace included.
func IsSystemOnePath(path string) bool {
	path = PlaygroundAPIPath(path)
	return strings.HasPrefix(path, SystemOneContractPathPrefix) || strings.HasPrefix(path, SystemOneUpstreamPath)
}
