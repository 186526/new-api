package pluginworker

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/pluginkit"
)

var embeddedWorkers = newPool()
var uploadedWorkers = newPool()

// Register installs a compiler selector. A loaded version keeps its engine
// until it is replaced, so a failed invocation is never replayed elsewhere.
func Register() {
	pluginkit.SetSandboxCompiler(compile)
}

func compile(source string, timeout time.Duration, builtin bool) (pluginkit.Sandbox, error) {
	switch hookjs.PluginEngine() {
	case "moejs":
		return nil, nil
	case "quickjs_worker":
		if !hookjs.Bundled() {
			return nil, hookjs.ErrRuntimeNotBundled
		}
	default:
		return nil, errors.New("invalid plugin executor")
	}
	if len(source) > maxSource {
		return nil, errors.New("plugin source exceeds 8 MiB")
	}
	workers := uploadedWorkers
	if builtin {
		workers = embeddedWorkers
	}
	return &sandbox{pool: workers, source: source, digest: fmt.Sprintf("%x", sha256.Sum256([]byte(source))), timeout: timeout}, nil
}

func Close() {
	embeddedWorkers.close()
	uploadedWorkers.close()
}
