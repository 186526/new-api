package controller

import (
	"context"
	"github.com/186526/new-api/common"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
	"time"
)

func RollingBudget(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	read, cancel := context.WithTimeout(ctx.Request.Context(), 3*time.Second)
	defer cancel()
	report, err := service.ReadBudgetReport(read)
	if err != nil {
		common.ApiError(ctx, err)
		return
	}
	common.ApiSuccess(ctx, report)
}
