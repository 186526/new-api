package router

import (
	"net/http"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestPluginQueryParameterAndArtifact(t *testing.T) {
	previousDB, secret, address := model.DB, common.CryptoSecret, system_setting.TaskPublicAddress
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB, common.CryptoSecret, system_setting.TaskPublicAddress = previousDB, secret, address
		require.NoError(t, sqlDB.Close())
	})
	model.DB, common.CryptoSecret, system_setting.TaskPublicAddress = db, common.GetUUID(), "https://media.example"
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	require.NoError(t, db.Create(&model.Task{TaskID: "public", Platform: "hailuo", UserId: 91, Status: model.TaskStatusSuccess, Data: []byte(`{"file_id":"internal-file","task_id":"internal-task","status":"Success"}`)}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: "other", Platform: "hailuo", UserId: 92, Status: model.TaskStatusSuccess}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: "running", Platform: "hailuo", UserId: 91, Status: model.TaskStatusInProgress}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: "empty", Platform: "hailuo", UserId: 91, Status: model.TaskStatusSuccess}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: "failed", Platform: "hailuo", UserId: 91, Status: model.TaskStatusFailure}).Error)
	plugin, found := jsplugin.DefaultRegistry.Get("hailuo")
	require.True(t, found)
	outer, registry := newPluginRouterTest(t, []*jsplugin.LoadedPlugin{plugin}, func(generation *jsplugin.RoutingGeneration, binding jsplugin.RouteBinding) []gin.HandlerFunc {
		handlers := productionPluginRouteHandlers(generation, binding)
		handlers[1] = func(ctx *gin.Context) { common.SetContextKey(ctx, constant.ContextKeyUserId, 91) }
		return handlers
	})
	outer.NoRoute((&pluginRouteDispatcher{registry: registry}).dispatch)
	url, err := service.BuildTaskArtifactContentURL("public", "video")
	require.NoError(t, err)
	status := performPluginRequest(outer, http.MethodGet, "/hailuo/v1/query/video_generation?task_id=public")
	require.Equal(t, http.StatusOK, status.Code)
	require.Equal(t, "public", gjson.Get(status.Body.String(), "file_id").String())
	require.Equal(t, "public", gjson.Get(status.Body.String(), "task_id").String())
	require.NotContains(t, status.Body.String(), "internal-")
	for query, code := range map[string]int{
		"": 400, "?file_id=": 400, "?file_id=public&file_id=other": 400,
		"?file_id=other": 404, "?file_id=missing": 404, "?file_id=running": 404,
		"?file_id=empty": 404, "?file_id=failed": 404, "?file_id=public": 200,
	} {
		recorder := performPluginRequest(outer, http.MethodGet, "/hailuo/v1/files/retrieve"+query)
		require.Equal(t, code, recorder.Code, query)
		if code == 200 {
			require.Equal(t, "public", gjson.Get(recorder.Body.String(), "file.file_id").String())
			require.Equal(t, url, gjson.Get(recorder.Body.String(), "file.download_url").String())
			require.NotContains(t, recorder.Body.String(), "internal-")
		} else {
			require.NotContains(t, recorder.Body.String(), "access=")
		}
	}
}
