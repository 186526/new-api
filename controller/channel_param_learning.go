package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relay"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func GetChannelParamLearning(ctx *gin.Context) {
	channelParamLearning(ctx, relay.ChannelParamLearning)
}

func ClearChannelParamLearning(ctx *gin.Context) {
	channelParamLearning(ctx, relay.ClearChannelParamLearning)
}

func channelParamLearning[T any](ctx *gin.Context, action func(context.Context, int, string) (T, error)) {
	channelID, err := strconv.Atoi(ctx.Param("id"))
	modelName := strings.TrimSpace(ctx.Query("model"))
	if err != nil || channelID <= 0 || modelName == "" || len(modelName) > 512 {
		common.ApiErrorT(ctx, "Invalid parameters")
		return
	}
	if _, err := model.GetChannelById(channelID, false); errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiErrorStatus(ctx, http.StatusNotFound, common.NewMessage("Channel does not exist"))
		return
	} else if err != nil {
		common.ApiErrorStatus(ctx, http.StatusInternalServerError, common.NewMessage("Operation failed"))
		return
	}
	callCtx, cancel := context.WithTimeout(ctx.Request.Context(), 2*time.Second)
	defer cancel()
	result, err := action(callCtx, channelID, modelName)
	if err != nil {
		common.ApiErrorStatus(ctx, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	common.ApiSuccess(ctx, result)
}
