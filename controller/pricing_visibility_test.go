package controller

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	perfmetrics "github.com/186526/new-api/pkg/perf_metrics"
	"github.com/186526/new-api/setting"
	"github.com/186526/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func modelSquareData[T any](t *testing.T, handler gin.HandlerFunc, path, userGroup string) T {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
	if userGroup != "" {
		common.SetContextKey(ctx, constant.ContextKeyUserGroup, userGroup)
	}
	handler(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool `json:"success"`
		Data    T    `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	return response.Data
}

func TestModelSquareGroupVisibility(t *testing.T) {
	originalGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})

	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			// Metrics merge persisted rows with in-memory samples from other
			// relay tests, so this fixture needs its own group names.
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"square-public":"Public"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"square-public":1,"square-internal":2}`))
			require.NoError(t, db.Create(&[]model.Ability{
				{Model: "shared", Group: "square-public", ChannelId: 1, Enabled: true},
				{Model: "shared", Group: "square-internal", ChannelId: 1, Enabled: true},
				{Model: "private-only", Group: "square-internal", ChannelId: 1, Enabled: true},
				{Model: "wildcard", Group: "all", ChannelId: 1, Enabled: true},
				{Model: "wildcard", Group: "square-internal", ChannelId: 1, Enabled: true},
			}).Error)
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)

			guest := pricingByModelName(modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", ""))
			assert.Equal(t, []string{"square-public"}, guest["shared"].EnableGroup)
			assert.Equal(t, []string{"all"}, guest["wildcard"].EnableGroup)
			assert.NotContains(t, guest, "private-only")
			member := pricingByModelName(modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", "square-internal"))
			assert.ElementsMatch(t, []string{"square-public", "square-internal"}, member["shared"].EnableGroup)
			assert.Equal(t, []string{"square-internal"}, member["private-only"].EnableGroup)

			require.NoError(t, db.AutoMigrate(&model.PerfMetric{}, &model.QuotaRefundReceipt{}, &model.PerfMetricDistributionRow{}))
			ts := time.Now().Add(-time.Hour).Unix()
			require.NoError(t, db.Create(&[]model.PerfMetric{
				{ModelName: "shared", Group: "square-public", BucketTs: ts, RequestCount: 1, SuccessCount: 1, Observation: model.PerfMetricObservation{ToolRequests: 1}},
				{ModelName: "shared", Group: "square-internal", BucketTs: ts, RequestCount: 1},
				{ModelName: "private-only", Group: "square-internal", BucketTs: ts, RequestCount: 1},
			}).Error)
			const detailPath = "/api/perf-metrics?model=shared"
			const summaryPath = "/api/perf-metrics/summary?recent_model=private-only"
			detail := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "")
			require.Len(t, detail.Groups, 1)
			assert.Equal(t, "square-public", detail.Groups[0].Group)
			denied := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=square-internal", "")
			assert.Empty(t, denied.Groups)
			summary := modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "")
			require.Len(t, summary.Models, 1)
			assert.Equal(t, "shared", summary.Models[0].ModelName)
			assert.Equal(t, 100.0, summary.Models[0].SuccessRate)
			assert.NotContains(t, summary.RecentSuccessSeries, "private-only")
			assert.Nil(t, summary.RequestObservations)
			allowed := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=square-internal", "square-internal")
			require.Len(t, allowed.Groups, 1)
			assert.Equal(t, "square-internal", allowed.Groups[0].Group)

			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{}`))
			assert.Empty(t, modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", ""))
			assert.Empty(t, modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "").Groups)
			assert.Empty(t, modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "").Models)
			dashboard := modelSquareData[perfmetrics.SummaryAllResult](t, GetDashboardPerfMetricsSummary, "/api/data/perf-metrics/summary", "")
			assert.Len(t, dashboard.Models, 2)
			require.NotNil(t, dashboard.RequestObservations)
			assert.Equal(t, int64(1), dashboard.RequestObservations.ToolRequests)
			require.NotNil(t, dashboard.Summary)
			assert.Equal(t, 33.33, dashboard.Summary.SuccessRate)
		})
	}
}

func TestPricingSnapshotConcurrentReaders(t *testing.T) {
	prices := []model.Pricing{{ModelName: "shared", EnableGroup: []string{"square-public", "square-internal"}}}
	var readers sync.WaitGroup
	for range 16 {
		for _, group := range []string{"square-public", "square-internal"} {
			readers.Go(func() {
				visible := filterPricingByUsableGroups(prices, map[string]string{group: "access"})
				if assert.Len(t, visible, 1) {
					assert.Equal(t, []string{group}, visible[0].EnableGroup)
				}
			})
		}
	}
	readers.Wait()
	assert.Equal(t, []string{"square-public", "square-internal"}, prices[0].EnableGroup)
}
