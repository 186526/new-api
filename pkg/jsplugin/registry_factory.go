package jsplugin

import (
	"maps"
	"slices"
)

// Keep startup failures visible to operators even when the module did not
// return a valid manifest and therefore has no routing entry.
func (registry *Registry) RecordFactoryError(key string, err error) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.factoryErrors == nil {
		registry.factoryErrors = make(map[string]string)
	}
	registry.factoryErrors[key] = err.Error()
}

func (registry *Registry) FailedFactories() []string {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	return slices.Sorted(maps.Keys(registry.factoryErrors))
}

func (registry *Registry) pendingFactories(sandboxed bool) []string {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	keys := make(map[string]struct{})
	for key := range registry.factoryErrors {
		keys[key] = struct{}{}
	}
	for key, plugin := range registry.factory {
		if plugin.Engine.Sandboxed() != sandboxed {
			keys[key] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(keys))
}

// RefreshFactories runs during the normal plugin sync. Compile without the
// registry lock. RegisterFactory publishes only a fully validated generation.
func (registry *Registry) RefreshFactories(sandboxed bool, source func(string) (string, error)) {
	for _, key := range registry.pendingFactories(sandboxed) {
		script, err := source(key)
		if err == nil {
			_, err = registry.RegisterFactory(script, Options{Key: key})
		}
		if err != nil {
			registry.RecordFactoryError(key, err)
		}
	}
}
