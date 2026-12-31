package controller

import (
	"encoding/json"
	"errors"
	"github.com/186526/new-api/relaykit/ir"
	"net/http"
	"strconv"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relay"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relay/requestplugin"
	"github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

func relayDecision(c *gin.Context, format types.RelayFormat) {
	defer requestplugin.Report(c)
	if failure := requestplugin.Ingress(c, format); failure != nil {
		writeRelayErrorFrame(c, nil, format, failure)
		return
	}
	request, err := helper.GetAndValidateSystemOneRequest(c)
	if err != nil {
		status := 400
		if common.IsRequestBodyTooLargeError(err) {
			status = 413
		}
		writeRelayErrorFrame(c, nil, format, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, status))
		return
	}
	result, failure := relay.ExecuteDecision(c, string(format), request.RawBody, "", false)
	if failure != nil {
		service.RecordRequestPolicyTermination(c, failure)
		writeRelayErrorFrame(c, nil, format, failure)
		return
	}
	if quota, ok := c.Get("exact_settled_quota"); ok {
		c.Header("X-Decision-Quota", common.Interface2String(quota))
	}
	c.Data(200, "application/json; charset=utf-8", result)
}

func PreviewDecision(c *gin.Context) {
	var input struct {
		Protocol string          `json:"protocol"`
		Target   string          `json:"target"`
		Request  json.RawMessage `json:"request"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<20)
	if err := c.ShouldBindJSON(&input); err != nil {
		common.ApiError(c, err)
		return
	}
	req, err := decision.Parse(input.Protocol, input.Request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	conversion, err := decision.Convert(req, decision.DecisionCapabilities{Protocol: input.Target, Model: req.Model})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	_, media, err := ir.DecisionHookBody(input.Request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"body": json.RawMessage(conversion.Body), "diagnostics": conversion.Diagnostics, "unresolved_media": media.HasRemote()})
}

func ConvertTypeSafeChannel(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	var req struct {
		Confirm bool `json:"confirm"`
		Restore bool `json:"restore"`
	}
	if err != nil || id <= 0 || c.ShouldBindJSON(&req) != nil || !req.Confirm {
		common.ApiError(c, errors.New("confirmation required"))
		return
	}
	if err = model.ConvertTypeSafeChannel(id, req.Restore); err != nil {
		c.JSON(400, gin.H{"success": false, "message": err.Error()})
		return
	}
	model.InitChannelCache()
	model.InvalidatePricingCache()
	recordManageAudit(c, "channel.typesafe", map[string]any{"id": id, "restore": req.Restore})
	common.ApiSuccess(c, gin.H{"id": id})
}
