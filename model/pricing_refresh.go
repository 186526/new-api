package model

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

type pricingSnapshot struct {
	refreshedAt   time.Time
	prices        []Pricing
	vendors       []PricingVendor
	endpoints     map[string]common.EndpointInfo
	endpointTypes map[string][]constant.EndpointType
	enableGroups  map[string][]string
	quotaTypes    map[string]int
}

var (
	publishedPricing  atomic.Pointer[pricingSnapshot]
	updatePricingLock sync.Mutex
)

func (snapshot *pricingSnapshot) fresh() bool {
	return snapshot != nil && time.Since(snapshot.refreshedAt) < time.Minute
}

// GetPricingSnapshot pins a single catalog generation for the caller. Views
// returned by a snapshot share its backing data and must be treated as read-only.
func GetPricingSnapshot() *pricingSnapshot {
	if current := publishedPricing.Load(); current.fresh() {
		return current
	}
	updatePricingLock.Lock()
	defer updatePricingLock.Unlock()
	if current := publishedPricing.Load(); current.fresh() {
		return current
	}
	return refreshPricingLocked()
}

func RefreshPricing() {
	updatePricingLock.Lock()
	defer updatePricingLock.Unlock()
	refreshPricingLocked()
}

func refreshPricingLocked() *pricingSnapshot {
	snapshot, err := buildPricingSnapshot()
	if err != nil {
		common.SysError(common.LogText("failed to refresh pricing: %s", err.Error()))
		if current := publishedPricing.Load(); current != nil {
			return current
		}
		return &pricingSnapshot{}
	}
	snapshot.refreshedAt = time.Now()
	publishedPricing.Store(snapshot)
	return snapshot
}

func InvalidatePricingCache() {
	updatePricingLock.Lock()
	defer updatePricingLock.Unlock()
	// Keep the last complete generation available if the next refresh fails.
	if current := publishedPricing.Load(); current != nil && !current.refreshedAt.IsZero() {
		expired := *current
		expired.refreshedAt = time.Time{}
		publishedPricing.Store(&expired)
	}
}

func (snapshot *pricingSnapshot) Prices() []Pricing {
	return snapshot.prices
}

func (snapshot *pricingSnapshot) Vendors() []PricingVendor {
	return snapshot.vendors
}

func (snapshot *pricingSnapshot) SupportedEndpoints() map[string]common.EndpointInfo {
	return snapshot.endpoints
}

func (snapshot *pricingSnapshot) EndpointTypes(model string) []constant.EndpointType {
	if endpoints, ok := snapshot.endpointTypes[model]; ok && model != "" {
		return endpoints
	}
	return []constant.EndpointType{}
}

func GetPricing() []Pricing {
	return GetPricingSnapshot().Prices()
}

func GetVendors() []PricingVendor {
	return GetPricingSnapshot().Vendors()
}

func GetSupportedEndpointMap() map[string]common.EndpointInfo {
	return GetPricingSnapshot().SupportedEndpoints()
}

func GetModelSupportEndpointTypes(model string) []constant.EndpointType {
	return GetPricingSnapshot().EndpointTypes(model)
}
