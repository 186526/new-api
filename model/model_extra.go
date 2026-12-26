package model

func GetModelEnableGroups(modelName string) []string {
	if groups, ok := GetPricingSnapshot().enableGroups[modelName]; ok && modelName != "" {
		return groups
	}
	return []string{}
}

func GetModelQuotaTypes(modelName string) []int {
	if quota, ok := GetPricingSnapshot().quotaTypes[modelName]; ok {
		return []int{quota}
	}
	return []int{}
}
