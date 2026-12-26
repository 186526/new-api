package constant

import "strings"

// PlaygroundPathPrefix is the namespace the console playground relays under. It
// authenticates with the dashboard session instead of an API token.
const PlaygroundPathPrefix = "/pg"

// IsPlaygroundPath reports whether a path belongs to the console playground
// namespace.
func IsPlaygroundPath(path string) bool {
	return strings.HasPrefix(path, PlaygroundPathPrefix+"/") || path == PlaygroundPathPrefix
}

// PlaygroundAPIPath maps a console playground path onto the API path it relays
// and returns every other path unchanged.
//
// A playground path names the API namespace it belongs to, so the mapping only
// adds the default /v1 namespace to a bare path:
//
//	/pg/chat/completions        -> /v1/chat/completions
//	/pg/tools/search            -> /v1/tools/search
//	/pg/moonshot.service/v1/search -> /moonshot.service/v1/search
//	/pg/systemone/v1/models     -> /systemone/v1/models
//
// The query string, when present, is carried through unchanged.
func PlaygroundAPIPath(path string) string {
	rest, found := strings.CutPrefix(path, PlaygroundPathPrefix)
	if !found {
		return path
	}
	if rest == "" || rest == "/" {
		return "/"
	}
	if rest[0] != '/' {
		// A path that merely starts with the same letters is not a playground
		// path, so it routes exactly as it did before.
		return path
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
	switch first {
	case "v1", "v1beta", "moonshot.service", "systemone":
		return rest
	}
	return "/v1" + rest
}
