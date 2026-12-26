package model

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func getPricingEndpointTypesForAbility(ability AbilityWithChannel, advancedCustomConfigs map[int]*dto.AdvancedCustomConfig) []constant.EndpointType {
	if ability.ChannelType != constant.ChannelTypeAdvancedCustom {
		return common.GetEndpointTypesByChannelType(ability.ChannelType, ability.Model)
	}
	if config := advancedCustomConfigs[ability.ChannelId]; config != nil {
		return config.SupportedEndpointTypesForModel(ability.Model)
	}
	return common.GetEndpointTypesByChannelType(ability.ChannelType, ability.Model)
}

// Never hold channelSyncLock when entering the pricing cache. The rebuild
// takes updatePricingLock first, then reads immutable channel configurations.
func loadPricingAdvancedCustomConfigs(abilities []AbilityWithChannel) (map[int]*dto.AdvancedCustomConfig, error) {
	seen := make(map[int]struct{})
	var ids []int
	for _, ability := range abilities {
		if ability.ChannelType != constant.ChannelTypeAdvancedCustom {
			continue
		}
		if _, exists := seen[ability.ChannelId]; !exists {
			seen[ability.ChannelId] = struct{}{}
			ids = append(ids, ability.ChannelId)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	configs := make(map[int]*dto.AdvancedCustomConfig, len(ids))
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		defer channelSyncLock.RUnlock()
		for _, id := range ids {
			if config := channel2advancedCustomConfig[id]; config != nil {
				configs[id] = config
			}
		}
		return configs, nil
	}
	for batch := range slices.Chunk(ids, listQueryBatchSize) {
		var rows []struct {
			Id       int
			Settings string
		}
		err := DB.Model(&Channel{}).Select("id", "settings").
			Where("id IN ? AND type = ?", batch, constant.ChannelTypeAdvancedCustom).Find(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Settings == "" {
				continue
			}
			// Channel.GetOtherSettings can save on malformed JSON. A partial
			// row must never be written back during a read-only refresh.
			var settings dto.ChannelOtherSettings
			if err := common.UnmarshalJsonStr(row.Settings, &settings); err != nil {
				common.SysLog(common.LogText("failed to unmarshal setting: channel_id=%d, error=%v", row.Id, err))
				continue
			}
			configs[row.Id] = settings.AdvancedCustom
		}
	}
	return configs, nil
}

func (snapshot *pricingSnapshot) buildEndpoints(abilities []AbilityWithChannel, configs map[int]*dto.AdvancedCustomConfig, metadata map[string]*Model) {
	snapshot.endpointTypes = make(map[string][]constant.EndpointType, len(metadata))
	snapshot.endpoints = make(map[string]common.EndpointInfo)
	// Preserve provider order: the catalog uses the first type as the default.
	for _, ability := range abilities {
		endpoints := snapshot.endpointTypes[ability.Model]
		if endpoints == nil {
			endpoints = []constant.EndpointType{}
		}
		for _, kind := range getPricingEndpointTypesForAbility(ability, configs) {
			if !slices.Contains(endpoints, kind) {
				endpoints = append(endpoints, kind)
			}
			if info, ok := common.GetDefaultEndpointInfo(kind); ok {
				snapshot.endpoints[string(kind)] = info
			}
		}
		snapshot.endpointTypes[ability.Model] = endpoints
	}
	for name, meta := range metadata {
		if strings.TrimSpace(meta.Endpoints) == "" {
			continue
		}
		var raw map[string]any
		if err := common.UnmarshalJsonStr(meta.Endpoints, &raw); err != nil {
			continue
		}
		for key, value := range raw {
			info, ok := pricingEndpointInfo(value)
			if !ok {
				continue
			}
			snapshot.endpoints[key] = info
			kind := constant.EndpointType(key)
			if key != "" && !slices.Contains(snapshot.endpointTypes[name], kind) {
				snapshot.endpointTypes[name] = append(snapshot.endpointTypes[name], kind)
			}
		}
	}
}

func pricingEndpointInfo(value any) (common.EndpointInfo, bool) {
	info := common.EndpointInfo{Method: "POST"}
	switch endpoint := value.(type) {
	case string:
		info.Path = endpoint
	case map[string]any:
		info.Path, _ = endpoint["path"].(string)
		if method, ok := endpoint["method"].(string); ok {
			info.Method = strings.ToUpper(method)
		}
	default:
		return common.EndpointInfo{}, false
	}
	return info, true
}
