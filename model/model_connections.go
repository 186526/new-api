package model

import (
	"cmp"
	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/dto"
	"maps"
	"slices"
)

// FillModelConnections includes disabled channels in configured counts but
// only enabled routes in bound channels, including hidden and unpriced models.
func FillModelConnections(rows []*Model, configured map[string][]int) error {
	if len(rows) == 0 {
		return nil
	}
	if configured == nil {
		var err error
		configured, err = GetConfiguredModelChannels()
		if err != nil {
			return err
		}
	}
	connections, err := GetModelConnections()
	if err != nil {
		return err
	}
	if err := FillModelSquareStates(rows, configured, connections); err != nil {
		return err
	}
	byName := make(map[string][]*ModelConnection)
	for index := range connections {
		route := &connections[index]
		byName[route.Model] = append(byName[route.Model], route)
	}
	pricing := GetPricingSnapshot()
	for _, row := range rows {
		if row == nil {
			continue
		}
		row.HasMetadata = row.Id > 0
		row.ConfiguredChannelCount = row.configuredChannelCount(configured)
		row.fillRoutes(byName, pricing)
	}
	return nil
}

func (metadata *Model) configuredChannelCount(configured map[string][]int) int {
	if metadata.NameRule == NameRuleExact {
		// GetConfiguredModelChannels deduplicates each channel's names.
		return len(configured[metadata.ModelName])
	}
	channels := make(map[int]struct{})
	for name, ids := range configured {
		if metadata.MatchesName(name) {
			for _, id := range ids {
				channels[id] = struct{}{}
			}
		}
	}
	return len(channels)
}

func (metadata *Model) fillRoutes(byName map[string][]*ModelConnection, pricing *pricingSnapshot) {
	names := []string{metadata.ModelName}
	if metadata.NameRule != NameRuleExact {
		names = nil
		for name := range byName {
			if metadata.MatchesName(name) {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		metadata.MatchedModels = names
		metadata.MatchedCount = len(names)
	}
	channels := make(map[int]BoundChannel)
	groups := make(map[string]struct{})
	endpoints := make(map[string]struct{})
	quotas := make(map[int]struct{})
	for _, name := range names {
		if len(byName[name]) == 0 {
			continue
		}
		for _, connection := range byName[name] {
			groups[connection.Group] = struct{}{}
			bound := channels[connection.ChannelId]
			bound.Name, bound.Type = connection.ChannelName, connection.ChannelType
			if len(bound.Decisions) == 0 || bound.Decisions[len(bound.Decisions)-1].Model != name {
				bound.addDecision(name, connection.ChannelSetting)
			}
			channels[connection.ChannelId] = bound
		}
		for _, endpoint := range pricing.endpointTypes[name] {
			endpoints[string(endpoint)] = struct{}{}
		}
		if quota, ok := pricing.quotaTypes[name]; ok {
			quotas[quota] = struct{}{}
		}
	}
	metadata.BoundChannels = slices.Collect(maps.Values(channels))
	slices.SortFunc(metadata.BoundChannels, func(left, right BoundChannel) int {
		if left.Name == right.Name {
			return cmp.Compare(left.Type, right.Type)
		}
		return cmp.Compare(left.Name, right.Name)
	})
	metadata.EnableGroups = slices.Sorted(maps.Keys(groups))
	metadata.SupportedEndpoints = slices.Sorted(maps.Keys(endpoints))
	metadata.QuotaTypes = slices.Sorted(maps.Keys(quotas))
}

func (bound *BoundChannel) addDecision(name string, raw *string) {
	var settings dto.ChannelSettings
	if raw != nil && *raw != "" && common.Unmarshal([]byte(*raw), &settings) != nil {
		return
	}
	target, ok := common.ResolveDecisionTarget(bound.Type, name, settings.Decision)
	if !ok {
		return
	}
	bound.Decisions = append(bound.Decisions, BoundDecision{Model: name, Provider: target.Provider, Protocol: target.Protocol, DecisionLimits: common.DecisionModelLimits(settings, name, name)})
}
