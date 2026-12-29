package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/gatewaybudget"
	"github.com/186526/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// BillingSession — 统一计费会话
// ---------------------------------------------------------------------------

// BillingSession 封装单次请求的预扣费/结算/退款生命周期。
// 实现 relaycommon.BillingSettler 接口。
type BillingSession struct {
	dubias           *DubiasObservation
	relayInfo        *relaycommon.RelayInfo
	budget           *gatewayHold
	funding          FundingSource
	preConsumedQuota int    // 实际预扣额度（信任用户可能为 0）
	tokenConsumed    int    // 令牌额度实际扣减量
	extraReserved    int    // 发送前补充预扣的额度（订阅退款时需要单独回滚）
	trusted          bool   // 是否命中信任额度旁路
	fundingSettled   bool   // funding.Settle 已成功，资金来源已提交
	settled          bool   // Settle 全部完成（资金 + 令牌）
	refunded         bool   // Refund 已调用
	lang             string // 请求声明的语言，为空表示未声明
	sqlDebit         *model.SQLQuotaDebit
	sqlSubscription  *model.SQLSubscriptionDebit
	mu               sync.Mutex
}

func (s *BillingSession) Settle(actualQuota int) (result error) {
	var receipt sessionSettlement
	defer func() { receipt.record("settle") }()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled {
		return nil
	}
	if s.refunded {
		return model.ErrQuotaOperationDecided
	}
	defer func() {
		if !s.settled {
			return
		}
		if s.dubias != nil {
			applied := actualQuota
			if s.relayInfo.BillingSource == BillingSourceSubscription {
				applied = s.preConsumedQuota + int(s.relayInfo.SubscriptionPostDelta)
			}
			s.dubias.settlement(s.relayInfo, applied)
		}
		receipt = settledSession(s.relayInfo, actualQuota)
		if receipt.identity != nil && s.relayInfo.BillingSource == BillingSourceSubscription {
			receipt.quota = int64(s.preConsumedQuota) + s.relayInfo.SubscriptionPostDelta
		}
	}()
	if s.budget != nil {
		if s.budget.decided && actualQuota != s.budget.actual {
			return gatewaybudget.ErrConflict
		}
		actualQuota = s.boundCharge(actualQuota)
		if actualQuota > 0 && s.funding == nil {
			return gatewaybudget.ErrConflict
		}
		if actualQuota > s.preConsumedQuota {
			if err := s.budget.reservation.Verify(actualQuota); err != nil {
				// No new debit is authorized. Retire the unused hold even if
				// the response writer never calls Settle again.
				if errors.Is(err, gatewaybudget.ErrUnavailable) {
					s.budget.finish(s.preConsumedQuota)
				}
				return err
			}
		}
		defer func() {
			if s.settled {
				result = errors.Join(result, s.budget.finish(actualQuota))
			}
		}()
	}
	if s.sqlSubscription != nil {
		applied, err := s.sqlSubscription.Settle(actualQuota)
		if err != nil {
			return err
		}
		s.relayInfo.SubscriptionPostDelta += int64(applied)
		s.settled = true
		if expected := actualQuota - s.preConsumedQuota; expected > applied {
			common.SysLog(common.LogText("subscription settlement left %d uncollected (operation=%s, request=%s)", expected-applied, s.sqlSubscription.ID, s.relayInfo.RequestId))
		}
		return nil
	}
	if s.sqlDebit != nil {
		if err := s.sqlDebit.Settle(actualQuota); err != nil {
			return err
		}
		s.settled = true
		return nil
	}
	delta := actualQuota - s.preConsumedQuota
	if delta == 0 {
		s.settled = true
		return nil
	}
	// 1) 调整资金来源（仅在尚未提交时执行，防止重复调用）
	if !s.fundingSettled {
		if err := s.funding.Settle(delta); err != nil {
			return err
		}
		s.fundingSettled = true
	}
	// 2) 调整令牌额度
	var tokenErr error
	if !s.relayInfo.IsPlayground {
		if delta > 0 {
			tokenErr = model.DecreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, delta)
		} else {
			tokenErr = model.IncreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, -delta)
		}
		if tokenErr != nil {
			// 资金来源已提交，令牌调整失败只能记录日志；标记 settled 防止 Refund 误退资金
			common.SysLog(common.LogText("error adjusting token quota after funding settled (userId=%d, tokenId=%d, delta=%d): %s",
				s.relayInfo.UserId, s.relayInfo.TokenId, delta, tokenErr.Error()))
		}
	}
	// 3) 更新 relayInfo 上的订阅 PostDelta（用于日志），按实际生效的差额计
	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		s.relayInfo.SubscriptionPostDelta += sub.settledDelta
	}
	s.settled = true
	return tokenErr
}

// Refund 退还所有预扣费，幂等安全，异步执行。
func (s *BillingSession) Refund(c *gin.Context) {
	s.mu.Lock()
	// Internal paid calls can arrive here without RefundFailedRequestBilling.
	if s.budget != nil && !s.refunded && s.relayInfo.ClientCanceledUpstream && s.preConsumedQuota > 0 {
		quota := s.preConsumedQuota
		s.mu.Unlock()
		if err := s.Settle(quota); err != nil {
			logger.LogError(c, common.LogText("error settling billing: %s", err.Error()))
		}
		return
	}
	if s.budget != nil && !s.settled && !s.refunded && !s.fundingSettled && !s.needsRefundLocked() {
		s.refunded = true
		s.budget.finish(0)
	}
	if s.settled || s.refunded || !s.needsRefundLocked() {
		if !s.settled && s.preConsumedQuota == 0 {
			s.dubias.record("not_needed", 0)
		}
		s.mu.Unlock()
		return
	}
	if tool := s.relayInfo.ToolExecution; tool != nil {
		tool.Refund = model.RefundRequested
	}
	var debit interface {
		DecideSessionRefund(*relaycommon.SessionAttribution) error
		ApplyRefund(context.Context) (string, error)
	}
	if s.sqlSubscription != nil {
		debit = *s.sqlSubscription
	} else if s.sqlDebit != nil {
		debit = *s.sqlDebit
	}
	if debit != nil {
		err := debit.DecideSessionRefund(s.relayInfo.SessionAttribution)
		if err == nil {
			s.refunded = true
		}
		s.mu.Unlock()
		persistOutcome := toolRefundLog(c, s.relayInfo)
		if err != nil {
			common.SysError("failed to persist quota refund decision: " + err.Error())
			return
		}
		s.dubias.record("pending", -1)
		applySQLRefund(func(ctx context.Context) (string, error) {
			status, err := debit.ApplyRefund(ctx)
			retained := s.preConsumedQuota
			if err == nil && status == model.RefundCompleted {
				retained = 0
			}
			s.finishRefund(retained)
			if err == nil {
				s.dubias.refund(status, retained)
			}
			return status, err
		}, persistOutcome)
		return
	}
	var receipts map[string]model.QuotaRefundReceipt
	var err error
	if model.SQLQuotaLedgerWriterEnabled() {
		receipts, err = s.registerRefunds(c)
	}
	// Legacy credits are not replayable. Claim the refund under the lock even
	// when there are no SQL receipts, before scheduling compensation.
	if err == nil {
		s.refunded = true
	}
	s.mu.Unlock()
	persistOutcome := toolRefundLog(c, s.relayInfo)
	if err != nil {
		common.SysError("failed to register quota refund receipts: " + err.Error())
		return
	}

	logger.LogInfo(c, common.LogText("user %d request failed, refunding the pre-consumed quota (token_quota=%s, funding=%s)",
		s.relayInfo.UserId,
		logger.FormatQuota(s.tokenConsumed),
		s.funding.Source(),
	))

	// 复制需要的值到闭包中
	tokenId := s.relayInfo.TokenId
	tokenKey := s.relayInfo.TokenKey
	isPlayground := s.relayInfo.IsPlayground
	tokenConsumed := s.tokenConsumed
	extraReserved := s.extraReserved
	subscriptionId := s.relayInfo.SubscriptionId
	funding := s.funding

	// 退款在请求返回后仍要执行的额度写入：交给 model 跟踪，关停时先等它完成再 flush，
	// 否则借记被 flush 写入、退款却还排在队列里，失败请求会真实扣费。
	s.dubias.record("pending", -1)
	model.GoDetachedQuotaWork(func() {
		// 1) 退还资金来源
		retained := 0
		status, err := refundFunding(funding, receipts[model.RefundPartWallet])
		observeRefundFailure(receipts[model.RefundPartWallet], status)
		observeRefundFailure(receipts[model.RefundPartSubscription], status)
		if err != nil || status == model.RefundFailed {
			retained = s.preConsumedQuota
			if funding.Source() == BillingSourceSubscription {
				retained -= extraReserved
			}
		}
		if err != nil {
			common.SysLog(common.LogText("error refunding billing source: %s", err.Error()))
		}
		if subscription, ok := funding.(*SubscriptionFunding); ok && err == nil {
			retained = int(subscription.retained)
		}
		if extraReserved > 0 && funding.Source() == BillingSourceSubscription && subscriptionId > 0 {
			applied, err := model.SettleUserSubscriptionDelta(subscriptionId, -int64(extraReserved))
			retained += extraReserved + int(applied)
			extraStatus := model.QuotaRefundResult(err, true)
			observeRefundFailure(receipts[model.RefundPartSubscriptionExtra], extraStatus)
			status = mergeRefundResult(status, extraStatus)
			if err != nil {
				common.SysLog(common.LogText("error refunding subscription extra reserved quota: %s", err.Error()))
			}
		}
		s.finishRefund(retained)
		sessionSettlement{identity: s.relayInfo.SessionAttribution, quota: int64(retained)}.record("refund")
		// 2) 退还令牌额度
		if tokenConsumed > 0 && !isPlayground {
			tokenStatus, err := refundToken(receipts[model.RefundPartToken], tokenId, tokenKey, tokenConsumed)
			observeRefundFailure(receipts[model.RefundPartToken], tokenStatus)
			status = mergeRefundResult(status, tokenStatus)
			if err != nil {
				common.SysLog(common.LogText("error refunding token quota: %s", err.Error()))
			}
		}
		s.dubias.refund(status, retained)
		persistOutcome(status)
	})
}

func (s *BillingSession) finishRefund(retained int) {
	if s.budget == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.budget.finish(retained)
}

// NeedsRefund 返回是否存在需要退还的预扣状态。
func (s *BillingSession) NeedsRefund() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.needsRefundLocked()
}

func (s *BillingSession) needsRefundLocked() bool {
	if s.settled || s.refunded || s.fundingSettled {
		// fundingSettled 时资金来源已提交结算，不能再退预扣费
		return false
	}
	if s.tokenConsumed > 0 {
		return true
	}
	if wallet, ok := s.funding.(*WalletFunding); ok && wallet.consumed > 0 {
		return true
	}
	// 订阅可能在 tokenConsumed=0 时仍预扣了额度
	if sub, ok := s.funding.(*SubscriptionFunding); ok && sub.preConsumed > 0 {
		return true
	}
	return false
}

// GetPreConsumedQuota 返回实际预扣的额度。
func (s *BillingSession) GetPreConsumedQuota() int {
	return s.preConsumedQuota
}

func (s *BillingSession) Reserve(targetQuota int) error {
	return s.reserve(targetQuota, false)
}

// ReserveBeforeSubmit 在发起上游请求前补扣，钱包余额必须覆盖差额。
func (s *BillingSession) ReserveBeforeSubmit(targetQuota int) error {
	return s.reserve(targetQuota, true)
}

func (s *BillingSession) reserve(targetQuota int, requireAvailableQuota bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reserveLocked(targetQuota, requireAvailableQuota)
}

func (s *BillingSession) reserveLocked(targetQuota int, requireAvailableQuota bool) error {
	if s.budget != nil && s.funding == nil && targetQuota > 0 {
		return gatewaybudget.ErrConflict
	}
	if s.budget != nil && !s.settled && !s.refunded && targetQuota > s.budget.amount {
		if err := s.budget.reserve(context.Background(), targetQuota); err != nil {
			return gatewayRefusal(nil, err)
		}
	}
	if s.relayInfo != nil {
		_, imageRequest := s.relayInfo.Request.(*dto.ImageRequest)
		requireAvailableQuota = requireAvailableQuota || imageRequest || s.relayInfo.ImageRequestCount > 0
	}
	if s.settled || s.refunded || s.trusted && !requireAvailableQuota || targetQuota <= s.preConsumedQuota {
		return nil
	}

	delta := targetQuota - s.preConsumedQuota
	if delta <= 0 {
		return nil
	}

	if sub, ok := s.funding.(*SubscriptionFunding); ok && s.sqlSubscription != nil {
		if err := s.reserveSQLSubscription(sub, targetQuota); err != nil {
			return err
		}
	} else if wallet, ok := s.funding.(*WalletFunding); ok && (s.sqlDebit != nil || s.preConsumedQuota == 0 && model.SQLQuotaLedgerWriterEnabled()) {
		if err := s.reserveSQLWallet(wallet, targetQuota, requireAvailableQuota); err != nil {
			return err
		}
	} else {
		if err := s.reserveFunding(delta, requireAvailableQuota); err != nil {
			return err
		}
		if err := s.reserveToken(delta); err != nil {
			s.rollbackFundingReserve(delta)
			return err
		}
		if !s.relayInfo.IsPlayground {
			s.tokenConsumed += delta
		}
	}

	s.preConsumedQuota += delta
	s.extraReserved += delta
	if requireAvailableQuota {
		s.trusted = false
	}
	s.syncRelayInfo()
	return nil
}

// insufficientWalletError is the refusal a wallet reservation earns when the
// wallet cannot hold it. The balance it reports is the one the reservation
// draws from: under region leases that is the lease remainder, since the wallet
// row keeps the whole unspent balance and a request that reports it would say
// "remaining ¥132" while refusing for lack of quota.
func insufficientWalletError(c *gin.Context, userId int) *types.NewAPIError {
	remaining, err := model.GetUserSpendableQuota(userId)
	if err != nil {
		remaining = 0
	}
	return types.NewErrorWithStatusCode(
		errors.New(i18n.T(c, i18n.MsgQuotaUserInsufficient, map[string]any{"Remaining": logger.FormatQuota(remaining)})),
		types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
		types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
}

// ---------------------------------------------------------------------------
// PreConsume — 统一预扣费入口（含信任额度旁路）
// ---------------------------------------------------------------------------

// preConsume 执行预扣费：信任检查 -> 令牌预扣 -> 资金来源预扣。
// 任一步骤失败时原子回滚已完成的步骤。
func (s *BillingSession) preConsume(c *gin.Context, quota int) *types.NewAPIError {
	effectiveQuota := quota

	// ---- 信任额度旁路 ----
	if s.shouldTrust(c) {
		s.trusted = true
		effectiveQuota = 0
		logger.LogInfo(c, common.LogText("user %d has enough quota, trusted without pre-consume (funding=%s)", s.relayInfo.UserId, s.funding.Source()))
	} else if effectiveQuota > 0 {
		logger.LogInfo(c, common.LogText("user %d needs pre-consume %s (funding=%s)", s.relayInfo.UserId, logger.FormatQuota(effectiveQuota), s.funding.Source()))
	}

	if wallet, ok := s.funding.(*WalletFunding); ok && effectiveQuota > 0 && model.SQLQuotaLedgerWriterEnabled() {
		if err := s.reserveSQLWallet(wallet, effectiveQuota, true); err != nil {
			return err
		}
		s.preConsumedQuota = effectiveQuota
		s.syncRelayInfo()
		return nil
	}

	if sub, ok := s.funding.(*SubscriptionFunding); ok && effectiveQuota > 0 && !s.relayInfo.ForcePreConsume && model.SQLQuotaLedgerWriterEnabled() {
		if err := s.reserveSQLSubscription(sub, effectiveQuota); err != nil {
			return err
		}
		s.preConsumedQuota = effectiveQuota
		s.syncRelayInfo()
		return nil
	}

	// ---- 1) 预扣令牌额度 ----
	if effectiveQuota > 0 && !s.relayInfo.IsPlayground {
		if err := PreConsumeTokenQuota(s.relayInfo, effectiveQuota); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		s.tokenConsumed = effectiveQuota
	}

	// ---- 2) 预扣资金来源 ----
	if err := s.funding.PreConsume(effectiveQuota); err != nil {
		// 预扣费失败，回滚令牌额度
		if s.tokenConsumed > 0 && !s.relayInfo.IsPlayground {
			if rollbackErr := model.IncreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, s.tokenConsumed); rollbackErr != nil {
				common.SysLog(common.LogText("error rolling back token quota (userId=%d, tokenId=%d, amount=%d, fundingErr=%s): %s",
					s.relayInfo.UserId, s.relayInfo.TokenId, s.tokenConsumed, err.Error(), rollbackErr.Error()))
			}
			s.tokenConsumed = 0
		}
		// TODO: model 层应定义哨兵错误（如 ErrNoActiveSubscription），用 errors.Is 替代字符串匹配
		if errors.Is(err, ErrInsufficientWalletQuota) {
			return insufficientWalletError(c, s.relayInfo.UserId)
		}
		errMsg := err.Error()
		if strings.Contains(errMsg, "no active subscription") || strings.Contains(errMsg, "subscription quota insufficient") {
			return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgQuotaSubscriptionInsufficient, map[string]any{"Error": errMsg})), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}

	s.preConsumedQuota = effectiveQuota

	// ---- 同步 RelayInfo 兼容字段 ----
	s.syncRelayInfo()

	return nil
}

func (s *BillingSession) reserveFunding(delta int, requireAvailableQuota bool) error {
	switch funding := s.funding.(type) {
	case *WalletFunding:
		if requireAvailableQuota {
			// Image quantities and task retry prices are known before
			// submission. Reserve atomically instead of admitting wallet debt.
			if err := funding.PreConsume(delta); err != nil {
				if errors.Is(err, ErrInsufficientWalletQuota) {
					return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
				}
				return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
			return nil
		}
		// 与结算补扣（SettleBilling 正差额 → WalletFunding.Settle）语义一致：
		// 全额无条件扣减，余额不足的部分记为欠费（余额可为负），不中断请求，
		// 保证日志记录的预扣额度与用户余额的实际变动始终对账一致。
		// DecreaseUserQuota 仅在数据库错误时失败。
		if err := model.DecreaseUserQuota(funding.userId, delta, false); err != nil {
			return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		funding.consumed += delta
		return nil
	case *SubscriptionFunding:
		if err := model.PostConsumeUserSubscriptionDelta(funding.subscriptionId, int64(delta)); err != nil {
			return types.NewErrorWithStatusCode(
				errors.New(i18n.Translate(s.lang, i18n.MsgQuotaSubscriptionInsufficient, map[string]any{"Error": err.Error()})),
				types.ErrorCodeInsufficientUserQuota,
				http.StatusForbidden,
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithNoRecordErrorLog(),
			)
		}
		return nil
	default:
		return types.NewError(fmt.Errorf("unsupported funding source: %s", s.funding.Source()), types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
}

func (s *BillingSession) rollbackFundingReserve(delta int) {
	switch funding := s.funding.(type) {
	case *WalletFunding:
		if err := model.IncreaseUserQuota(funding.userId, delta, false); err != nil {
			common.SysLog(common.LogText("error rolling back wallet funding reserve: %s", err.Error()))
		} else {
			funding.consumed -= delta
		}
	case *SubscriptionFunding:
		if err := model.PostConsumeUserSubscriptionDelta(funding.subscriptionId, -int64(delta)); err != nil {
			common.SysLog(common.LogText("error rolling back subscription funding reserve: %s", err.Error()))
		}
	}
}

func (s *BillingSession) reserveToken(delta int) error {
	if delta <= 0 || s.relayInfo.IsPlayground {
		return nil
	}
	if err := PreConsumeTokenQuota(s.relayInfo, delta); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	return nil
}

// shouldTrust 统一信任额度检查，适用于钱包和订阅。
func (s *BillingSession) shouldTrust(c *gin.Context) bool {
	// 异步任务（ForcePreConsume=true）必须预扣全额，不允许信任旁路
	if s.relayInfo.ForcePreConsume {
		return false
	}
	// 地域租约模式下所有请求都必须经过租约原子预扣，否则并发请求会打穿额度池
	if model.RegionEnabled() {
		return false
	}

	trustQuota := operation_setting.GetQuotaSetting().TrustQuotaUSD * common.QuotaPerUnit
	if trustQuota <= 0 || math.IsNaN(trustQuota) || math.IsInf(trustQuota, 0) {
		return false
	}

	// 检查令牌是否充足
	tokenTrusted := s.relayInfo.TokenUnlimited
	if !tokenTrusted {
		tokenQuota := c.GetInt("token_quota")
		tokenTrusted = float64(tokenQuota) > trustQuota
	}
	if !tokenTrusted {
		return false
	}

	switch s.funding.Source() {
	case BillingSourceWallet:
		return float64(s.relayInfo.UserQuota) > trustQuota
	case BillingSourceSubscription:
		// 订阅不能启用信任旁路。原因：
		// 1. PreConsumeUserSubscription 要求 amount>0 来创建预扣记录并锁定订阅
		// 2. SubscriptionFunding.PreConsume 忽略参数，始终用 s.amount 预扣
		// 3. 若信任旁路将 effectiveQuota 设为 0，会导致 preConsumedQuota 与实际订阅预扣不一致
		return false
	default:
		return false
	}
}

// syncRelayInfo 将 BillingSession 的状态同步到 RelayInfo 的兼容字段上。
func (s *BillingSession) syncRelayInfo() {
	info := s.relayInfo
	info.FinalPreConsumedQuota = s.preConsumedQuota
	info.BillingSource = s.funding.Source()

	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		info.SubscriptionId = sub.subscriptionId
		info.SubscriptionPreConsumed = sub.preConsumed + int64(s.extraReserved)
		info.SubscriptionPostDelta = 0
		info.SubscriptionAmountTotal = sub.AmountTotal
		info.SubscriptionAmountUsedAfterPreConsume = sub.AmountUsedAfter + int64(s.extraReserved)
		info.SubscriptionPlanId = sub.PlanId
		info.SubscriptionPlanTitle = sub.PlanTitle
	} else {
		info.SubscriptionId = 0
		info.SubscriptionPreConsumed = 0
	}
}

// ---------------------------------------------------------------------------
// NewBillingSession 工厂 — 根据计费偏好创建会话并处理回退
// ---------------------------------------------------------------------------

// NewBillingSession 根据用户计费偏好创建 BillingSession，处理 subscription_first / wallet_first 的回退。
func NewBillingSession(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) (*BillingSession, *types.NewAPIError) {
	BindSessionUsage(c, relayInfo)
	if relayInfo == nil {
		return nil, types.NewError(fmt.Errorf("relayInfo is nil"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	pref := common.NormalizeBillingPreference(relayInfo.UserSetting.BillingPreference)

	// 钱包路径需要先检查用户额度
	tryWallet := func() (*BillingSession, *types.NewAPIError) {
		userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if userQuota <= 0 {
			return nil, insufficientWalletError(c, relayInfo.UserId)
		}
		if userQuota-preConsumedQuota < 0 {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgQuotaPreConsumeInsufficient, map[string]any{"Remaining": logger.FormatQuota(userQuota), "Required": logger.FormatQuota(preConsumedQuota)})),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		relayInfo.UserQuota = userQuota

		session := &BillingSession{
			dubias:    dubiasFunding(c, relayInfo),
			relayInfo: relayInfo,
			funding:   &WalletFunding{userId: relayInfo.UserId},
			lang:      i18n.StatedLang(c),
		}
		if apiErr := session.preConsume(c, preConsumedQuota); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	trySubscription := func() (*BillingSession, *types.NewAPIError) {
		subConsume := int64(preConsumedQuota)
		if subConsume <= 0 {
			subConsume = 1
		}
		session := &BillingSession{
			dubias:    dubiasFunding(c, relayInfo),
			relayInfo: relayInfo,
			lang:      i18n.StatedLang(c),
			funding: &SubscriptionFunding{
				requestId: relayInfo.RequestId,
				userId:    relayInfo.UserId,
				modelName: relayInfo.GetBillingModelName(),
				amount:    subConsume,
			},
		}
		// 必须传 subConsume 而非 preConsumedQuota，保证 SubscriptionFunding.amount、
		// preConsume 参数和 FinalPreConsumedQuota 三者一致，避免订阅多扣费。
		if apiErr := session.preConsume(c, int(subConsume)); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	switch pref {
	case "subscription_only":
		return trySubscription()
	case "wallet_only":
		return tryWallet()
	case "wallet_first":
		session, err := tryWallet()
		if err != nil {
			if err.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				return trySubscription()
			}
			return nil, err
		}
		return session, nil
	case "subscription_first":
		fallthrough
	default:
		hasSub, subCheckErr := model.HasActiveUserSubscription(relayInfo.UserId)
		if subCheckErr != nil {
			return nil, types.NewError(subCheckErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if !hasSub {
			return tryWallet()
		}
		session, apiErr := trySubscription()
		if apiErr != nil {
			if apiErr.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				// 仅当用户的活跃订阅允许钱包回退时才回退到钱包，否则返回订阅额度不足错误
				allowOverflow, overflowErr := model.UserActiveSubscriptionsAllowWalletOverflow(relayInfo.UserId)
				if overflowErr != nil {
					return nil, types.NewError(overflowErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
				}
				if allowOverflow {
					return tryWallet()
				}
				return nil, apiErr
			}
			return nil, apiErr
		}
		return session, nil
	}
}
