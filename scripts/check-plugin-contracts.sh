#!/usr/bin/env bash
# Compare the local host with the exact upstream driver releases, independently
# of the built-in versions that ship with this fork.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
export GOTOOLCHAIN=go1.26.12
revision=0143253591179419b6a1a374ee8e350018dd6c66
git cat-file -e "$revision^{commit}"
fixtures=$(mktemp -d)
trap 'rm -rf "$fixtures"' EXIT
export PLUGIN_TEST_FIXTURES="$fixtures"
python3 - "$revision" <<'PY'
import json
import os
import subprocess
import sys
from pathlib import Path

revision = sys.argv[1]
fixtures = Path(os.environ["PLUGIN_TEST_FIXTURES"]).resolve()

def git(*args):
    return subprocess.check_output(["git", *args], timeout=30)

def source(path):
    return git("show", f"{revision}:{path}")

def tests(directory):
    files = git("ls-tree", "-r", "--name-only", revision, directory)
    for path in files.decode().splitlines():
        if path.endswith("_test.go") and Path(path).parent == Path(directory):
            yield path, source(path).replace(
                b"github.com/QuantumNous/new-api/", b"github.com/186526/new-api/"
            )

for directory in ("pluginkit", "pkg/jsplugin"):
    package = Path(directory)
    target = fixtures / package.name
    target.mkdir()
    # Isolate suites with identically named helpers. Local tests run in make test.
    overlay = {str(path.resolve()): "" for path in package.glob("*_test.go")}
    for path, data in tests(directory):
        file = target / Path(path).name
        file.write_bytes(data)
        overlay[str(Path(path).resolve())] = str(file)
    (target / "overlay.json").write_text(json.dumps({"Replace": overlay}))

for key in git("ls-tree", "-d", "--name-only", f"{revision}:plugins/tasks").decode().splitlines():
    directory = fixtures / "tasks" / key
    directory.mkdir(parents=True)
    for path in git("ls-tree", "--name-only", f"{revision}:plugins/tasks/{key}").decode().splitlines():
        if path in {"plugin.js", "icon.svg", "icon.png"}:
            (directory / path).write_bytes(source(f"plugins/tasks/{key}/{path}"))

# Keep the factory source and icon readers. Register tasks in the shared
# registry and request plugins via the fork's separate extension snapshot.
embed = Path("plugins/embed.go").read_text()
embed = embed.replace("package plugins\n", "package plugins_test\n")
embed = embed.replace("func init() {", "func init() {\n    jsplugin.DefaultRegistry = jsplugin.NewRegistry()")
embed = embed.replace("if _, registerErr := jsplugin.DefaultRegistry.RegisterFactory(",
                      "if registerErr := registerFactory(")
(fixtures / "embed_test.go").write_text(embed)

def builtin_suite(data):
    data = data.replace(b"package plugins\n", b"package plugins_test\n")
    start = data.index(b"func TestBuiltInRequestPluginsExportTheirStageHooks")
    end = data.index(b"func TestBuiltInResponsesDecodersEchoChannelMappedAlias")
    checks = data[start:end].replace(b"generation := jsplugin.DefaultRegistry.Generation()", b"generation := requestPlugins{}")
    return data[:start] + checks + data[end:]

def request_suite(data):
    # Only synchronous local hooks. The fork has no remote moderation
    # fetcher or upstream dry-run settings. Preserve each selected test body.
    chunks = []
    for start, end in [
        (b"func runRequestPlugin(", b"type moderationCall "),
        (b"func runReplyHook(", b"func TestContentModerationReply("),
        (b"func TestAutoReasoningDefaultRules(", b"func TestContentModerationTaskSubmissions("),
    ]:
        chunks.append(data[data.index(start):data.index(end)])
    header = data[:data.index(b"func runRequestPlugin(")]
    for name in ["encoding/base64", "fmt", "io", "maps", "net/http/httptest",
                 "github.com/186526/new-api/relay/requestplugin", "github.com/186526/new-api/service",
                 "github.com/186526/new-api/setting/request_plugin_setting"]:
        header = header.replace(f'\t"{name}"\n'.encode(), b"")
    header = header.replace(b'"github.com/186526/new-api/pkg/jsplugin"',
                            b'jsplugin "github.com/186526/new-api/pluginkit"')
    header = header.replace(b"/pkg/requestpatch", b"/relay/requestplugin/patch")
    body = b"\n".join(chunks)
    body = body.replace(b"jsplugin.DefaultRegistry.Generation().Get(", b"requestPlugins{}.Get(")
    body = body.replace(b"jsplugin.WithFetcher(t.Context(), service.RequestPluginFetcher(plugin, validated))", b"t.Context()")
    return header + body

for path, data in tests("plugins"):
    if Path(path).name == "builtin_plugins_test.go":
        data = builtin_suite(data)
    elif Path(path).name == "request_plugins_test.go":
        data = request_suite(data)
    else:
        data = data.replace(b'builtinplugins "github.com/186526/new-api/plugins"', b'')
        data = data.replace(b"builtinplugins.Source(", b"Source(")
    (fixtures / Path(path).name).write_bytes(data)
PY

cat > "$fixtures/loader_test.go" <<'GO'
package plugins_test

import (
    "github.com/186526/new-api/pkg/jsplugin"
    "github.com/186526/new-api/pluginkit"
)

func registerFactory(source string, options jsplugin.Options) error {
    if _, request := requestPluginHooks[options.Key]; !request {
        _, err := jsplugin.DefaultRegistry.RegisterFactory(source, options)
        return err
    }
    plugin, err := pluginkit.CompilePlugin(source, pluginkit.Options{Key: options.Key})
    if err != nil { return err }
    current := jsplugin.CurrentExtensions()
    jsplugin.PublishExtensions(&jsplugin.Extensions{Instances: append(current.Instances,
        jsplugin.Instance{Kind: "request", Plugin: plugin})})
    return nil
}

type requestPlugins struct{}
func (requestPlugins) Get(key string) (*pluginkit.LoadedPlugin, bool) {
    for _, instance := range jsplugin.CurrentExtensions().Instances {
        if instance.Plugin.Meta.Key == key { return instance.Plugin, true }
    }
    return nil, false
}
GO
flags=(-count=1 -timeout=180s -mod=readonly)
if [[ ${1:-} == --json ]]; then flags+=(-json); fi
(cd pluginkit && go test "${flags[@]}" -overlay="$fixtures/pluginkit/overlay.json" .)
go test "${flags[@]}" -overlay="$fixtures/jsplugin/overlay.json" ./pkg/jsplugin
go test "${flags[@]}" "$fixtures"/*.go
