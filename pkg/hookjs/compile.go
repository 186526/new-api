package hookjs

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// Compile reports whether every source compiles, naming the failing script and
// the line the author sees. Nothing is published, so a syntax error never
// disturbs the active scripts.
func Compile(sources map[string]string) error {
	for _, key := range sortedScriptKeys(sources) {
		source := sources[key]
		if strings.TrimSpace(source) == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), scriptLoadTimeout)
		err := checkScript(ctx, source, key)
		cancel()
		if err != nil {
			return fmt.Errorf("compile hookjs script %q: %w", key, err)
		}
	}
	return nil
}

// CompileSources names the single script that does not compile, which the
// editor reports beside the line an administrator is editing.
func CompileSources(sources map[string]string) error {
	return Compile(sources)
}

// checkScript builds a compile-only runtime named key and answers its first
// syntax error. An unbundled runtime compiles nothing, so it answers nil here
// and Load reports the missing payload when the setting is published.
func checkScript(ctx context.Context, source string, key string) error {
	runtime, err := newScriptRuntime(ctx, source, key, true)
	if err != nil {
		return err
	}
	if checker, ok := runtime.factory.(scriptCompiler); ok {
		return checker.checkScript(ctx, source)
	}
	return nil
}

func sortedScriptKeys(sources map[string]string) []string {
	keys := make([]string, 0, len(sources))
	for key := range sources {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// CompileOnlyGlobals names the entry points ahead of a compile-only run, so a
// source that reads hook or responseHook at its top level still compiles.
const CompileOnlyGlobals = "function requestHook(){}function responseHook(){}function hook(){}\n"

// CompileOnlyPrefixLines counts the wrapper lines between the start of a
// compile-only evaluation and the author's first line, so a syntax error's
// line maps back to the editor.
const CompileOnlyPrefixLines = 1

const compileOnlyPrefix = "(function(){\"use strict\";\n"

// scriptNamer names a factory's scripts by their setting key, which is the file
// name QuickJS reports in a compile error.
type scriptNamer interface {
	withScriptName(name string) runnerFactory
}

// scriptCompiler checks a script as it is saved without keeping an instance of
// it: the runtime is constructed only to report the first syntax error.
type scriptCompiler interface {
	checkScript(ctx context.Context, source string) error
}

// newScriptRuntime builds one runtime for a stored script. With compileOnly,
// the runtime compiles the script as it is saved so a syntax error is reported
// then; the published scripts are unchanged either way.
func newScriptRuntime(ctx context.Context, source string, key string, compileOnly bool) (*Runtime, error) {
	return newRuntimeNamed(ctx, source, key, newRuntimeConfig(), compileOnly)
}

// newRuntimeConfig answers the defaults a named script runtime uses, the same
// ones NewWithConfig selects for an empty Config.
func newRuntimeConfig() Config {
	config, _ := normalizeConfig(Config{})
	return config
}

// newRuntimeNamed is newRuntime with the script key as its compile file name, so
// a syntax error names the script the administrator saved.
func newRuntimeNamed(ctx context.Context, source string, key string, config Config, compileOnly bool) (*Runtime, error) {
	runtime, err := newRuntime(ctx, source, config, compileOnly)
	if err != nil {
		return nil, err
	}
	if named, ok := runtime.factory.(scriptNamer); ok {
		runtime.factory = named.withScriptName(key)
	}
	return runtime, nil
}
