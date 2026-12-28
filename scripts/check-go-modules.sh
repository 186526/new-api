#!/usr/bin/env bash
# Verify the fork's module graph independently of any parent workspace.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
root=github.com/186526/new-api
legacy=github.com/QuantumNous/new-api
for dir in . relaykit tokenkit pluginkit; do
  (
    cd "$dir"
    expected="$root"
    if [[ "$dir" != . ]]; then expected="$root/$dir"; fi
    [[ "$(go list -mod=readonly -m)" == "$expected" ]]
    go list -mod=readonly -deps -test ./... >/dev/null
    graph=$(go mod graph)
    if grep -Fq "$legacy" <<<"$graph" || grep -Fq "$legacy" go.mod; then
      echo "Unexpected upstream dependency in $dir" >&2
      exit 1
    fi
  )
done
for kit in relaykit tokenkit pluginkit; do
  actual=$(go list -mod=readonly -m -f '{{.Version}} {{with .Replace}}{{.Path}}{{end}}' "$root/$kit")
  [[ "$actual" == "v0.0.0 ./$kit" ]]
done

# Include packages behind build tags. Original project URLs and the legacy
# replay executable's identity are not Go imports.
import_pattern='^[[:space:]]*(import[[:space:]]+)?([[:alnum:]_.]+[[:space:]]+)?["`]github[.]com/QuantumNous/new-api(/|["`])'
if git grep --untracked -nE "$import_pattern" -- '*.go'; then
  exit 1
else
  [[ $? == 1 ]]
fi
for file in Dockerfile Dockerfile.dev .github/workflows/{electron-build,release}.yml; do
  grep -Fq "$root/common.Version=" "$file"
  if grep -F 'common.Version=' "$file" | grep -Fv "$root/common.Version="; then exit 1; fi
done

temp=$(mktemp -d)
trap 'rm -rf "$temp"' EXIT
version=v0.0.0-module-check
go build -tags no_web_assets,hookjs_wasi -ldflags "-X $root/common.Version=$version" -o "$temp/gateway" .
metadata=$(go version -m "$temp/gateway")
for module in "$root" "$root/relaykit" "$root/tokenkit" "$root/pluginkit"; do
  grep -Fq $'\t'"$module"$'\t' <<<"$metadata"
done
[[ "$(env -u VERSION "$temp/gateway" --version)" == "$version" ]]
