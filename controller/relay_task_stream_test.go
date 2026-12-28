package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/dto"
	"github.com/186526/new-api/model"
	pluginruntime "github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/relay"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestNativeTaskStreamSettlementDatabase(t *testing.T) {
	const source = `
export const meta={apiVersion:1,key:"native-stream",name:"Native stream",version:"1.0.0",author:{name:"Test"},models:["document-model"],fetchMode:"per_task",submitResponseTypes:["json","sse"],usageSchema:{units:{type:"number",unit:"count"}}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/compile",responseType:"sse",body:ctx.requestBody};}
export function parseSubmitEvent(ctx,event,previous){
  if (event.event==="error" && previous) throw new Error("interrupted");
  return {state:JSON.parse(event.data),done:event.event!=="partial"};
}
export function parseSubmitResponse(ctx,resp){return {taskId:"vendor-job",taskData:resp.body,immediate:{status:resp.body.status}};}
export function extractUsage(){return {units:4};}
export function extractUsageOnComplete(ctx,result,body){return {units:body.units};}
export function parseTaskResult(){throw new Error("must not poll");}
export function buildQueryRequest(){throw new Error("must not poll");}
`
	plugin, err := pluginruntime.CompilePlugin(source, pluginruntime.Options{})
	require.NoError(t, err)
	const failure = "event:error\ndata:{\"status\":\"FAILURE\"}\n\n"
	const output = "data:{\"status\":\"SUCCESS\",\"units\":2}\n\n"
	for _, tc := range []struct {
		name, body string
		units      float64
	}{
		{"no billable output", failure, 0},
		{"completed", output, 2},
		{"partial delivery", "event:partial\n" + output + failure, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupImmediateTaskSettlementDatabase(t)
			withTieredBillingConfig(t, map[string]string{"document-model": "tiered_expr"}, map[string]string{"document-model": `tier("small", u("units") * 0.01)`})
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempts.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			user := model.User{Username: "native_task", AffCode: "native_aff", Quota: common.QuotaRound(20 * common.QuotaPerUnit)}
			require.NoError(t, db.Create(&user).Error)
			provider := model.Channel{Name: "native-provider", Type: constant.ChannelTypeTaskPlugin}
			require.NoError(t, db.Create(&provider).Error)
			client := taskSubmissionTestContext()
			client.Set("group", "default")
			client.Set("username", user.Username)
			client.Set("task_request", map[string]any{"model": "document-model"})
			client.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Plugin: plugin})
			client.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Plugin: plugin})
			common.SetContextKey(client, constant.ContextKeyOriginalModel, "document-model")
			common.SetContextKey(client, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(client, constant.ContextKeyChannelId, provider.Id)
			common.SetContextKey(client, constant.ContextKeyChannelType, provider.Type)
			info := taskSubmissionRelayInfo(nil)
			info.UserId, info.OriginModelName, info.UserGroup = user.Id, "document-model", "default"
			info.IsPlayground = true
			info.UserSetting.BillingPreference = "wallet_only"
			info.LockedChannel = &provider
			outcome, failure := executeTaskSubmission(client, info)
			require.Nil(t, failure)
			require.Equal(t, len(tc.body), client.Writer.Size())
			require.Equal(t, int32(1), attempts.Load())
			charge := common.QuotaRound(tc.units * 0.01 * common.QuotaPerUnit)
			require.Equal(t, charge, outcome.Result.Quota)
			var updated model.User
			require.NoError(t, db.First(&updated, user.Id).Error)
			require.Equal(t, user.Quota-charge, updated.Quota)
			var logs []model.Log
			require.NoError(t, db.Where("user_id = ?", user.Id).Find(&logs).Error)
			require.Len(t, logs, 1)
			require.Equal(t, charge, logs[0].Quota)
		})
	}
}

func TestDeliveredNativeTaskStreamSettlesOnce(t *testing.T) {
	previous := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() { common.LogConsumeEnabled = previous })
	for _, tc := range []struct {
		name       string
		migrate    bool
		reserveErr error
	}{
		{"client cancellation", true, nil},
		{"task insertion failed", false, nil},
		{"upward adjustment declined", true, errors.New("insufficient quota")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events []string
			setupTaskSubmissionDatabase(t, tc.migrate, &events)
			billing := &taskSubmissionTestBilling{events: &events, reserveErr: tc.reserveErr}
			client := taskSubmissionTestContext()
			client.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{})
			ctx, cancel := context.WithCancel(client.Request.Context())
			defer cancel()
			client.Request = client.Request.WithContext(ctx)
			info := taskSubmissionRelayInfo(billing)
			attempts := 0
			outcome, failure := executeTaskSubmissionWith(client, info, func(c *gin.Context, _ *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
				attempts++
				helper.SetEventStreamHeaders(c)
				_, err := c.Writer.WriteString("data: output\n\n")
				require.NoError(t, err)
				require.NoError(t, helper.FlushWriter(c))
				cancel()
				return &relay.TaskSubmitResult{
					UpstreamTaskID: "task_public", Platform: constant.TaskPlatform("plugin"),
					Immediate: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess},
				}, nil
			})
			require.Equal(t, 1, attempts)
			require.Equal(t, []string{"reserve", "insert", "settle"}, events)
			require.Zero(t, billing.refunds)
			require.ErrorIs(t, client.Request.Context().Err(), context.Canceled)
			if !tc.migrate {
				require.NotNil(t, failure)
				require.Equal(t, "task_insert_failed", failure.Code)
				return
			}
			require.Nil(t, failure)
			require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), outcome.Task.Status)
		})
	}
}
