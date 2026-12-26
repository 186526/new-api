//go:build hookjs_wasi

package hookjs

import (
	"fmt"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// TypeScript is erased once when a runtime is published, never on a request.
// No module resolver or filesystem loader is installed in the guest.
func transformSource(source string) (string, error) {
	result := api.Transform(source, api.TransformOptions{
		Sourcefile: "hook.ts", Loader: api.LoaderTS, Target: api.ES2020,
		Charset: api.CharsetASCII, LegalComments: api.LegalCommentsNone,
		TreeShaking: api.TreeShakingFalse,
	})
	if len(result.Errors) != 0 {
		problem := result.Errors[0]
		if loc := problem.Location; loc != nil {
			return "", fmt.Errorf("hook.ts:%d:%d: %s", loc.Line, loc.Column+1, problem.Text)
		}
		return "", fmt.Errorf("hook.ts: %s", problem.Text)
	}
	return strings.TrimSpace(string(result.Code)), nil
}
