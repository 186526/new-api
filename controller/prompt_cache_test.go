package controller

import (
	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestPromptCacheOwnerIsolation(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.PromptCacheEvent{}))
	saved := 12.5
	event := model.PromptCacheEvent{EventKey: "one", HourStart: 3600, UserID: 1, TokenID: 2, ChannelID: 3, UseGroup: "g", ModelName: "m", InputTokens: 100, ReadTokens: 40, Write5m: 5, SavedQuota: &saved}
	require.NoError(t, event.Record(t.Context()))
	require.NoError(t, event.Record(t.Context()))
	event.EventKey, event.UserID, event.SavedQuota = "two", 2, nil
	require.NoError(t, event.Record(t.Context()))
	for _, role := range []int{common.RoleCommonUser, common.RoleAdminUser} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		query := "/api/data/prompt-cache?start_timestamp=3600&end_timestamp=7200&model=m&channel_id=3&group=g&token_id=2"
		if role == common.RoleCommonUser {
			query += "&user_id=2"
		}
		ctx.Request = httptest.NewRequest("GET", query, nil)
		ctx.Set("id", 1)
		ctx.Set("role", role)
		GetPromptCache(ctx)
		var result struct {
			Success bool
			Data    []model.PromptCacheHour
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
		require.True(t, result.Success, recorder.Body.String())
		require.Len(t, result.Data, 1)
		row := result.Data[0]
		require.Equal(t, .4, *row.HitRate)
		if role == common.RoleCommonUser {
			require.EqualValues(t, 1, row.Requests)
			require.EqualValues(t, 5, row.Write5m)
			require.Equal(t, saved, *row.SavedQuota)
		} else {
			require.EqualValues(t, 2, row.Requests)
			require.Nil(t, row.SavedQuota)
		}
	}
}
