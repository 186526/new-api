package pluginkit

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/MoeForge/moejs"
)

// Only this host-owned module runs in the gateway. Plugin code and paths
// from the worker are never passed to the compiler.
var SandboxUtilityModule = sync.OnceValues(func() (*moejs.Module, error) {
	return moejs.Compile("v1-host.js", `
export function dispatch(name, args) {
  if (name === "log") { console.log(...args); return null; }
  if (name === "json.clone") return utils.json.clone(...args);
  if (name === "responses.input") return utils.responses.input(...args);
  if (name === "responses.videoText") return utils.responses.videoText(...args);
  if (["sha256", "hmacSHA256", "signRS256"].includes(name)) {
    args = args.map(value => value && Array.isArray(value.__pluginBytes) ?
      new Uint8Array(value.__pluginBytes).buffer : value);
  }
  const result = utils[name](...args);
  const bytes = buffer => ({__pluginBytes: Array.from(new Uint8Array(buffer))});
  if (result instanceof ArrayBuffer) return bytes(result);
  if (name === "fetch" && result.body instanceof ArrayBuffer) result.body = bytes(result.body);
  return result;
}`)
})

// RunSandboxUtility exposes only v1 functions. Their existing Go callbacks
// still own permission checks, network quotas and per-call state.
func RunSandboxUtility(runtime *moejs.Runtime, name string, args json.RawMessage) (json.RawMessage, error) {
	switch name {
	case "log", "fetch", "paramOverride", "attachments", "media", "mediaText", "keywords",
		"hasCapability", "json.clone", "unixNow", "jwtSignHS256", "sha256", "hmacSHA256",
		"signRS256", "base64", "base64URL", "base64URLDecode", "uuid", "volcSignV4",
		"responses.input", "responses.videoText":
	default:
		return nil, fmt.Errorf("unsupported plugin utility %q", name)
	}
	arguments, err := runtime.ParseJSON(args)
	if err != nil {
		return nil, err
	}
	dispatch, err := runtime.Module().Hook("dispatch")
	if err != nil {
		return nil, err
	}
	value, err := runtime.Call(dispatch, moejs.String(name), arguments)
	if err != nil {
		return nil, err
	}
	if value.IsUndefined() {
		return json.RawMessage("null"), nil
	}
	return runtime.AppendJSON(nil, value)
}
