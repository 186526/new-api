package controller

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/hookjs"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type exactWriter struct {
	gin.ResponseWriter
	key  string
	body bytes.Buffer
}

func (writer *exactWriter) Write(data []byte) (int, error) {
	count, err := writer.ResponseWriter.Write(data)
	if err != nil || count != len(data) || count > replay.ExactMaxResponse-writer.body.Len() {
		writer.key = ""
	}
	if writer.key != "" {
		writer.body.Write(data)
	}
	return count, err
}

func (writer *exactWriter) WriteString(value string) (int, error) {
	return writer.Write([]byte(value))
}

func exactCompleted(body []byte, format types.RelayFormat) bool {
	if !gjson.ValidBytes(body) {
		return false
	}
	result := gjson.ParseBytes(body)
	if !result.IsObject() || result.Get("id").Type != gjson.String || result.Get("error").Value() != nil {
		return false
	}
	if format == types.RelayFormatOpenAI {
		message := result.Get("choices.0.message")
		return result.Get("object").String() == "chat.completion" && result.Get("choices.#").Int() == 1 &&
			result.Get("choices.0.finish_reason").String() == "stop" &&
			exactObject(message, "role", "content", "refusal", "annotations") &&
			message.Get("role").String() == "assistant" && message.Get("content").Type == gjson.String &&
			message.Get("content").String() != "" && message.Get("refusal").Value() == nil && message.Get("annotations.#").Int() == 0
	}
	item := result.Get("output.0")
	return result.Get("object").String() == "response" && result.Get("status").String() == "completed" &&
		!result.Get("store").Bool() && result.Get("tools.#").Int() == 0 && result.Get("previous_response_id").Value() == nil &&
		result.Get("output.#").Int() == 1 && item.Get("role").String() == "assistant" && item.Get("type").String() == "message" &&
		item.Get("content.#").Int() == 1 && item.Get("content.0.type").String() == "output_text" &&
		item.Get("content.0.text").Type == gjson.String && item.Get("content.0.text").String() != "" &&
		item.Get("content.0.annotations.#").Int() == 0
}

func reissueExact(body []byte, format types.RelayFormat) ([]byte, error) {
	if !exactCompleted(body, format) {
		return nil, replay.ErrInvalid
	}
	fields := map[string]any{"id": "chatcmpl-" + common.GetUUID(), "created": time.Now().Unix()}
	if format == types.RelayFormatOpenAIResponses {
		fields = map[string]any{"id": "resp_" + common.GetUUID(), "created_at": time.Now().Unix(), "output.0.id": "msg_" + common.GetUUID()}
		if gjson.GetBytes(body, "completed_at").Exists() {
			fields["completed_at"] = fields["created_at"]
		}
	}
	for field, value := range fields {
		updated, err := sjson.SetBytes(body, field, value)
		if err != nil {
			return nil, err
		}
		body = updated
	}
	return body, nil
}

func (writer *exactWriter) save(ctx *gin.Context, info *relaycommon.RelayInfo) {
	if writer == nil || writer.key == "" || writer.Status() != http.StatusOK || ctx.GetBool("gateway_semantic_failure") ||
		info.StreamStatus.IncompleteEnd() || info.HasConversionError() || hookjs.HasScripts() || hookjs.HasUpstreamScripts() {
		return
	}
	quota, settled := ctx.Get("exact_settled_quota")
	if !settled || !exactCompleted(writer.body.Bytes(), info.RelayFormat) {
		return
	}
	answer := replay.ExactAnswer{Body: writer.body.Bytes(), Quota: quota.(int)}
	if err := replay.StoreExact(ctx.Request.Context(), writer.key, answer); err != nil {
		reason := "exact_storage"
		if errors.Is(err, replay.ErrCapacity) {
			reason = "exact_capacity"
		}
		appmetrics.ObserveReplay("failure", reason)
	}
}

func exactLookup(ctx *gin.Context, info *relaycommon.RelayInfo, storage common.BodyStorage) (*exactWriter, *replay.ExactAnswer) {
	policy := gatewaypolicy.Get()
	if !policy.Enabled || policy.ExactCache == nil || !slices.Contains(policy.ExactCache.Models, info.OriginModelName) ||
		info.RetryIndex > 0 || storage.Size() > replay.ExactMaxResponse || !replay.StorageAvailable() || replay.StorageClient() == nil {
		return nil, nil
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil, nil
	}
	key := exactKey(ctx, info, policy.ExactCache.Version, body)
	if key == "" {
		return nil, nil
	}
	answer, err := replay.LoadExact(ctx.Request.Context(), key)
	if errors.Is(err, replay.ErrNotFound) {
		return &exactWriter{ResponseWriter: ctx.Writer, key: key}, nil
	}
	if err != nil {
		return nil, nil
	}
	answer.Body, err = reissueExact(answer.Body, info.RelayFormat)
	if err != nil {
		return nil, nil
	}
	return nil, &answer
}

// A hit still owns the original reservation. Settle that request at zero;
// independent classifier/tool sessions retain their separate charges.
func deliverExact(ctx *gin.Context, info *relaycommon.RelayInfo, answer *replay.ExactAnswer) *types.NewAPIError {
	info.InitChannelMeta(ctx)
	if err := service.SettleBilling(ctx, info, 0); err != nil {
		return types.NewErrorWithStatusCode(common.NewMessage("Request failed"), types.ErrorCodeQueryDataError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	model.UpdateUserUsedQuotaAndRequestCount(info.UserId, 0)
	other := model.NewLogOther()
	other.SetPublic("exact_cache_hit", true)
	other.SetPublic("exact_cache_saved_quota", answer.Quota)
	model.RecordConsumeLog(ctx, info.UserId, model.RecordConsumeLogParams{
		ChannelId: info.ChannelId, ModelName: info.OriginModelName, TokenName: ctx.GetString("token_name"),
		TokenId: info.TokenId, Group: info.UsingGroup, Other: other,
	})
	ctx.Header("Content-Type", "application/json")
	ctx.Header("Cache-Control", "no-store")
	if _, err := ctx.Writer.Write(answer.Body); err != nil {
		return helper.WriteError(err)
	}
	if err := replay.RecordExactHit(ctx.Request.Context(), answer.Quota); err != nil {
		appmetrics.ObserveReplay("failure", "exact_stats")
	}
	service.MarkRequestPolicySuccess(ctx, nil)
	return nil
}
