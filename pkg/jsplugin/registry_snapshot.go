package jsplugin

import (
	"maps"
	"slices"
	"sort"
)

// RegistrySnapshot is a read-only copy of the metadata currently stored in
// each registry layer.
type RegistrySnapshot struct {
	Factory         []Meta
	Override        []Meta
	DisabledFactory []string
}

func (r *Registry) Snapshot() RegistrySnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()

	snapshot := RegistrySnapshot{
		Factory:         make([]Meta, 0, len(r.factory)),
		Override:        make([]Meta, 0, len(r.override)),
		DisabledFactory: make([]string, 0, len(r.disabledFactory)),
	}
	for _, plugin := range r.factory {
		snapshot.Factory = append(snapshot.Factory, cloneMeta(plugin.Meta))
	}
	for _, plugin := range r.override {
		snapshot.Override = append(snapshot.Override, cloneMeta(plugin.Meta))
	}
	for key := range r.disabledFactory {
		snapshot.DisabledFactory = append(snapshot.DisabledFactory, key)
	}
	sort.Slice(snapshot.Factory, func(i, j int) bool { return snapshot.Factory[i].Key < snapshot.Factory[j].Key })
	sort.Slice(snapshot.Override, func(i, j int) bool { return snapshot.Override[i].Key < snapshot.Override[j].Key })
	sort.Strings(snapshot.DisabledFactory)
	return snapshot
}

func cloneMeta(meta Meta) Meta {
	meta.NameI18n = maps.Clone(meta.NameI18n)
	meta.SubmitResponseTypes = slices.Clone(meta.SubmitResponseTypes)
	meta.RequiredCapabilities = slices.Clone(meta.RequiredCapabilities)
	meta.ChannelTypes = append([]int(nil), meta.ChannelTypes...)
	meta.Models = append([]string(nil), meta.Models...)
	meta.AllowedHosts = append([]string(nil), meta.AllowedHosts...)
	meta.Upstreams = slices.Clone(meta.Upstreams)
	meta.Routes = append([]Route(nil), meta.Routes...)
	for index := range meta.Routes {
		meta.Routes[index].Models = append([]string(nil), meta.Routes[index].Models...)
	}
	meta.Protocols = append([]ProtocolClaim(nil), meta.Protocols...)
	for index := range meta.Protocols {
		meta.Protocols[index].Models = append([]string(nil), meta.Protocols[index].Models...)
		meta.Protocols[index].Supports = append([]string(nil), meta.Protocols[index].Supports...)
	}
	if meta.Description != nil {
		meta.Description = maps.Clone(meta.Description)
	}
	meta.UsageSchema = CloneUsageSchema(meta.UsageSchema)
	meta.UsageExamples = CloneUsageExamples(meta.UsageExamples)
	meta.UsageProfiles = append([]UsageProfile(nil), meta.UsageProfiles...)
	for index := range meta.UsageProfiles {
		profile := &meta.UsageProfiles[index]
		profile.Models = append([]string(nil), profile.Models...)
		profile.Schema = CloneUsageSchema(profile.Schema)
		profile.Examples = CloneUsageExamples(profile.Examples)
	}
	return meta
}

// CloneUsageSchema copies schema fields and localized metadata for independent readers.
func CloneUsageSchema(schema map[string]UsageFieldSchema) map[string]UsageFieldSchema {
	if schema == nil {
		return nil
	}
	cloned := make(map[string]UsageFieldSchema, len(schema))
	for key, field := range schema {
		if field.Enum != nil {
			field.Enum = append([]string{}, field.Enum...)
		}
		if field.Description != nil {
			field.Description = maps.Clone(field.Description)
		}
		field.UnitLabel = maps.Clone(field.UnitLabel)
		if field.EnumLabels != nil {
			labels := make(map[string]LocalizedText, len(field.EnumLabels))
			for value, label := range field.EnumLabels {
				labels[value] = maps.Clone(label)
			}
			field.EnumLabels = labels
		}
		cloned[key] = field
	}
	return cloned
}

// CloneUsageExamples copies example facts for independent readers.
func CloneUsageExamples(examples []UsageExample) []UsageExample {
	if examples == nil {
		return nil
	}
	cloned := make([]UsageExample, len(examples))
	for index, example := range examples {
		cloned[index] = UsageExample{Label: example.Label}
		if example.Facts == nil {
			continue
		}
		facts := make(map[string]any, len(example.Facts))
		maps.Copy(facts, example.Facts)
		cloned[index].Facts = facts
	}
	return cloned
}
