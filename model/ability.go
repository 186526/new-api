package model

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/dto"
	"github.com/186526/new-api/setting/ratio_setting"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Ability struct {
	Group     string  `json:"group" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string  `json:"model" gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int     `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool    `json:"enabled"`
	Priority  *int64  `json:"priority" gorm:"bigint;default:0;index"`
	Weight    uint    `json:"weight" gorm:"default:0;index"`
	Tag       *string `json:"tag" gorm:"index"`
}

type AbilityWithChannel struct {
	Ability
	ChannelType int `json:"channel_type"`
}

func GetAllEnableAbilityWithChannels() ([]AbilityWithChannel, error) {
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type").
		Joins("left join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ?", true).
		Scan(&abilities).Error
	return abilities, err
}

func GetGroupEnabledModels(group string) []string {
	if group == "" {
		return nil
	}
	var models []string
	err := DB.Model(&Ability{}).Where(map[string]any{"group": group, "enabled": true}).
		Distinct("model").Pluck("model", &models).Error
	if err != nil {
		common.SysError(common.LogText("failed to load enabled group models: %s", err.Error()))
	}
	return models
}

func GetEnabledModelsForGroups(groups []string) []string {
	groups = lo.Uniq(lo.Without(groups, ""))
	if len(groups) == 1 {
		return GetGroupEnabledModels(groups[0])
	}
	models := make([]string, 0)
	seen := make(map[string]struct{})
	for batch := range slices.Chunk(groups, listQueryBatchSize) {
		var rows []struct{ Model string }
		groupColumn := DB.Statement.Quote(clause.Column{Table: "abilities", Name: "group"})
		query := joinOrderedList(DB.Model(&Ability{}), groupColumn, batch)
		err := query.Select("DISTINCT requested.list_position, abilities.model").
			Where("abilities.enabled = ?", true).Find(&rows).Error
		if err != nil {
			common.SysError(common.LogText("failed to load enabled group models: %s", err.Error()))
			continue
		}
		for _, row := range rows {
			if _, exists := seen[row.Model]; !exists {
				seen[row.Model] = struct{}{}
				models = append(models, row.Model)
			}
		}
	}
	return models
}

// IsModelConfiguredForGroups checks enabled and disabled channel abilities for
// the requested model and its routing name. It reports whether the model is
// configured; without a database it cannot answer and returns an error, so
// the caller keeps the capacity error it would have answered with.
func IsModelConfiguredForGroups(groups []string, modelName string) (bool, error) {
	if DB == nil {
		return false, errors.New("database not initialised")
	}
	names := []string{modelName}
	if normalized := ratio_setting.RoutingMatchModelName(modelName); normalized != "" && normalized != modelName {
		names = append(names, normalized)
	}
	var ability Ability
	result := DB.Select("channel_id").Where(map[string]any{"group": groups, "model": names}).Limit(1).Find(&ability)
	return result.RowsAffected > 0, result.Error
}

func GetEnabledModels() []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where("enabled = ?", true).Distinct("model").Pluck("model", &models)
	return models
}

func GetAllEnableAbilities() []Ability {
	var abilities []Ability
	DB.Find(&abilities, "enabled = ?", true)
	return abilities
}

func getPriority(group string, model string, retry int) (int, error) {

	var priorities []int
	err := DB.Model(&Ability{}).
		Select("DISTINCT(priority)").
		Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true).
		Order("priority DESC").              // 按优先级降序排序
		Pluck("priority", &priorities).Error // Pluck用于将查询的结果直接扫描到一个切片中

	if err != nil {
		// 处理错误
		return 0, err
	}

	if len(priorities) == 0 {
		// 如果没有查询到优先级，则返回错误
		return 0, errors.New("database consistency is broken")
	}

	// 确定要使用的优先级
	var priorityToUse int
	if retry >= len(priorities) {
		// 如果重试次数大于优先级数，则使用最小的优先级
		priorityToUse = priorities[len(priorities)-1]
	} else {
		priorityToUse = priorities[retry]
	}
	return priorityToUse, nil
}

func getChannelQuery(group string, model string, retry int) (*gorm.DB, error) {
	maxPrioritySubQuery := DB.Model(&Ability{}).Select("MAX(priority)").Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true)
	channelQuery := DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = (?)", group, model, true, maxPrioritySubQuery)
	if retry != 0 {
		priority, err := getPriority(group, model, retry)
		if err != nil {
			return nil, err
		} else {
			channelQuery = DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = ?", group, model, true, priority)
		}
	}

	return channelQuery, nil
}

type ChannelRouteAbility struct {
	Channel  *Channel
	Model    string
	Priority int64
	Weight   uint
}

func (ability Ability) ChannelRoute(channel *Channel, memory bool) ChannelRouteAbility {
	route := ChannelRouteAbility{Channel: channel, Model: ability.Model, Weight: ability.Weight}
	if memory {
		route.Priority, route.Weight = channel.GetPriority(), uint(channel.GetWeight())
	} else if ability.Priority != nil {
		route.Priority = *ability.Priority
	}
	return route
}

func databaseChannelRouteAbilities(group string, models []string) ([]ChannelRouteAbility, error) {
	var abilities []Ability
	err := DB.Where(clause.Eq{Column: clause.Column{Name: "group"}, Value: group}).
		Where("model IN ? and enabled = ?", models, true).
		Order("priority DESC, weight DESC").Find(&abilities).Error
	if err != nil || len(abilities) == 0 {
		return nil, err
	}
	ids := lo.Uniq(lo.Map(abilities, func(ability Ability, _ int) int { return ability.ChannelId }))
	channels, err := GetChannelsByIds(ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]*Channel, len(channels))
	for _, channel := range channels {
		byID[channel.Id] = channel
	}
	routes := make([]ChannelRouteAbility, 0, len(abilities))
	for _, ability := range abilities {
		if channel := byID[ability.ChannelId]; channel != nil {
			routes = append(routes, ability.ChannelRoute(channel, false))
		}
	}
	return routes, nil
}

func GetChannel(
	group string,
	model string,
	retry int,
	filters []dto.ChannelFilter,
	accept ...func(*Channel) bool,
) (*Channel, error) {
	return ChannelWeighting(nil).chooseDatabase(group, model, retry, filters, accept...)
}

func (weighting ChannelWeighting) chooseDatabase(group, model string, retry int, filters []dto.ChannelFilter, accept ...func(*Channel) bool) (*Channel, error) {
	var candidates map[int]*Channel
	eligible := func(name string) ([]Ability, error) {
		var abilities []Ability
		err := DB.Where(clause.Eq{Column: clause.Column{Name: "group"}, Value: group}).
			Where("model = ? and enabled = ?", name, true).
			Order("priority DESC, weight DESC").Find(&abilities).Error
		if err != nil {
			return nil, err
		}
		abilities, candidates = filterAbilityCandidates(abilities, model, filters)
		if len(accept) == 0 || len(abilities) == 0 {
			return abilities, nil
		}
		ids := lo.Map(abilities, func(ability Ability, _ int) int { return ability.ChannelId })
		channels, err := GetChannelsByIds(ids)
		if err != nil {
			return nil, err
		}
		accepted := make(map[int]bool, len(channels))
		for _, channel := range channels {
			accepted[channel.Id] = acceptsChannel(channel, accept)
		}
		return lo.Filter(abilities, func(ability Ability, _ int) bool { return accepted[ability.ChannelId] }), nil
	}
	abilities, err := eligible(model)
	if err != nil {
		return nil, err
	}
	if normalized := ratio_setting.RoutingMatchModelName(model); len(abilities) == 0 && normalized != "" && normalized != model {
		abilities, err = eligible(normalized)
		if err != nil {
			return nil, err
		}
	}
	if len(abilities) > 0 {
		priorities := make([]int64, 0)
		seen := make(map[int64]bool)
		for _, ability := range abilities {
			priority := int64(0)
			if ability.Priority != nil {
				priority = *ability.Priority
			}
			if !seen[priority] {
				seen[priority] = true
				priorities = append(priorities, priority)
			}
		}
		sort.Slice(priorities, func(i, j int) bool { return priorities[i] > priorities[j] })
		if retry >= len(priorities) {
			retry = len(priorities) - 1
		}
		targetPriority := priorities[retry]
		abilities = lo.Filter(abilities, func(ability Ability, _ int) bool {
			return ability.Priority == nil && targetPriority == 0 || ability.Priority != nil && *ability.Priority == targetPriority
		})
	}
	if len(abilities) == 0 {
		return nil, nil
	}
	routes := make([]ChannelRouteAbility, len(abilities))
	for index, ability := range abilities {
		routes[index] = ability.ChannelRoute(candidates[ability.ChannelId], false)
	}
	selected := weighting.draw(routes, false)
	if selected < 0 {
		return nil, nil
	}
	channel := Channel{Id: abilities[selected].ChannelId}
	err = DB.First(&channel, "id = ?", channel.Id).Error
	return &channel, err
}

// filterAbilitiesByConstraints applies the same ChannelSatisfiesFilters
// predicate used by the memory-cache path. A failed channel lookup fails
// closed when a task-plugin identity is required and fails open otherwise.
func filterAbilitiesByConstraints(abilities []Ability, modelName string, filters []dto.ChannelFilter) []Ability {
	filtered, _ := filterAbilityCandidates(abilities, modelName, filters)
	return filtered
}

func filterAbilityCandidates(abilities []Ability, modelName string, filters []dto.ChannelFilter) ([]Ability, map[int]*Channel) {
	if len(abilities) == 0 {
		return nil, nil
	}

	channelIds := make([]int, 0, len(abilities))
	seen := make(map[int]struct{}, len(abilities))
	for _, ability := range abilities {
		if _, ok := seen[ability.ChannelId]; ok {
			continue
		}
		seen[ability.ChannelId] = struct{}{}
		channelIds = append(channelIds, ability.ChannelId)
	}

	var channels []*Channel
	if err := DB.Where("id IN ?", channelIds).Find(&channels).Error; err != nil {
		if identityFilterRequiresKey(filters) {
			return nil, nil
		}
		return abilities, nil
	}

	channelsByID := make(map[int]*Channel, len(channels))
	for _, channel := range channels {
		channelsByID[channel.Id] = channel
	}

	filtered := make([]Ability, 0, len(abilities))
	for _, ability := range abilities {
		channel := channelsByID[ability.ChannelId]
		if ok, _ := ChannelSatisfiesFilters(channel, modelName, filters); ok {
			filtered = append(filtered, ability)
		}
	}
	return filtered, channelsByID
}

func identityFilterRequiresKey(filters []dto.ChannelFilter) bool {
	for _, filter := range filters {
		if filter.Kind == dto.FilterTaskPluginIdentity && filter.TaskPluginKey != "" {
			return true
		}
	}
	return false
}

func (channel *Channel) AddAbilities(tx *gorm.DB) error {
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range groups_ {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}
	if len(abilities) == 0 {
		return nil
	}
	// choose DB or provided tx
	useDB := DB
	if tx != nil {
		useDB = tx
	}
	for _, chunk := range lo.Chunk(abilities, 50) {
		err := useDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
		if err != nil {
			return err
		}
	}
	return nil
}

func (channel *Channel) DeleteAbilities() error {
	return DB.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
}

// UpdateAbilities updates abilities of this channel.
// Make sure the channel is completed before calling this function.
func (channel *Channel) UpdateAbilities(tx *gorm.DB) error {
	isNewTx := false
	// 如果没有传入事务，创建新的事务
	if tx == nil {
		tx = DB.Begin()
		if tx.Error != nil {
			return tx.Error
		}
		isNewTx = true
		defer func() {
			if r := recover(); r != nil {
				tx.Rollback()
			}
		}()
	}

	// First delete all abilities of this channel
	err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
	if err != nil {
		if isNewTx {
			tx.Rollback()
		}
		return err
	}

	// Then add new abilities
	models_ := channel.GetModels()
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range groups_ {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}

	if len(abilities) > 0 {
		for _, chunk := range lo.Chunk(abilities, 50) {
			err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
			if err != nil {
				if isNewTx {
					tx.Rollback()
				}
				return err
			}
		}
	}

	// 如果是新创建的事务，需要提交
	if isNewTx {
		return tx.Commit().Error
	}

	return nil
}

func UpdateAbilityStatus(channelId int, status bool) error {
	return DB.Model(&Ability{}).Where("channel_id = ?", channelId).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityStatusByTag(tag string, status bool) error {
	return DB.Model(&Ability{}).Where("tag = ?", tag).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityByTag(tag string, newTag *string, priority *int64, weight *uint) error {
	ability := Ability{}
	if newTag != nil {
		ability.Tag = newTag
	}
	if priority != nil {
		ability.Priority = priority
	}
	if weight != nil {
		ability.Weight = *weight
	}
	return DB.Model(&Ability{}).Where("tag = ?", tag).Updates(ability).Error
}

var fixLock = sync.Mutex{}

func FixAbility() (int, int, error) {
	lock := fixLock.TryLock()
	if !lock {
		return 0, 0, common.NewMessage("A repair task is already running. Please try again later")
	}
	defer fixLock.Unlock()

	// truncate abilities table
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		err := DB.Exec("DELETE FROM abilities").Error
		if err != nil {
			common.SysLog(common.LogText("Delete abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	} else {
		err := DB.Exec("TRUNCATE TABLE abilities").Error
		if err != nil {
			common.SysLog(common.LogText("Truncate abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	}
	var channels []*Channel
	// Find all channels
	err := DB.Model(&Channel{}).Find(&channels).Error
	if err != nil {
		return 0, 0, err
	}
	if len(channels) == 0 {
		return 0, 0, nil
	}
	successCount := 0
	failCount := 0
	for _, chunk := range lo.Chunk(channels, 50) {
		ids := lo.Map(chunk, func(c *Channel, _ int) int { return c.Id })
		// Delete all abilities of this channel
		err = DB.Where("channel_id IN ?", ids).Delete(&Ability{}).Error
		if err != nil {
			common.SysLog(common.LogText("Delete abilities failed: %s", err.Error()))
			failCount += len(chunk)
			continue
		}
		// Then add new abilities
		for _, channel := range chunk {
			err = channel.AddAbilities(nil)
			if err != nil {
				common.SysLog(common.LogText("Add abilities for channel %d failed: %s", channel.Id, err.Error()))
				failCount++
			} else {
				successCount++
			}
		}
	}
	InitChannelCache()
	return successCount, failCount, nil
}

// EnabledGroupsForModel retains the requested group order for automatic routing.
func EnabledGroupsForModel(ctx context.Context, groups []string, name string) ([]string, error) {
	var enabled []string
	err := DB.WithContext(ctx).Model(&Ability{}).Where(commonGroupCol+" IN ? AND model = ? AND enabled = ?", groups, name, true).Distinct(commonGroupCol).Pluck("group", &enabled).Error
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(enabled))
	for _, group := range groups {
		if slices.Contains(enabled, group) {
			result = append(result, group)
		}
	}
	return result, nil
}
