package controller

import (
	"net/http"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/gin-gonic/gin"
)

func GetPromptCache(ctx *gin.Context) {
	end := time.Now().Truncate(time.Hour).Add(time.Hour).Unix()
	filters := model.PromptCacheFilter{Start: end - 86400, End: end}
	if ctx.ShouldBindQuery(&filters) != nil || filters.Start <= 0 || filters.End <= filters.Start || filters.End-filters.Start > 31*86400 {
		common.ApiErrorT(ctx, "Invalid parameters")
		return
	}
	if ctx.GetInt("id") <= 0 {
		ctx.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	if ctx.GetInt("role") < common.RoleAdminUser {
		filters.UserID = ctx.GetInt("id")
	}
	rows, err := model.PromptCacheHours(ctx.Request.Context(), filters)
	if err != nil {
		common.ApiError(ctx, err)
		return
	}
	common.ApiSuccess(ctx, rows)
}
