package service

import (
	"cmp"
	"context"
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/gatewaybudget"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
)

const budgetKey = "gateway_budget_scope"

func gatewayLimits(policy gatewaypolicy.Policy, group string, token int) gatewaybudget.Limits {
	var limits gatewaybudget.Limits
	if !policy.Enabled {
		return limits
	}
	for _, rule := range policy.Limits {
		if rule.TokenID != 0 && rule.TokenID != token || rule.Group != "" && rule.Group != group {
			continue
		}
		limits = limits.Intersect(gatewaybudget.Limits{Round: rule.Round, Session: rule.Session})
	}
	return limits
}

// CaptureGatewayBudget freezes the authenticated scope before routing, hooks
// and paid child requests can change group, request ID or session metadata.
func CaptureGatewayBudget(c *gin.Context) {
	gatewayScope(c, nil)
}

type gatewayIdentity struct {
	scope  gatewaybudget.Scope
	token  int
	policy gatewaypolicy.Policy
}

func gatewayScope(c *gin.Context, info *relaycommon.RelayInfo) gatewaybudget.Scope {
	value, ok := c.Get(budgetKey)
	identity, _ := value.(gatewayIdentity)
	if !ok {
		policy := gatewaypolicy.Get()
		if !policy.Enabled || len(policy.Limits) == 0 {
			return gatewaybudget.Scope{}
		}
		identity = newGatewayIdentity(c, info, policy)
	}
	groups := []string{c.GetString(string(constant.ContextKeyUsingGroup)), c.GetString(string(constant.ContextKeyAutoGroup))}
	if info != nil {
		groups = append(groups, info.UsingGroup)
	}
	for _, group := range groups {
		if group != "" {
			identity.scope.Limits = identity.scope.Limits.Intersect(gatewayLimits(identity.policy, group, identity.token))
		}
	}
	c.Set(budgetKey, identity)
	return identity.scope
}

func newGatewayIdentity(c *gin.Context, info *relaycommon.RelayInfo, policy gatewaypolicy.Policy) gatewayIdentity {
	group := cmp.Or(c.GetString(string(constant.ContextKeyTokenGroup)), c.GetString(string(constant.ContextKeyUsingGroup)), c.GetString(string(constant.ContextKeyUserGroup)))
	token, request := c.GetInt("token_id"), c.GetString(common.RequestIdKey)
	if info != nil {
		group = cmp.Or(group, info.TokenGroup, info.UsingGroup, info.UserGroup)
		token = cmp.Or(token, info.TokenId)
		request = cmp.Or(request, info.RequestId)
	}
	if request == "" {
		request = common.NewRequestId()
		c.Set(common.RequestIdKey, request)
	}
	scope := gatewaybudget.Scope{Limits: gatewayLimits(policy, group, token), Round: request, Request: request}
	if c.Request != nil {
		scope.Session = GatewaySession(c, nil)
	}
	return gatewayIdentity{scope: scope, token: token, policy: policy}
}

// BeginGatewayBudgetChild is called on a Gin copy. Its own billing ID must
// not collide with the parent's subscription debit or another child's refund.
func BeginGatewayBudgetChild(c *gin.Context) {
	CaptureSessionUsage(c)
	scope := gatewayScope(c, nil)
	request := common.NewRequestId()
	c.Set(common.RequestIdKey, request)
	if scope.Round == "" {
		return
	}
	value, _ := c.Get(budgetKey)
	identity := value.(gatewayIdentity)
	scope.Request = request
	identity.scope = scope
	c.Set(budgetKey, identity)
}

func gatewayRefusal(c *gin.Context, err error) *types.NewAPIError {
	key, code, status := i18n.MsgGatewayBudgetUnbounded, types.ErrorCodeModelPriceError, http.StatusBadRequest
	switch {
	case errors.Is(err, gatewaybudget.ErrLimit), errors.Is(err, gatewaybudget.ErrConflict):
		key, code, status = i18n.MsgGatewayBudgetExceeded, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden
	case errors.Is(err, gatewaybudget.ErrUnavailable):
		key, code, status = i18n.MsgGatewayBudgetUnavailable, types.ErrorCodeQueryDataError, http.StatusServiceUnavailable
	case errors.Is(err, errBudgetSession):
		key, code = i18n.MsgGatewayBudgetSessionRequired, types.ErrorCodeInvalidRequest
	}
	return types.NewErrorWithStatusCode(errors.New(i18n.T(c, key)), code, status, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
}

var errBudgetSession = errors.New("missing gateway session")

func GatewayUnboundedPrice(c *gin.Context) *types.NewAPIError {
	return gatewayRefusal(c, errBudgetPrice)
}

// GatewayBudgetInput uses the child DTO, never the parent request storage.
// A nil result means the request is outside every configured limit.
func GatewayBudgetInput(c *gin.Context, info *relaycommon.RelayInfo) ([]byte, *types.NewAPIError) {
	scope := gatewayScope(c, info)
	if scope.Limits == (gatewaybudget.Limits{}) {
		return nil, nil
	}
	if scope.Limits.Session > 0 && scope.Session == "" {
		return nil, gatewayRefusal(c, errBudgetSession)
	}
	if !common.RedisEnabled || common.RDB == nil {
		return nil, gatewayRefusal(c, gatewaybudget.ErrUnavailable)
	}
	var raw []byte
	var err error
	if request, ok := info.Request.(*dto.SystemOneRequest); ok {
		raw = request.RawBody
	} else if info.BillingRequestInput != nil && len(info.BillingRequestInput.Body) > 0 {
		raw = info.BillingRequestInput.Body
	} else {
		raw, err = common.Marshal(info.Request)
	}
	if err != nil || len(raw) == 0 {
		return nil, gatewayRefusal(c, err)
	}
	if scope.Request != scope.Round {
		info.BillingRequestInput = &billingexpr.RequestInput{Body: raw, Headers: info.RequestHeaders}
	}
	return raw, nil
}

// gatewayHold is owned by one BillingSession and protected by its mutex.
type gatewayHold struct {
	reservation *gatewaybudget.Reservation
	reserved    bool
	amount      int
	search      *ServerSearchQuota
	actual      int
	decided     bool
}

func (h *gatewayHold) reserve(ctx context.Context, amount int) error {
	if h.decided {
		return gatewaybudget.ErrConflict
	}
	reserve := h.reservation.Reserve
	if h.reserved {
		reserve = h.reservation.Extend
	}
	held, err := reserve(ctx, amount)
	if err == nil {
		h.reserved = true
		h.amount = held
	}
	return err
}

func (h *gatewayHold) finish(amount int) error {
	if h == nil || h.decided {
		return nil
	}
	h.decided = true
	h.actual = amount
	err := h.reservation.Finish(amount)
	if errors.Is(err, gatewaybudget.ErrUnavailable) {
		reservation := *h.reservation
		model.GoDetachedQuotaWork(func() {
			if err := reservation.Reconcile(amount); err != nil {
				common.SysError(common.LogText("failed to release gateway budget reservation: %s", err.Error()))
			}
		})
		return nil
	}
	if err != nil {
		common.SysError(common.LogText("failed to release gateway budget reservation: %s", err.Error()))
	}
	return err
}

// PreConsumeGatewayBilling keeps the maximum independent of the normal
// wallet precharge. In particular a cancellation only costs that precharge.
func PreConsumeGatewayBilling(c *gin.Context, info *relaycommon.RelayInfo, raw []byte) *types.NewAPIError {
	if info.Billing != nil {
		if refusal := GuardGatewayBudgetPayload(c, info, raw); refusal != nil || info.PriceData.FreeModel {
			return refusal
		}
		return PreConsumeBilling(c, info.PriceData.QuotaToPreConsume, info)
	}
	amount, err := gatewayMaximum(info, raw)
	if err != nil {
		return gatewayRefusal(c, err)
	}
	hold := &gatewayHold{reservation: gatewaybudget.New(common.RDB, gatewayScope(c, info))}
	if err := hold.reserve(c.Request.Context(), amount); err != nil {
		if errors.Is(err, gatewaybudget.ErrUnavailable) {
			hold.finish(0)
		}
		return gatewayRefusal(c, err)
	}
	attached := false
	defer func() {
		if !attached {
			hold.finish(0)
		}
	}()
	if info.PriceData.FreeModel && amount == 0 {
		info.Billing = &BillingSession{relayInfo: info, budget: hold}
	} else {
		if apiErr := PreConsumeBilling(c, info.PriceData.QuotaToPreConsume, info); apiErr != nil {
			return apiErr
		}
		info.Billing.(*BillingSession).budget = hold
	}
	attached = true
	return nil
}

// A free attempt owns a hold but has not selected a funding source. Keep
// that hold and its search charges when the first paid attempt arrives.
func (s *BillingSession) preConsumeGateway(c *gin.Context, target int) *types.NewAPIError {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refunded || s.settled {
		return gatewayRefusal(c, gatewaybudget.ErrConflict)
	}
	s.budget.reservation.Restrict(gatewayScope(c, s.relayInfo).Limits)
	// Subscriptions reserve at least one unit even for a zero estimate.
	if err := s.budget.reserve(c.Request.Context(), max(target, 1)); err != nil {
		return gatewayRefusal(c, err)
	}
	if s.funding == nil {
		paid, refusal := NewBillingSession(c, s.relayInfo, target)
		if refusal != nil {
			return refusal
		}
		s.funding, s.lang, s.trusted = paid.funding, paid.lang, paid.trusted
		s.preConsumedQuota, s.tokenConsumed = paid.preConsumedQuota, paid.tokenConsumed
		s.sqlDebit, s.sqlSubscription = paid.sqlDebit, paid.sqlSubscription
		return nil
	}
	if err := s.reserveLocked(target, true); err != nil {
		var refusal *types.NewAPIError
		if errors.As(err, &refusal) {
			return refusal
		}
		return gatewayRefusal(c, err)
	}
	return nil
}

func gatewayBoundCharge(ctx *gin.Context, info *relaycommon.RelayInfo, quota int) (int, error) {
	session, ok := info.Billing.(*BillingSession)
	if !ok || session.budget == nil {
		if guardedScope(ctx, info).Limits != (gatewaybudget.Limits{}) {
			return 0, gatewaybudget.ErrConflict
		}
		return quota, nil
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.boundCharge(quota), nil
}

func (s *BillingSession) boundCharge(quota int) int {
	if s.budget == nil {
		return quota
	}
	if quota > s.budget.amount || quota < 0 {
		common.SysError(common.LogText("gateway charge outside reservation (request=%s, actual=%d, reserved=%d)", s.relayInfo.RequestId, quota, s.budget.amount))
		return min(max(quota, 0), s.budget.amount)
	}
	return quota
}

// A post-refund fee belongs to the original round, with its own debit ID.
func reserveViolationFee(c *gin.Context, info *relaycommon.RelayInfo, amount int) (*gatewayHold, error) {
	scope := gatewayScope(c, info)
	if scope.Limits == (gatewaybudget.Limits{}) {
		return nil, nil
	}
	if !common.RedisEnabled || common.RDB == nil {
		return nil, gatewaybudget.ErrUnavailable
	}
	scope.Request += ":violation"
	hold := &gatewayHold{reservation: gatewaybudget.New(common.RDB, scope)}
	if err := hold.reserve(context.WithoutCancel(c.Request.Context()), amount); err != nil {
		return nil, err
	}
	return hold, nil
}
