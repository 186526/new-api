package controller

import (
	"net/http"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/service/replay"
	"github.com/gin-gonic/gin"
)

func exactCacheAdmin(ctx *gin.Context) bool {
	ctx.Header("Cache-Control", "no-store")
	if !common.RunsAdmin() || ctx.GetInt("role") < common.RoleRootUser {
		common.ApiErrorStatus(ctx, http.StatusForbidden, common.NewMessage("Access Forbidden"))
		return false
	}
	return true
}

func ExactCacheStats(ctx *gin.Context) {
	if !exactCacheAdmin(ctx) {
		return
	}
	stats, err := replay.ExactStats(ctx.Request.Context())
	replayReply(ctx, stats, err)
}

func ClearExactCache(ctx *gin.Context) {
	if !exactCacheAdmin(ctx) {
		return
	}
	replayReply(ctx, nil, replay.ClearExact(ctx.Request.Context()))
}
