package controller

import (
	"github.com/186526/new-api/common"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetTrafficExperiments(ctx *gin.Context) {
	common.ApiSuccess(ctx, service.TrafficReports(ctx.Request.Context()))
}
