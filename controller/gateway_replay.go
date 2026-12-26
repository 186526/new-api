package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/replay"
	"github.com/gin-gonic/gin"
)

func replayAdmin(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	if !common.RunsAdmin() || c.GetInt("role") < common.RoleAdminUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Access Forbidden"))
		return false
	}
	return true
}

func replayReply(c *gin.Context, value any, err error) {
	if err == nil {
		common.ApiSuccess(c, value)
		return
	}
	status, message := http.StatusServiceUnavailable, "Request failed"
	switch {
	case errors.Is(err, replay.ErrInvalid):
		status, message = http.StatusBadRequest, "Invalid parameters"
	case errors.Is(err, replay.ErrNotFound):
		status, message = http.StatusNotFound, "Content not found."
	case errors.Is(err, replay.ErrDisabled):
		status, message = http.StatusForbidden, "Replay disabled"
	case errors.Is(err, replay.ErrBusy):
		status, message = http.StatusTooManyRequests, "Too many requests"
	case errors.Is(err, replay.ErrBudget):
		status, message = http.StatusConflict, "Replay budget unavailable"
	}
	common.ApiErrorStatus(c, status, common.NewMessage(message))
}

func ListGatewayReplays(c *gin.Context) {
	if !replayAdmin(c) {
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil {
		replayReply(c, nil, replay.ErrInvalid)
		return
	}
	items, err := replay.List(c.Request.Context(), limit)
	replayReply(c, gin.H{"items": items}, err)
}

func GetGatewayReplay(c *gin.Context) {
	if !replayAdmin(c) {
		return
	}
	snap, err := replay.Load(c.Request.Context(), c.Param("id"))
	replayReply(c, snap, err)
}

func StartGatewayReplay(c *gin.Context) {
	if !replayAdmin(c) {
		return
	}
	var request replay.RunRequest
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
		replayReply(c, nil, replay.ErrInvalid)
		return
	}
	run, err := replay.Start(c.Request.Context(), request, gatewayReplayHost{})
	replayReply(c, run, err)
}

func GetGatewayRun(c *gin.Context) {
	if !replayAdmin(c) {
		return
	}
	run, err := replay.GetRun(c.Request.Context(), c.Param("id"))
	replayReply(c, run, err)
}

func StopGatewayRun(c *gin.Context) {
	if !replayAdmin(c) {
		return
	}
	run, err := replay.Stop(c.Request.Context(), c.Param("id"))
	replayReply(c, run, err)
}
