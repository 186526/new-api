package jsplugin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
)

// CompilePlugin validates a plugin without publishing it. Callers that refresh
// multiple plugins use this together with ReplaceOverrides so readers observe a
// single generation transition.
func CompilePlugin(source string, options Options) (*LoadedPlugin, error) {
	engine, err := Compile(source, options)
	if err != nil {
		return nil, err
	}
	value, err := engine.Export(context.Background(), "meta")
	if err != nil {
		return nil, err
	}
	meta, err := decodeMeta(value)
	if err != nil {
		return nil, err
	}
	if err = normalizeV1Meta(&meta); err != nil {
		return nil, err
	}
	engine.key = meta.Key
	engine.version = meta.Version
	requiredHooks := []string{"buildSubmitRequest", "parseSubmitResponse", "parseTaskResult"}
	if slices.Contains(meta.SubmitResponseTypes, "sse") {
		if UsesSubmitEventDelta(meta, engine) {
			requiredHooks = append(requiredHooks, "parseSubmitEventDelta")
		} else {
			requiredHooks = append(requiredHooks, "parseSubmitEvent")
		}
	}
	if meta.FetchMode == "batch" {
		requiredHooks = append(requiredHooks, "buildBatchQueryRequest", "parseBatchResult")
	} else {
		requiredHooks = append(requiredHooks, "buildQueryRequest")
	}
	for _, hook := range requiredHooks {
		has, hasErr := engine.HasCallablePath(context.Background(), hook)
		if hasErr != nil {
			return nil, hasErr
		}
		if !has {
			return nil, fmt.Errorf("plugin %s is missing required export %q", meta.Key, hook)
		}
	}
	artifactHooks := make(map[string]bool, 2)
	for _, hook := range []string{"listArtifacts", "buildContentRequest"} {
		if !engine.HasExport(hook) {
			continue
		}
		callable, callableErr := engine.HasCallablePath(context.Background(), hook)
		if callableErr != nil {
			return nil, callableErr
		}
		if !callable {
			return nil, fmt.Errorf("plugin %s export %q is not a function", meta.Key, hook)
		}
		artifactHooks[hook] = true
	}
	if artifactHooks["listArtifacts"] != artifactHooks["buildContentRequest"] {
		return nil, fmt.Errorf("plugin %s must export listArtifacts and buildContentRequest together", meta.Key)
	}
	for _, route := range meta.Routes {
		for kind, member := range map[string]string{"decode": route.Decode, "render": route.Render} {
			if member == "" {
				continue
			}
			has, hasErr := engine.HasCallablePath(context.Background(), "native", member)
			if hasErr != nil {
				return nil, hasErr
			}
			if !has {
				return nil, fmt.Errorf("plugin %s route %s %s references missing native %s %q", meta.Key, route.Method, route.Path, kind, member)
			}
		}
	}
	for _, claim := range meta.Protocols {
		protocol := claim.Name
		definition, _ := HostProtocol(protocol)
		required := make(map[string]struct{})
		allowed := make(map[string]struct{})
		modeHookUsers := make(map[string][]string)
		for _, operation := range definition.Operations {
			for _, hook := range operation.RequiredProtocolMembers {
				required[hook] = struct{}{}
				allowed[hook] = struct{}{}
			}
			for _, mode := range operation.Modes {
				allowed[mode.Hook] = struct{}{}
				if !slices.Contains(modeHookUsers[mode.Hook], mode.Name) {
					modeHookUsers[mode.Hook] = append(modeHookUsers[mode.Hook], mode.Name)
				}
				if slices.Contains(claim.Supports, mode.Name) {
					required[mode.Hook] = struct{}{}
				}
			}
			for _, hook := range operation.RequiredDriverHooks {
				has, hasErr := engine.HasCallablePath(context.Background(), hook)
				if hasErr != nil {
					return nil, hasErr
				}
				if !has {
					return nil, fmt.Errorf("plugin %s protocol %q is missing driver hook %q", meta.Key, protocol, hook)
				}
			}
		}
		requiredHooks := make([]string, 0, len(required))
		for hook := range required {
			requiredHooks = append(requiredHooks, hook)
		}
		sort.Strings(requiredHooks)
		for _, hook := range requiredHooks {
			has, hasErr := engine.HasCallablePath(context.Background(), "protocols", protocol, hook)
			if hasErr != nil {
				return nil, hasErr
			}
			if !has {
				if users := modeHookUsers[hook]; len(users) > 0 {
					mentioned := ""
					for _, name := range claim.Supports {
						if slices.Contains(users, name) {
							mentioned = name
							break
						}
					}
					suggested := make([]string, 0)
					for _, mode := range definition.DefinedModes() {
						exported, exportedErr := engine.HasCallablePath(context.Background(), "protocols", protocol, mode.Hook)
						if exportedErr != nil {
							return nil, exportedErr
						}
						if exported && !slices.Contains(suggested, mode.Name) {
							suggested = append(suggested, mode.Name)
						}
					}
					message := fmt.Sprintf("plugin %s protocol %q supports %q but does not export protocols.%s.%s; implement it", meta.Key, protocol, mentioned, protocol, hook)
					if len(suggested) > 0 {
						message += fmt.Sprintf(" or declare supports: [%s]", quotedJoin(suggested, ", "))
					}
					return nil, errors.New(message)
				}
				return nil, fmt.Errorf("plugin %s protocol %q is missing hook %q", meta.Key, protocol, hook)
			}
		}
		seenModeHook := make(map[string]struct{})
		for _, operation := range definition.Operations {
			for _, mode := range operation.Modes {
				if _, seen := seenModeHook[mode.Hook]; seen {
					continue
				}
				seenModeHook[mode.Hook] = struct{}{}
				if _, need := required[mode.Hook]; need {
					continue
				}
				has, hasErr := engine.HasCallablePath(context.Background(), "protocols", protocol, mode.Hook)
				if hasErr != nil {
					return nil, hasErr
				}
				if has {
					return nil, fmt.Errorf("plugin %s protocol %q exports protocols.%s.%s but no supported mode uses it; add %s to supports or remove the hook", meta.Key, protocol, protocol, mode.Hook, quotedJoin(modeHookUsers[mode.Hook], " or "))
				}
			}
		}
		protocolValue, exportErr := engine.Export(context.Background(), "protocols")
		if exportErr != nil {
			return nil, exportErr
		}
		protocolObject, ok := protocolValue.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("plugin %s export protocols must be an object", meta.Key)
		}
		implementation, ok := protocolObject[protocol].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("plugin %s protocol %q must be an object", meta.Key, protocol)
		}
		for member := range implementation {
			if _, accepted := allowed[member]; !accepted {
				return nil, fmt.Errorf("plugin %s protocol %q has unsupported member %q", meta.Key, protocol, member)
			}
		}
	}
	if protocolsValue, exportErr := engine.Export(context.Background(), "protocols"); exportErr == nil {
		if protocolsObject, ok := protocolsValue.(map[string]any); ok {
			claimed := make(map[string]struct{}, len(meta.Protocols))
			for _, claim := range meta.Protocols {
				claimed[claim.Name] = struct{}{}
			}
			for name := range protocolsObject {
				if _, ok := claimed[name]; !ok {
					return nil, fmt.Errorf("plugin %s implements unclaimed protocol %q", meta.Key, name)
				}
			}
		}
	}
	for _, removed := range []string{"resolveRequest", "renderError", "renderers"} {
		if engine.HasExport(removed) {
			return nil, fmt.Errorf("plugin %s export %q is no longer supported", meta.Key, removed)
		}
	}
	return &LoadedPlugin{Meta: meta, Engine: engine}, nil
}
