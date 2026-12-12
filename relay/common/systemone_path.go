package common

import (
	"strings"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"
)

// SystemOneUpstreamRequestPath answers the path to forward a System One request
// to. A request that arrived under the contract prefix, the console playground
// namespace included, is sent under the path the upstream serves, with its query
// string kept; the legacy alias and every other path are returned unchanged.
func SystemOneUpstreamRequestPath(requestURLPath string) string {
	path := relayconstant.PlaygroundAPIPath(requestURLPath)
	if !strings.HasPrefix(path, relayconstant.SystemOneContractPathPrefix) {
		return path
	}
	if index := strings.IndexByte(path, '?'); index >= 0 {
		return relayconstant.SystemOneUpstreamPath + path[index:]
	}
	return relayconstant.SystemOneUpstreamPath
}
