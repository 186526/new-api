package model

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPricingAdvancedCustomQueryCount(t *testing.T) {
	resetPricingEndpointTestTables(t)
	common.MemoryCacheEnabled = false
	settings := pricingEndpointAdvancedCustomConfig(dto.AdvancedCustomRoute{
		IncomingPath: "/v1/chat/completions", UpstreamPath: "/v1/chat/completions",
	})
	for id := 1; id <= 3; id++ {
		insertPricingEndpointChannel(t, id, constant.ChannelTypeAdvancedCustom, settings)
		insertPricingEndpointAbility(t, id, fmt.Sprintf("test-%d", id))
	}
	count := 0
	const callback = "test:pricing_channel_queries"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "channels" && !tx.DryRun {
			count++
		}
	}))
	t.Cleanup(func() { require.NoError(t, DB.Callback().Query().Remove(callback)) })
	prices := GetPricing()
	require.Len(t, prices, 3)
	for _, price := range prices {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, price.SupportedEndpointTypes)
	}
	require.Equal(t, 1, count)
}

func TestPricingSnapshotConcurrentRefresh(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 1, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 1, "catalog-test")
	require.NoError(t, DB.Create(&Vendor{Id: 1, Name: "test-vendor"}).Error)
	require.NoError(t, DB.Create(&Model{
		ModelName: "catalog-test", VendorID: 1, Description: "/old", Endpoints: `{"custom":"/old"}`,
	}).Error)
	first := GetPricingSnapshot()
	require.Len(t, first.Prices(), 1)
	require.NoError(t, DB.Model(&Model{}).Where("model_name = ?", "catalog-test").
		Updates(map[string]any{"description": "/new", "endpoints": `{"custom":"/new"}`}).Error)
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(func() {
			for range 30 {
				view := GetPricingSnapshot()
				if len(view.prices) != 1 || len(view.vendors) != 1 {
					t.Error("incomplete catalog during refresh")
					return
				}
				price := view.prices[0]
				if price.VendorID != view.vendors[0].ID || view.endpoints["custom"].Path != price.Description ||
					len(view.enableGroups[price.ModelName]) != 1 || len(view.EndpointTypes(price.ModelName)) == 0 {
					t.Error("inconsistent catalog during refresh")
					return
				}
			}
		})
	}
	workers.Go(func() {
		for range 10 {
			InvalidatePricingCache()
			RefreshPricing()
		}
	})
	workers.Wait()
	require.Equal(t, "/old", first.SupportedEndpoints()["custom"].Path)
	require.Equal(t, "/new", GetPricingSnapshot().SupportedEndpoints()["custom"].Path)
}

func TestPricingSnapshotKeepsLastCompleteCatalog(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 1, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 1, "catalog-test")
	original := GetPricingSnapshot()
	require.Len(t, original.prices, 1)
	require.NoError(t, DB.Exec("DELETE FROM abilities").Error)
	const callback = "test:fail_vendor_query"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "vendors" {
			tx.AddError(errors.New("vendor data unavailable"))
		}
	}))
	InvalidatePricingCache()
	stale := GetPricingSnapshot()
	require.NoError(t, DB.Callback().Query().Remove(callback))
	require.Equal(t, original.prices, stale.prices)
	require.False(t, stale.fresh())
	refreshed := GetPricingSnapshot()
	require.Empty(t, refreshed.prices)
	require.Same(t, refreshed, GetPricingSnapshot())
}

func TestPricingAdvancedCustomBadSettingsAreReadOnly(t *testing.T) {
	resetPricingEndpointTestTables(t)
	common.MemoryCacheEnabled = false
	insertPricingEndpointChannel(t, 1, constant.ChannelTypeAdvancedCustom, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 1, "catalog-test")
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 1).Update("settings", "{").Error)
	require.Len(t, GetPricing(), 1)
	var saved Channel
	require.NoError(t, DB.First(&saved, 1).Error)
	require.Equal(t, "{", saved.OtherSettings)
	require.Equal(t, "channel-1", saved.Name)
}
