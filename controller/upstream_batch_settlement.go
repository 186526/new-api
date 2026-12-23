package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	appmodel "github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/batchsettle"
	"github.com/QuantumNous/new-api/service/batchusage"
	"github.com/QuantumNous/new-api/service/upstreamobject"
	"github.com/QuantumNous/new-api/setting/batch_settlement_setting"

	"github.com/gin-gonic/gin"
)

// A forwarded POST /v1/batches is answered asynchronously, so the retry loop's
// billing session cannot stay open for it. The submission is priced from the
// head of the batch's input file and reserved before the write reaches the
// upstream; the batch id and the reservation are tracked, and the settlement
// loop reads the output file once the batch ends. Exactly one consume log is
// written, when the batch ends.
type batchSubmission struct {
	channel *appmodel.Channel
	info    *relaycommon.RelayInfo
	body    []byte
}

// batchSettlementTracked says whether the gateway charges a batch itself. A
// batch is only tracked when Redis keeps the record and the operator left
// settlement on.
func batchSettlementTracked() bool {
	return common.RDB != nil && batch_settlement_setting.Get().SettleEnabled
}

// prechargeBatch reserves the estimate of the batch and tracks it. A failure
// answers the refusal the caller reads; the batch is then not sent.
func prechargeBatch(c *gin.Context, submission batchSubmission, wrappedID string) *types.NewAPIError {
	if !batchSettlementTracked() || submission.info == nil {
		return nil
	}
	header, err := submission.inputHeader(c)
	if err != nil {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("the batch input file could not be read for billing: %w", err),
			types.ErrorCodeReadRequestBodyFailed,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	reservationQuota := batchReservationQuota(submission.info, header)
	record := batchsettle.Record{
		BatchID:         wrappedID,
		ChannelID:       submission.channel.Id,
		UserID:          submission.info.UserId,
		TokenID:         submission.info.TokenId,
		TokenKey:        submission.info.TokenKey,
		Group:           submission.info.UsingGroup,
		Model:           firstModel(header),
		Endpoint:        header.Endpoint,
		PrechargedQuota: reservationQuota,
		CreatedAt:       time.Now(),
		RequestCount:    header.RequestCount,
	}
	if err := batchsettle.Track(c.Request.Context(), record); err != nil {
		return types.NewError(err, types.ErrorCodeQueryDataError)
	}
	if reservationQuota > 0 {
		if err := appmodel.DecreaseTokenQuota(record.TokenID, record.TokenKey, reservationQuota); err != nil {
			_ = batchsettle.Remove(c.Request.Context(), record.BatchID)
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		appmodel.UpdateUserUsedQuota(record.UserID, reservationQuota)
	}
	return nil
}

// batchReservationQuota prices the smallest request of every model the input
// file names, once per request line. A model without a price contributes the
// operator's per-request default, so a batch is never admitted for nothing.
// The head is read up to one MiB, so a larger file reserves at least its head.
func batchReservationQuota(info *relaycommon.RelayInfo, header batchusage.InputHeader) int {
	perModel := make(map[string]int, len(header.Models))
	total := 0
	lines := header.RequestCount
	if lines <= 0 {
		lines = 1
	}
	for _, modelName := range header.Models {
		quota, ok := batchModelOneRequestQuota(info, modelName)
		if !ok {
			quota = common.QuotaFromFloat(batch_settlement_setting.Get().PrechargePerRequest)
		}
		perModel[modelName] = quota
		total += quota
	}
	if len(header.Models) == 0 {
		return common.QuotaFromFloat(batch_settlement_setting.Get().PrechargePerRequest) * lines
	}
	// The head does not say which model each counted line used, so the lines
	// beyond the distinct models are charged at the cheapest priced model.
	cheapest := 0
	for _, quota := range perModel {
		if cheapest == 0 || quota < cheapest {
			cheapest = quota
		}
	}
	if lines > len(perModel) {
		total += cheapest * (lines - len(perModel))
	}
	return total
}

// batchModelOneRequestQuota prices one request of the model with no prompt and
// no completion, the smallest charge its pricing expression produces.
func batchModelOneRequestQuota(info *relaycommon.RelayInfo, modelName string) (int, bool) {
	previousName, previousBilling := info.OriginModelName, info.BillingModelName
	info.OriginModelName = modelName
	info.BillingModelName = ""
	priceData, err := helper.ModelPriceHelper(nil, info, 0, &types.TokenCountMeta{})
	info.OriginModelName, info.BillingModelName = previousName, previousBilling
	if err != nil || priceData.FreeModel {
		return 0, false
	}
	return priceData.QuotaToPreConsume, priceData.QuotaToPreConsume > 0
}

func firstModel(header batchusage.InputHeader) string {
	if len(header.Models) == 0 {
		return ""
	}
	return header.Models[0]
}

// inputHeader fetches the batch input file from the same channel and reads its
// first request lines.
func (submission batchSubmission) inputHeader(c *gin.Context) (batchusage.InputHeader, error) {
	var create struct {
		InputFileID string `json:"input_file_id"`
	}
	if err := common.Unmarshal(submission.body, &create); err != nil || create.InputFileID == "" {
		return batchusage.InputHeader{}, fmt.Errorf("input_file_id is missing")
	}
	answer, apiErr := sendUpstreamProxy(c, submission.channel, http.MethodGet, upstreamObjectPath("files", create.InputFileID, "content"), nil, "")
	if apiErr != nil {
		return batchusage.InputHeader{}, fmt.Errorf("input file: %s", apiErr.Error())
	}
	defer service.CloseResponseBodyGracefully(answer)
	if answer.StatusCode != http.StatusOK {
		return batchusage.InputHeader{}, fmt.Errorf("input file answered %d", answer.StatusCode)
	}
	return batchusage.Header(io.LimitReader(answer.Body, 1<<20))
}

// settleTrackedBatch is the loop's record hook: it writes the one consume log
// of the batch and returns the part of the reservation that has to go back.
// SettleTrackedBatch is the settlement loop's record hook.
func SettleTrackedBatch(ctx context.Context, record batchsettle.Record, result batchsettle.SettlementResult) error {
	other := appmodel.NewLogOther()
	other.SetPublic("batch", map[string]any{
		"id":                record.BatchID,
		"passed":            result.Passed,
		"passes":            result.PassCount,
		"prompt_tokens":     result.PromptTokens,
		"completion_tokens": result.CompletionTokens,
		"precharged_quota":  record.PrechargedQuota,
		"refunded_quota":    result.RefundQuota,
		"additional_quota":  result.AdditionalQuota,
		"unbilled":          result.Unbilled,
	})
	if result.RefundQuota > 0 {
		if err := appmodel.IncreaseTokenQuota(record.TokenID, record.TokenKey, result.RefundQuota); err != nil {
			return err
		}
		appmodel.UpdateUserUsedQuota(record.UserID, -result.RefundQuota)
	}
	// The batch is settled from its output, which can cost more than the
	// reservation made from the input file's head. The part above the
	// reservation is debited here, where the wallet and the token still name
	// the caller; a debt is recorded rather than dropped when the wallet falls
	// short, since the upstream work has already been done.
	if result.AdditionalQuota > 0 {
		if err := appmodel.DecreaseUserQuota(record.UserID, result.AdditionalQuota, true); err != nil {
			return err
		}
		if err := appmodel.DecreaseTokenQuota(record.TokenID, record.TokenKey, result.AdditionalQuota); err != nil {
			return err
		}
		appmodel.UpdateUserUsedQuota(record.UserID, result.AdditionalQuota)
	}
	appmodel.RecordBatchConsumeLog(record, result, other)
	return nil
}

// fetchBatchOutput reads the output file of a batch that ended. A batch that is
// still running answers an error so its record stays for a later pass; a batch
// that ended without an output file answers an empty reader, which settles as
// unbilled and returns the reservation.
// FetchBatchOutput is the settlement loop's fetch hook.
func FetchBatchOutput(ctx context.Context, record batchsettle.Record) (io.ReadCloser, error) {
	channel, err := appmodel.GetChannelById(record.ChannelID, true)
	if err != nil || channel == nil {
		return nil, fmt.Errorf("channel %d no longer exists", record.ChannelID)
	}
	c, _ := gin.CreateTestContext(nil)
	c.Request, _ = http.NewRequestWithContext(ctx, http.MethodGet, "/v1/batches", nil)
	status, outputFileID, err := batchStatus(c, channel, record.BatchID)
	if err != nil {
		return nil, err
	}
	switch status {
	case "completed", "failed", "expired", "cancelled", "canceled":
	default:
		return nil, fmt.Errorf("batch %s is %s", record.BatchID, status)
	}
	if outputFileID == "" {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	answer, apiErr := sendUpstreamProxy(c, channel, http.MethodGet, upstreamObjectPath("files", outputFileID, "content"), nil, "")
	if apiErr != nil {
		return nil, fmt.Errorf("output file: %s", apiErr.Error())
	}
	if answer.StatusCode != http.StatusOK {
		service.CloseResponseBodyGracefully(answer)
		return nil, fmt.Errorf("output file answered %d", answer.StatusCode)
	}
	return answer.Body, nil
}

// batchStatus reads the terminal status and output file id of a batch.
func batchStatus(c *gin.Context, channel *appmodel.Channel, batchID string) (string, string, error) {
	answer, apiErr := sendUpstreamProxy(c, channel, http.MethodGet, upstreamObjectPath("batches", batchID), nil, "")
	if apiErr != nil {
		return "", "", fmt.Errorf("batch status: %s", apiErr.Error())
	}
	defer service.CloseResponseBodyGracefully(answer)
	if answer.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("batch status answered %d", answer.StatusCode)
	}
	var batch struct {
		Status       string `json:"status"`
		OutputFileID string `json:"output_file_id"`
	}
	if err := common.DecodeJson(answer.Body, &batch); err != nil {
		return "", "", err
	}
	return batch.Status, batch.OutputFileID, nil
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

// priceBatchOutputUsage is the pricing hook of the settlement loop: it prices
// one output line of a batch from the same billing expression a single request
// would use. A model whose price cannot be computed keeps the reservation for
// that line, because there is no evidence of a smaller charge.
// PriceBatchOutputUsage is the settlement loop's pricing hook.
func PriceBatchOutputUsage(_ context.Context, record batchsettle.Record, modelName string, usage *dto.Usage) (int, error) {
	info := &relaycommon.RelayInfo{
		OriginModelName: modelName,
		UsingGroup:      record.Group,
		UserGroup:       record.Group,
	}
	priceData, err := helper.ModelPriceHelper(nil, info, usage.PromptTokens, &types.TokenCountMeta{})
	if err != nil {
		return 0, err
	}
	if priceData.FreeModel {
		return 0, nil
	}
	if priceData.UsePrice {
		// A per-request price charges the same whatever the output says.
		return priceData.QuotaToPreConsume, nil
	}
	cost := float64(usage.PromptTokens)*priceData.ModelRatio +
		float64(usage.CompletionTokens)*priceData.ModelRatio*priceData.CompletionRatio
	cost *= priceData.GroupRatioInfo.GroupRatio
	cost = priceData.ApplyOtherRatiosToFloat(cost)
	return common.QuotaFromFloat(cost), nil
}
