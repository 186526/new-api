package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/middleware"
	appmodel "github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/billingexpr"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/batchsettle"
	"github.com/186526/new-api/service/batchusage"
	"github.com/186526/new-api/service/gatewaybudget"
	"github.com/186526/new-api/service/upstreamobject"
	"github.com/186526/new-api/setting/batch_settlement_setting"

	"github.com/gin-gonic/gin"
)

// A batch is reserved before POST, then settled by an admin worker.
type batchSubmission struct {
	channel     *appmodel.Channel
	info        *relaycommon.RelayInfo
	body        []byte
	inputFileID string
}

// prechargeBatch is retained for submissions with accounting disabled. Only
// the session tracker needs the accepted identifier in that mode.
func prechargeBatch(ctx *gin.Context, submission batchSubmission, wrappedID string) *types.NewAPIError {
	service.BindSessionUsage(ctx, submission.info)
	if identity := submission.info.SessionAttribution; identity != nil {
		trackSessionBatch(identity, submission.channel.Id, wrappedID)
	}
	return nil
}

func batchReservationQuota(info *relaycommon.RelayInfo, header batchusage.InputHeader) int {
	record, err := priceBatchInput(info, header)
	if err != nil {
		return 0
	}
	return record.PrechargedQuota
}

func priceBatchInput(info *relaycommon.RelayInfo, header batchusage.InputHeader) (batchsettle.Record, error) {
	fallback, err := batch_settlement_setting.Get().FallbackQuota()
	if err != nil {
		return batchsettle.Record{}, err
	}
	record := batchsettle.Record{UserID: info.UserId, TokenID: info.TokenId, Session: info.SessionAttribution, Group: info.UsingGroup, Model: firstModel(header), Endpoint: header.Endpoint, RequestCount: header.RequestCount, CreatedAt: time.Now(), Fallback: &fallback, FreeModels: map[string]bool{}}
	for _, name := range header.Models {
		estimate := &relaycommon.RelayInfo{OriginModelName: name, UsingGroup: info.UsingGroup, UserGroup: info.UserGroup, UserId: info.UserId, UserSetting: info.UserSetting}
		price, err := helper.ModelPriceHelper(&gin.Context{Request: &http.Request{Header: http.Header{}}}, estimate, 0, &types.TokenCountMeta{})
		if err != nil && helper.HasPriceOrRatioEntry(estimate.GetBillingModelName()) {
			return record, err
		}
		amount := price.QuotaToPreConsume
		snapshot := estimate.TieredBillingSnapshot
		if price.FreeModel || snapshot != nil && snapshot.EstimatedBillingUnit == billingexpr.BillingUnitRequest && snapshot.EstimatedFixedPrice != nil && *snapshot.EstimatedFixedPrice == 0 {
			record.FreeModels[name] = true
		} else if amount == 0 {
			amount = fallback
		}
		count := header.Counts[name]
		if len(header.Models) == 1 && count == 0 {
			count = max(1, header.RequestCount)
		}
		if amount < 0 || count <= 0 || amount > (common.MaxQuota-record.PrechargedQuota)/count {
			return record, errors.New("batch reservation exceeds limit")
		}
		record.PrechargedQuota += amount * count
	}
	return record, nil
}

func firstModel(header batchusage.InputHeader) string {
	if len(header.Models) == 0 {
		return ""
	}
	return header.Models[0]
}

func (submission *batchSubmission) prepare(ctx *gin.Context) (*appmodel.BatchOperation, error) {
	service.BindSessionUsage(ctx, submission.info)
	header, err := submission.inputHeader(ctx)
	if err != nil {
		return nil, err
	}
	token, err := appmodel.GetTokenByIds(submission.info.TokenId, submission.info.UserId)
	if err != nil {
		return nil, err
	}
	models, err := appmodel.BatchModels(ctx.Request.Context(), submission.channel.Id, submission.info.UsingGroup)
	if err != nil {
		return nil, err
	}
	limits := token.GetModelLimitsMap()
	for _, name := range header.Models {
		if token.ModelLimitsEnabled && !middleware.TokenModelLimitAllows(limits, name) || !middleware.TokenModelLimitAllows(models, name) {
			return nil, errBatchPermission
		}
	}
	scope := service.BatchGatewayScope(ctx, submission.info)
	if !batch_settlement_setting.Get().SettleEnabled {
		if scope.Limits != (gatewaybudget.Limits{}) {
			return nil, gatewaybudget.ErrUnavailable
		}
		return nil, nil
	}
	record, err := priceBatchInput(submission.info, header)
	if err != nil {
		return nil, err
	}
	record.ChannelID = submission.channel.Id
	record.InputFileID = submission.inputFileID
	if key := ctx.GetHeader("Idempotency-Key"); key != "" {
		record.OperationID = common.GenerateHMAC(fmt.Sprintf("batch:%d:%d:%s", record.UserID, record.TokenID, key))
	}
	return appmodel.ReserveBatch(ctx.Request.Context(), record, scope)
}

var errBatchPermission = errors.New("batch access denied")

func (submission *batchSubmission) inputHeader(ctx *gin.Context) (batchusage.InputHeader, error) {
	var envelope map[string]json.RawMessage
	var fileID, endpoint string
	if common.Unmarshal(submission.body, &envelope) != nil || common.Unmarshal(envelope["input_file_id"], &fileID) != nil || common.Unmarshal(envelope["endpoint"], &endpoint) != nil || !batchObjectID.MatchString(fileID) {
		return batchusage.InputHeader{}, errors.New("invalid batch input")
	}
	file, err := appmodel.OwnedBatchFile(ctx.Request.Context(), fileID, submission.info.UserId)
	if err != nil || file.ChannelID != submission.channel.Id {
		return batchusage.InputHeader{}, errBatchPermission
	}
	path := upstreamObjectPath("files", fileID)
	submission.inputFileID = strings.TrimPrefix(path, "/v1/files/")
	envelope["input_file_id"], err = common.Marshal(submission.inputFileID)
	if err != nil {
		return batchusage.InputHeader{}, err
	}
	submission.body, err = common.Marshal(envelope)
	if err != nil {
		return batchusage.InputHeader{}, err
	}
	answer, apiErr := sendUpstreamProxy(ctx, submission.channel, http.MethodGet, path+"/content", nil, "")
	if apiErr != nil {
		return batchusage.InputHeader{}, apiErr
	}
	defer service.CloseResponseBodyGracefully(answer)
	if answer.StatusCode != http.StatusOK {
		return batchusage.InputHeader{}, fmt.Errorf("input file answered %d", answer.StatusCode)
	}
	return batchusage.ValidateInput(answer.Body, endpoint)
}

// Legacy jobs carry no durable wallet receipt. Never replay a possibly
// partial debit just because the old Redis claim has expired.
func SettleTrackedBatch(ctx context.Context, record batchsettle.Record, result batchsettle.SettlementResult) error {
	return appmodel.ReviewLegacyBatch(ctx, record, result)
}

var errBatchStillRunning = errors.New("batch is still running")

type batchOutput struct {
	io.ReadCloser
	completed *int
}

// FetchBatchOutput is the settlement loop's fetch hook.
func FetchBatchOutput(ctx context.Context, record batchsettle.Record) (io.ReadCloser, error) {
	channel, err := appmodel.GetChannelById(record.ChannelID, true)
	if err != nil || channel == nil {
		return nil, fmt.Errorf("channel %d no longer exists", record.ChannelID)
	}
	c, _ := gin.CreateTestContext(nil)
	c.Request, err = http.NewRequestWithContext(ctx, http.MethodGet, "/v1/batches", http.NoBody)
	if err != nil {
		return nil, err
	}
	report, err := batchStatus(c, channel, record.BatchID)
	if err != nil {
		return nil, err
	}
	if record.InputFileID != "" && report.InputFileID != "" && record.InputFileID != report.InputFileID {
		return nil, appmodel.ErrQuotaReviewInvalid
	}
	switch report.Status {
	case "completed", "failed", "expired", "cancelled", "canceled":
	default:
		return nil, errBatchStillRunning
	}
	if record.RequestCount > 0 && !report.consistent(record.RequestCount) {
		return nil, appmodel.ErrQuotaReviewInvalid
	}
	outputFileID := report.OutputFileID
	if outputFileID == "" {
		return batchOutput{ReadCloser: io.NopCloser(bytes.NewReader(nil)), completed: report.Counts.Completed}, nil
	}
	if !batchObjectID.MatchString(outputFileID) {
		return nil, appmodel.ErrQuotaReviewInvalid
	}
	answer, apiErr := sendUpstreamProxy(c, channel, http.MethodGet, upstreamObjectPath("files", outputFileID, "content"), nil, "")
	if apiErr != nil {
		return nil, fmt.Errorf("output file: %s", apiErr.Error())
	}
	if answer.StatusCode != http.StatusOK {
		service.CloseResponseBodyGracefully(answer)
		return nil, fmt.Errorf("output file answered %d", answer.StatusCode)
	}
	return batchOutput{ReadCloser: answer.Body, completed: report.Counts.Completed}, nil
}

type batchReport struct {
	Counts struct {
		Completed *int `json:"completed"`
		Total     *int `json:"total"`
		Failed    *int `json:"failed"`
	} `json:"request_counts"`
	Status       string `json:"status"`
	OutputFileID string `json:"output_file_id"`
	InputFileID  string `json:"input_file_id"`
}

func (report batchReport) consistent(requests int) bool {
	counts := report.Counts
	if counts.Total != nil && *counts.Total != requests {
		return false
	}
	remaining := requests
	if counts.Failed != nil {
		if *counts.Failed < 0 || *counts.Failed > requests {
			return false
		}
		remaining -= *counts.Failed
	}
	if counts.Completed == nil {
		return true
	}
	if *counts.Completed < 0 || *counts.Completed > remaining {
		return false
	}
	return report.Status != "completed" || counts.Failed == nil || *counts.Completed == remaining
}

func batchStatus(c *gin.Context, channel *appmodel.Channel, batchID string) (batchReport, error) {
	answer, apiErr := sendUpstreamProxy(c, channel, http.MethodGet, upstreamObjectPath("batches", batchID), nil, "")
	if apiErr != nil {
		return batchReport{}, fmt.Errorf("batch status: %s", apiErr.Error())
	}
	defer service.CloseResponseBodyGracefully(answer)
	if answer.StatusCode != http.StatusOK {
		return batchReport{}, fmt.Errorf("batch status answered %d", answer.StatusCode)
	}
	var report batchReport
	err := common.DecodeJson(io.LimitReader(answer.Body, 8<<20), &report)
	return report, err
}

// upstreamObjectPath is the channel-relative path of one object, with the
// channel prefix of a wrapped id dropped.
func upstreamObjectPath(surface string, wrappedID string, rest ...string) string {
	_, path, resolved := upstreamobject.Resolve("/v1/" + surface + "/" + wrappedID)
	if !resolved {
		path = "/v1/" + surface + "/" + wrappedID
	}
	for _, segment := range rest {
		path += "/" + segment
	}
	return path
}
