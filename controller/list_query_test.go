package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func countListQueries(t *testing.T, db *gorm.DB, table string) func() int {
	t.Helper()
	count := 0
	const callback = "test:list_queries"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if !tx.DryRun && (table == "" || tx.Statement.Table == table) {
			count++
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
	return func() int { return count }
}

func TestChannelTagQueryCount(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 11, Name: "z", Tag: new("a"), Type: 1, Group: "one", Key: "omit"},
		{Id: 12, Name: "y", Tag: new("a"), Type: 1, Group: "one,two"},
		{Id: 13, Name: "x", Tag: new("b"), Type: 1, Group: "one"},
		{Id: 14, Name: "w", Tag: new("c"), Type: 1, Group: "one"},
		{Id: 15, Name: "v", Tag: new("c"), Type: 2, Group: "one"},
		{Id: 16, Name: "u", Tag: new("c"), Type: 1, Group: "two"},
		{Id: 17, Name: "t", Tag: new("a"), Type: 1, Group: "one", Status: common.ChannelStatusManuallyDisabled},
	}).Error)
	for _, test := range []struct {
		name    string
		handler gin.HandlerFunc
		queries int
		total   int
		ids     []int
	}{
		{"list", GetAllChannels, 4, 3, []int{12, 11, 13}},
		{"search", SearchChannels, 2, 4, []int{12, 11}},
	} {
		t.Run(test.name, func(t *testing.T) {
			count := countListQueries(t, db, "")
			var response struct {
				Success bool
				Data    struct {
					Items  []model.Channel
					Total  int
					Counts map[int]int `json:"type_counts"`
				}
			}
			path := "/api/channel?tag_mode=true&group=one&type=1&status=enabled&page_size=2&sort_by=name&sort_order=asc"
			modelManagementRequest(t, test.handler, http.MethodGet, path, nil, &response)
			require.True(t, response.Success)
			require.Equal(t, test.total, response.Data.Total)
			require.Equal(t, map[int]int{1: 4, 2: 1}, response.Data.Counts)
			var ids []int
			for _, item := range response.Data.Items {
				require.Empty(t, item.Key)
				ids = append(ids, item.Id)
			}
			require.Equal(t, test.ids, ids)
			require.Equal(t, test.queries, count())
		})
	}
}

func TestAutomaticGroupQueryCount(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "z", Model: "first", ChannelId: 1, Enabled: true},
		{Group: "z", Model: "first", ChannelId: 2, Enabled: true},
		{Group: "a", Model: "second", ChannelId: 3, Enabled: true},
		{Group: "a", Model: "first", ChannelId: 3, Enabled: true},
		{Group: "a", Model: "disabled", ChannelId: 3, Enabled: false},
		{Group: "", Model: "empty", ChannelId: 3, Enabled: true},
	}).Error)
	count := countListQueries(t, db, "")
	require.Empty(t, service.GetGroupsEnabledModels([]string{""}))
	require.Zero(t, count())
	require.Equal(t, []string{"first", "second"}, service.GetGroupsEnabledModels([]string{"z", "", "a", "z"}))
	require.Equal(t, 1, count())
}

func TestTaskUsernameQueryCount(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.Create(&[]model.User{
		{Id: 1, Username: "alice", AffCode: "a"}, {Id: 2, Username: "bob", AffCode: "b"}, {Id: 3, Username: "deleted", AffCode: "c"},
	}).Error)
	require.NoError(t, db.Delete(&model.User{}, 3).Error)
	tasks := []*model.Task{{UserId: 2}, {UserId: 1}, {UserId: 2}, {UserId: 3}, {UserId: 4}}
	count := countListQueries(t, db, "")
	view := tasksToDto(tasks, false, common.RoleCommonUser)
	require.Zero(t, count())
	require.Empty(t, view[0].Username)
	view = tasksToDto(tasks, true, common.RoleAdminUser)
	for index, name := range []string{"bob", "alice", "bob", "", ""} {
		require.Equal(t, name, view[index].Username)
	}
	require.Equal(t, 1, count())
}

func TestChannelModelConfigurationQueryCount(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.Create(&model.Model{ModelName: "test-a"}).Error)
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 11, Models: "test-a,test-b,test-b", Type: 1, Status: common.ChannelStatusEnabled},
		{Id: 12, Models: "test-b", Type: 1, Status: common.ChannelStatusManuallyDisabled},
	}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "one", Model: "test-b", ChannelId: 11, Enabled: true}).Error)
	model.RefreshPricing()
	t.Cleanup(model.InvalidatePricingCache)
	count := countListQueries(t, db, "channels")
	var response struct {
		Success bool
		Data    struct {
			Items []model.Model
			Total int
		}
	}
	modelManagementRequest(t, GetAllModelsMeta, http.MethodGet, "/api/models?include_channel_models=true", nil, &response)
	require.True(t, response.Success)
	require.Equal(t, 2, response.Data.Total)
	require.Len(t, response.Data.Items, 2)
	require.Equal(t, 1, response.Data.Items[0].ConfiguredChannelCount)
	require.Equal(t, model.ModelSquareUnavailable, response.Data.Items[0].SquareState)
	require.Equal(t, 2, response.Data.Items[1].ConfiguredChannelCount)
	require.Equal(t, model.ModelSquareVisible, response.Data.Items[1].SquareState)
	require.Len(t, response.Data.Items[1].BoundChannels, 1)
	require.Equal(t, 1, count())
}
