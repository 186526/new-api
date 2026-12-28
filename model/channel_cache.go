package model

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/dto"
	"github.com/186526/new-api/logger"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	kitdto "github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/186526/new-api/setting/ratio_setting"
)

var group2model2channels map[string]map[string][]int // enabled channel
var channelsIDM map[int]*Channel                     // all channels include disabled
// channel2advancedCustomConfig caches parsed Advanced Custom (type 58) configs so
// path-aware selection avoids re-parsing JSON per request. Refreshed on full sync.
var channel2advancedCustomConfig map[int]*kitdto.AdvancedCustomConfig
var channelSyncLock sync.RWMutex

func InitChannelCache() {
	if !common.MemoryCacheEnabled {
		InvalidatePricingCache()
		rebuildTaskAliasView()
		appmetrics.SetPriceModels(GetEnabledModels())
		return
	}
	var channels []*Channel
	if err := DB.Find(&channels).Error; err != nil {
		common.SysError(common.LogText("channel cache refresh could not load the channels table: %s; keeping the previous snapshot", err.Error()))
		return
	}
	var abilities []*Ability
	if err := DB.Find(&abilities).Error; err != nil {
		common.SysError(common.LogText("channel cache refresh could not load the abilities table: %s; keeping the previous snapshot", err.Error()))
		return
	}
	newChannelId2channel := make(map[int]*Channel)
	newChannel2advancedCustomConfig := make(map[int]*kitdto.AdvancedCustomConfig)
	for _, channel := range channels {
		newChannelId2channel[channel.Id] = channel
		if channel.Type == constant.ChannelTypeAdvancedCustom {
			if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
				newChannel2advancedCustomConfig[channel.Id] = config
			}
		}
	}
	newGroup2model2channels, enabledModels := indexEnabledChannelAbilities(newChannelId2channel, abilities)

	// sort by priority
	for group, model2channels := range newGroup2model2channels {
		for model, channels := range model2channels {
			sort.Slice(channels, func(i, j int) bool {
				return newChannelId2channel[channels[i]].GetPriority() > newChannelId2channel[channels[j]].GetPriority()
			})
			newGroup2model2channels[group][model] = channels
		}
	}

	channelSyncLock.Lock()
	group2model2channels = newGroup2model2channels
	//channelsIDM = newChannelId2channel
	for i, channel := range newChannelId2channel {
		if channel.ChannelInfo.IsMultiKey {
			channel.Keys = channel.GetKeys()
			if channel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
				if oldChannel, ok := channelsIDM[i]; ok {
					// 存在旧的渠道，如果是多key且轮询，保留轮询索引信息
					if oldChannel.ChannelInfo.IsMultiKey && oldChannel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
						channel.ChannelInfo.MultiKeyPollingIndex = oldChannel.ChannelInfo.MultiKeyPollingIndex
					}
				}
			}
		}
	}
	channelsIDM = newChannelId2channel
	channel2advancedCustomConfig = newChannel2advancedCustomConfig
	channelSyncLock.Unlock()
	// Lock ordering: InvalidatePricingCache acquires updatePricingLock, and
	// GetPricing (holding updatePricingLock) nests channelSyncLock.RLock via
	// loadPricingAdvancedCustomConfigs. channelSyncLock MUST be released before
	// invalidating the pricing cache, otherwise the reversed order deadlocks.
	InvalidatePricingCache()
	rebuildTaskAliasView()
	appmetrics.SetPriceModels(slices.Collect(maps.Keys(enabledModels)))
	common.SysLog(common.LogText("channels synced from database"))
}

func indexEnabledChannelAbilities(channels map[int]*Channel, abilities []*Ability) (map[string]map[string][]int, map[string]struct{}) {
	indexed := make(map[string]map[string][]int)
	enabledModels := make(map[string]struct{}, len(abilities))
	for _, ability := range abilities {
		channel := channels[ability.ChannelId]
		if !ability.Enabled || channel == nil || channel.Status != common.ChannelStatusEnabled {
			continue
		}
		enabledModels[ability.Model] = struct{}{}
		if indexed[ability.Group] == nil {
			indexed[ability.Group] = make(map[string][]int)
		}
		indexed[ability.Group][ability.Model] = append(indexed[ability.Group][ability.Model], ability.ChannelId)
	}
	return indexed, enabledModels
}

func SyncChannelCache(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		common.SysLog(common.LogText("syncing channels from database"))
		InitChannelCache()
	}
}

func ChannelSupportsRequestPathReadOnly(channel *Channel, requestPath, modelName string) bool {
	if requestPath == "" || !constant.IsAdvancedCustomChannel(channel.Type) || channel.hasIndependentToolRoute(requestPath) {
		return true
	}
	config := common.GetAdvancedCustomPreset(channel.Type)
	if config == nil {
		var settings kitdto.ChannelOtherSettings
		if channel.OtherSettings == "" || common.UnmarshalJsonStr(channel.OtherSettings, &settings) != nil {
			return false
		}
		config = settings.AdvancedCustom
	}
	return config != nil && config.SupportsPathForModel(requestPath, modelName)
}

// EnabledChannelRouteAbilities reads the same group/model index used by live routing.
func EnabledChannelRouteAbilities(group string, models []string, memory bool) ([]ChannelRouteAbility, error) {
	if !memory {
		return databaseChannelRouteAbilities(group, models)
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	var routes []ChannelRouteAbility
	for _, name := range models {
		for _, id := range group2model2channels[group][name] {
			if channel := channelsIDM[id]; channel != nil {
				routes = append(routes, (Ability{Model: name}).ChannelRoute(channel, true))
			}
		}
	}
	return routes, nil
}

func GetRandomSatisfiedChannel(
	group string,
	model string,
	retry int,
	filters []dto.ChannelFilter,
	accept ...func(*Channel) bool,
) (*Channel, error) {
	return ChannelWeighting(nil).Choose(group, model, retry, filters, accept...)
}

// ChannelWeighting receives only candidates approved by every filter and the
// current retry priority. Its output cannot introduce a new candidate.
type ChannelWeighting func([]*Channel) map[int]float64

func (weighting ChannelWeighting) Choose(group, model string, retry int, filters []dto.ChannelFilter, accept ...func(*Channel) bool) (*Channel, error) {
	if !common.MemoryCacheEnabled {
		return weighting.chooseDatabase(group, model, retry, filters, accept...)
	}
	routes, err := memoryCandidates(group, model, retry, filters, accept...)
	if err != nil || len(routes) == 0 {
		return nil, err
	}
	// The health snapshot may need a Redis round trip; never hold channelSyncLock across it.
	selected := weighting.draw(routes, true)
	if selected < 0 {
		return nil, nil
	}
	return routes[selected].Channel, nil
}

// ChannelBaseWeight keeps the database path's historical +10 and gives equal
// starting weights to an all-zero memory bucket.
func ChannelBaseWeight(weight uint, memory, allZero bool) float64 {
	if !memory {
		return float64(weight) + 10
	}
	if allZero {
		return 100
	}
	return float64(weight)
}

func (weighting ChannelWeighting) draw(routes []ChannelRouteAbility, memory bool) int {
	if len(routes) == 1 && (weighting == nil || !gatewaypolicy.Get().HealthEWMA) {
		return 0
	}
	channels := make([]*Channel, len(routes))
	allZero := true
	for index, route := range routes {
		channels[index] = route.Channel
		allZero = allZero && route.Weight == 0
	}
	var factors map[int]float64
	if weighting != nil {
		factors = weighting(channels)
	}
	weights := make([]float64, len(routes))
	total := 0.0
	for index, route := range routes {
		weight := ChannelBaseWeight(route.Weight, memory, allZero)
		if route.Channel != nil {
			if factor, exists := factors[route.Channel.Id]; exists && factor >= 0 {
				weight *= factor
			}
		}
		weights[index] = weight
		total += weight
	}
	if total <= 0 {
		return -1
	}
	draw := rand.Float64() * total
	for index, weight := range weights {
		draw -= weight
		if draw < 0 {
			return index
		}
	}
	return len(routes) - 1
}

func memoryCandidates(group, model string, retry int, filters []dto.ChannelFilter, accept ...func(*Channel) bool) ([]ChannelRouteAbility, error) {
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	eligible := func(name string) []int {
		ids, _ := filterCandidateIDs(group2model2channels[group][name], model, filters)
		if len(accept) == 0 {
			return ids
		}
		result := make([]int, 0, len(ids))
		for _, id := range ids {
			if channel := channelsIDM[id]; channel != nil && acceptsChannel(channel, accept) {
				result = append(result, id)
			}
		}
		return result
	}
	channels := eligible(model)
	if len(channels) == 0 {
		channels = eligible(ratio_setting.RoutingMatchModelName(model))
	}

	if len(channels) == 0 {
		return nil, nil
	}

	uniquePriorities := make(map[int]bool)
	for _, channelId := range channels {
		if channel, ok := channelsIDM[channelId]; ok {
			uniquePriorities[int(channel.GetPriority())] = true
		} else {
			return nil, fmt.Errorf("database consistency error: channel #%d does not exist, please contact the administrator", channelId)
		}
	}
	var sortedUniquePriorities []int
	for priority := range uniquePriorities {
		sortedUniquePriorities = append(sortedUniquePriorities, priority)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(sortedUniquePriorities)))

	if retry >= len(uniquePriorities) {
		retry = len(uniquePriorities) - 1
	}
	targetPriority := int64(sortedUniquePriorities[retry])

	var routes []ChannelRouteAbility
	for _, id := range channels {
		channel := channelsIDM[id]
		if channel.GetPriority() == targetPriority {
			routes = append(routes, (Ability{Model: model}).ChannelRoute(channel, true))
		}
	}
	return routes, nil
}

func CacheGetChannel(id int) (*Channel, error) {
	if !common.MemoryCacheEnabled {
		return GetChannelById(id, true)
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	c, ok := channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("channel #%d no longer exists", id)
	}
	return c, nil
}

func CacheGetChannelInfo(id int) (*ChannelInfo, error) {
	if !common.MemoryCacheEnabled {
		channel, err := GetChannelById(id, true)
		if err != nil {
			return nil, err
		}
		return &channel.ChannelInfo, nil
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	c, ok := channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("channel #%d no longer exists", id)
	}
	return &c.ChannelInfo, nil
}

func CacheUpdateChannelStatus(id int, status int) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	defer channelSyncLock.Unlock()
	if channel, ok := channelsIDM[id]; ok {
		channel.Status = status
	}
	if status != common.ChannelStatusEnabled {
		// delete the channel from group2model2channels
		for group, model2channels := range group2model2channels {
			for model, channels := range model2channels {
				for i, channelId := range channels {
					if channelId == id {
						// remove the channel from the slice
						group2model2channels[group][model] = append(channels[:i], channels[i+1:]...)
						break
					}
				}
			}
		}
	}
}

func CacheUpdateChannel(channel *Channel) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	if channel == nil {
		channelSyncLock.Unlock()
		return
	}

	if channelsIDM == nil {
		channelsIDM = make(map[int]*Channel)
	}
	if oldChannel, ok := channelsIDM[channel.Id]; ok {
		logger.LogDebug(nil, "CacheUpdateChannel before: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, oldChannel.ChannelInfo.MultiKeyPollingIndex)
	}
	channelsIDM[channel.Id] = channel
	if channel2advancedCustomConfig == nil {
		channel2advancedCustomConfig = make(map[int]*kitdto.AdvancedCustomConfig)
	}
	delete(channel2advancedCustomConfig, channel.Id)
	if channel.Type == constant.ChannelTypeAdvancedCustom {
		if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
			channel2advancedCustomConfig[channel.Id] = config
		}
	}
	logger.LogDebug(nil, "CacheUpdateChannel after: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, channel.ChannelInfo.MultiKeyPollingIndex)
	// Lock ordering: do NOT hold channelSyncLock while calling
	// InvalidatePricingCache. GetPricing acquires updatePricingLock first and then
	// channelSyncLock.RLock (via loadPricingAdvancedCustomConfigs); acquiring
	// updatePricingLock while holding channelSyncLock would be an AB-BA deadlock.
	channelSyncLock.Unlock()
	InvalidatePricingCache()
}
