package model

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
)

type PricingPluginVariant struct {
	PluginKey            string                               `json:"plugin_key"`
	PluginName           string                               `json:"plugin_name"`
	Icon                 string                               `json:"icon,omitempty"`
	BillingExpr          string                               `json:"billing_expr"`
	BillingMode          string                               `json:"billing_mode"`
	BillingUsageSchema   map[string]jsplugin.UsageFieldSchema `json:"billing_usage_schema"`
	BillingUsageExamples []jsplugin.UsageExample              `json:"billing_usage_examples,omitempty"`
}

type Pricing struct {
	BillingPluginVariants  []PricingPluginVariant               `json:"billing_plugin_variants,omitempty"`
	ModelName              string                               `json:"model_name"`
	Description            string                               `json:"description,omitempty"`
	Icon                   string                               `json:"icon,omitempty"`
	Tags                   string                               `json:"tags,omitempty"`
	VendorID               int                                  `json:"vendor_id,omitempty"`
	QuotaType              int                                  `json:"quota_type"`
	ModelRatio             float64                              `json:"model_ratio"`
	ModelPrice             float64                              `json:"model_price"`
	OwnerBy                string                               `json:"owner_by"`
	CompletionRatio        float64                              `json:"completion_ratio"`
	CacheRatio             *float64                             `json:"cache_ratio,omitempty"`
	CreateCacheRatio       *float64                             `json:"create_cache_ratio,omitempty"`
	ImageRatio             *float64                             `json:"image_ratio,omitempty"`
	AudioRatio             *float64                             `json:"audio_ratio,omitempty"`
	AudioCompletionRatio   *float64                             `json:"audio_completion_ratio,omitempty"`
	EnableGroup            []string                             `json:"enable_groups"`
	SupportedEndpointTypes []constant.EndpointType              `json:"supported_endpoint_types"`
	BillingMode            string                               `json:"billing_mode,omitempty"`
	BillingExpr            string                               `json:"billing_expr,omitempty"`
	BillingUsageSchema     map[string]jsplugin.UsageFieldSchema `json:"billing_usage_schema,omitempty"`
	BillingUsageExamples   []jsplugin.UsageExample              `json:"billing_usage_examples,omitempty"`
	PricingVersion         string                               `json:"pricing_version,omitempty"`
}

type PricingVendor struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
}

func buildPricingSnapshot() (*pricingSnapshot, error) {
	abilities, err := GetAllEnableAbilityWithChannels()
	if err != nil {
		return nil, fmt.Errorf("abilities: %w", err)
	}
	var records []Model
	if err := DB.Find(&records).Error; err != nil {
		return nil, fmt.Errorf("model metadata: %w", err)
	}
	var vendors []Vendor
	if err := DB.Find(&vendors).Error; err != nil {
		return nil, fmt.Errorf("vendors: %w", err)
	}
	configs, err := loadPricingAdvancedCustomConfigs(abilities)
	if err != nil {
		return nil, fmt.Errorf("advanced custom settings: %w", err)
	}
	groups := make(map[string]*types.Set[string])
	for _, ability := range abilities {
		if groups[ability.Model] == nil {
			groups[ability.Model] = types.NewSet[string]()
		}
		groups[ability.Model].Add(ability.Group)
	}
	metadata := resolveModelMetadata(records, slices.Collect(maps.Keys(groups)))
	vendorMap := make(map[int]*Vendor, len(vendors))
	for index := range vendors {
		vendorMap[vendors[index].Id] = &vendors[index]
	}
	initDefaultVendorMapping(metadata, vendorMap, abilities)
	snapshot := &pricingSnapshot{vendors: make([]PricingVendor, 0, len(vendorMap))}
	for _, vendor := range vendorMap {
		snapshot.vendors = append(snapshot.vendors, PricingVendor{
			ID: vendor.Id, Name: vendor.Name, Description: vendor.Description, Icon: vendor.Icon,
		})
	}
	snapshot.buildEndpoints(abilities, configs, metadata)
	snapshot.buildPrices(groups, metadata)
	return snapshot, nil
}

func (snapshot *pricingSnapshot) buildPrices(groups map[string]*types.Set[string], metadata map[string]*Model) {
	snapshot.prices = make([]Pricing, 0, len(groups))
	snapshot.enableGroups = make(map[string][]string, len(groups))
	snapshot.quotaTypes = make(map[string]int, len(groups))
	generation := jsplugin.DefaultRegistry.Generation()
	for name, enabled := range groups {
		meta := metadata[name]
		if meta.Status != 1 {
			continue
		}
		price := Pricing{
			ModelName:              name,
			EnableGroup:            enabled.Items(),
			SupportedEndpointTypes: snapshot.endpointTypes[name],
			Description:            meta.Description,
			Icon:                   meta.Icon,
			Tags:                   meta.Tags,
			VendorID:               meta.VendorID,
		}
		price.fillRatios()
		price.fillBilling(generation)
		snapshot.prices = append(snapshot.prices, price)
		snapshot.enableGroups[name] = price.EnableGroup
		snapshot.quotaTypes[name] = price.QuotaType
	}
	if len(snapshot.prices) > 0 {
		snapshot.prices[0].PricingVersion = "5a90f2b86c08bd983a9a2e6d66c255f4eaef9c4bc934386d2b6ae84ef0ff1f1f"
	}
}

func (pricing *Pricing) fillRatios() {
	model := pricing.ModelName
	modelPrice, findPrice := ratio_setting.GetModelPrice(model, false)
	if findPrice {
		pricing.ModelPrice = modelPrice
		pricing.QuotaType = 1
	} else {
		modelRatio, _, _ := ratio_setting.GetModelRatio(model)
		pricing.ModelRatio = modelRatio
		pricing.CompletionRatio = ratio_setting.GetCompletionRatio(model)
		pricing.QuotaType = 0
	}
	if cacheRatio, ok := ratio_setting.GetCacheRatio(model); ok {
		pricing.CacheRatio = &cacheRatio
	}
	if createCacheRatio, ok := ratio_setting.GetCreateCacheRatio(model); ok {
		pricing.CreateCacheRatio = &createCacheRatio
	}
	if imageRatio, ok := ratio_setting.GetImageRatio(model); ok {
		pricing.ImageRatio = &imageRatio
	}
	if ratio_setting.ContainsAudioRatio(model) {
		audioRatio := ratio_setting.GetAudioRatio(model)
		pricing.AudioRatio = &audioRatio
	}
	if ratio_setting.ContainsAudioCompletionRatio(model) {
		audioCompletionRatio := ratio_setting.GetAudioCompletionRatio(model)
		pricing.AudioCompletionRatio = &audioCompletionRatio
	}
}

func (pricing *Pricing) fillBilling(generation *jsplugin.RoutingGeneration) {
	name := pricing.ModelName
	target, resolved := ResolveTaskModelAlias(generation, name)
	billingName := name
	if billing_setting.GetBillingMode(name) != billing_setting.BillingModeTieredExpr && resolved && target.Declared != "" {
		billingName = target.Declared
	}
	if mode := billing_setting.GetBillingMode(billingName); mode == billing_setting.BillingModeTieredExpr {
		if expr, ok := billing_setting.GetBillingExpr(billingName); ok && strings.TrimSpace(expr) != "" {
			pricing.BillingMode = mode
			pricing.BillingExpr = expr
		}
	}
	usageName := name
	plugin, found := generation.GetByModel(name)
	if !found && resolved {
		plugin, found = generation.Get(target.PluginKey)
		usageName = target.Declared
	}
	if found && plugin != nil {
		schema, examples := plugin.Meta.UsageForModel(usageName)
		pricing.BillingUsageSchema = jsplugin.CloneUsageSchema(schema)
		pricing.BillingUsageExamples = jsplugin.CloneUsageExamples(examples)
	}
	pricing.fillPluginVariants(generation)
}

func (pricing *Pricing) fillPluginVariants(pluginGeneration *jsplugin.RoutingGeneration) {
	model := pricing.ModelName
	providers := pluginGeneration.PluginsByModel(model)
	hasProviderOverride := false
	for _, provider := range providers {
		if _, configured := billing_setting.GetPluginBillingExpr(provider.Meta.Key, model); configured {
			hasProviderOverride = true
			break
		}
	}
	if hasProviderOverride || (len(providers) >= 2 && pricing.BillingMode == billing_setting.BillingModeTieredExpr) {
		for _, provider := range providers {
			schema, examples := provider.Meta.UsageForModel(model)
			if schema == nil {
				schema = map[string]jsplugin.UsageFieldSchema{}
			}
			expression, hasExpression := billing_setting.ResolveTaskBillingExpr(provider.Meta.Key, model, "")
			mode := billing_setting.BillingModeRatio
			if hasExpression || billing_setting.GetBillingMode(model) == billing_setting.BillingModeTieredExpr {
				mode = billing_setting.BillingModeTieredExpr
			}
			if mode == billing_setting.BillingModeTieredExpr && !billing_setting.TaskExprCompatible(expression, schema) {
				expression = ""
			}
			pricing.BillingPluginVariants = append(pricing.BillingPluginVariants, PricingPluginVariant{
				PluginKey: provider.Meta.Key, PluginName: provider.Meta.Name, Icon: provider.Meta.Icon,
				BillingExpr: expression, BillingMode: mode,
				BillingUsageSchema: jsplugin.CloneUsageSchema(schema), BillingUsageExamples: jsplugin.CloneUsageExamples(examples),
			})
		}
	}
}
