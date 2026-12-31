package service

import (
	"crypto/sha256"
	"io"
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/gatewaybudget"
	"github.com/186526/new-api/service/safeguard"
	"github.com/gin-gonic/gin"
)

func guardedScope(c *gin.Context, info *relaycommon.RelayInfo) gatewaybudget.Scope {
	if c == nil || c.Request == nil || info == nil || info.IsChannelTest || (safeguard.NoBilling(c.Request.Context()) && !isBudgetedCompaction(c, info)) {
		return gatewaybudget.Scope{}
	}
	scope := gatewayScope(c, info)
	// Server tools run on a copied Gin context. Carry their tighter limits
	// back to subsequent model sends through the shared billing session.
	if session, ok := info.Billing.(*BillingSession); ok {
		session.mu.Lock()
		defer session.mu.Unlock()
		if session.budget != nil && session.budget.search != nil {
			scope.Limits = scope.Limits.Intersect(session.budget.search.limits)
		}
	}
	return scope
}

// A late switch would use the reservation and pricing snapshot of another
// model. Request hooks can choose a member before pricing instead.
func GuardGatewayHookModel(c *gin.Context, info *relaycommon.RelayInfo, before, after GatewayTarget) *types.NewAPIError {
	if guardedScope(c, info).Limits != (gatewaybudget.Limits{}) && before.Model() != after.Model() {
		return gatewayRefusal(c, errBudgetPrice)
	}
	return nil
}

// GuardGatewayBudgetHTTP inspects a fresh cursor so neither a failed guard
// nor a redirect consumes any part of the transport's request body.
func GuardGatewayBudgetHTTP(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request) *types.NewAPIError {
	if c != nil && req != nil {
		if value, ok := c.Get("batch_transport"); ok {
			if transport, ok := value.(batchTransport); ok && transport.info == info {
				if transport.matches(req) {
					return nil
				}
				return gatewayRefusal(c, errBudgetPrice)
			}
		}
	}
	scope := guardedScope(c, info)
	decision := info != nil && info.DecisionWireTarget != ""
	if !decision && scope.Limits == (gatewaybudget.Limits{}) {
		return nil
	}
	if req == nil || req.GetBody == nil || req.Header.Get("Content-Encoding") != "" {
		return gatewayRefusal(c, errBudgetPrice)
	}
	reader, err := req.GetBody()
	if err != nil {
		return gatewayRefusal(c, err)
	}
	defer reader.Close()
	limit := constant.MaxRequestBodyMB
	if limit <= 0 {
		limit = 128
	}
	maxBytes := int64(limit) << 20
	raw, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil || int64(len(raw)) > maxBytes {
		return gatewayRefusal(c, errBudgetPrice)
	}
	if decision {
		if req.URL.String() != info.DecisionWireTarget || sha256.Sum256(raw) != info.DecisionWireHash {
			return gatewayRefusal(c, errBudgetPrice)
		}
		if scope.Limits == (gatewaybudget.Limits{}) {
			return nil
		}
		raw = info.BillingRequestInput.Body
	}
	return guardGatewayPayload(c, info, raw, scope)
}

func GuardGatewayBudgetPayload(c *gin.Context, info *relaycommon.RelayInfo, raw []byte) *types.NewAPIError {
	scope := guardedScope(c, info)
	if scope.Limits == (gatewaybudget.Limits{}) {
		return nil
	}
	return guardGatewayPayload(c, info, raw, scope)
}

func checkGatewayScope(c *gin.Context, scope gatewaybudget.Scope) *types.NewAPIError {
	if scope.Limits.Session > 0 && scope.Session == "" {
		return gatewayRefusal(c, errBudgetSession)
	}
	if !common.RedisEnabled || common.RDB == nil {
		return gatewayRefusal(c, gatewaybudget.ErrUnavailable)
	}
	return nil
}

func guardGatewayPayload(c *gin.Context, info *relaycommon.RelayInfo, raw []byte, scope gatewaybudget.Scope) *types.NewAPIError {
	if refusal := checkGatewayScope(c, scope); refusal != nil {
		return refusal
	}
	amount, err := gatewayMaximum(info, raw)
	if err != nil {
		return gatewayRefusal(c, err)
	}
	amount, err = includeCompactionBudget(c, info, amount)
	if err != nil {
		return gatewayRefusal(c, err)
	}
	if info.Billing == nil && info.PriceData.FreeModel {
		if refusal := PreConsumeGatewayBilling(c, info, raw); refusal != nil {
			return refusal
		}
		if compactionFor(c, info) == nil {
			session := info.Billing.(*BillingSession)
			session.mu.Lock()
			defer session.mu.Unlock()
			if err := session.budget.journal.MarkSent(c.Request.Context()); err != nil {
				return gatewayRefusal(c, err)
			}
			return nil
		}
	}
	session, ok := info.Billing.(*BillingSession)
	if !ok {
		return gatewayRefusal(c, errBudgetPrice)
	}
	return session.reserveGatewayAttempt(c, scope, amount, nil)
}

// GuardGatewayBudgetTool reserves the next charge against the enclosing
// session. The next model send adds its own bound to the same ledger.
func GuardGatewayBudgetTool(c *gin.Context, chat, tool *relaycommon.RelayInfo, search *ServerSearchQuota) *types.NewAPIError {
	scope := guardedScope(c, chat)
	if scope.Round == "" {
		return nil
	}
	scope.Limits = scope.Limits.Intersect(gatewayScope(c, tool).Limits)
	if scope.Limits == (gatewaybudget.Limits{}) {
		return nil
	}
	if refusal := checkGatewayScope(c, scope); refusal != nil {
		return refusal
	}
	cost, err := gatewayMaximum(tool, []byte("{}"))
	if err != nil {
		return gatewayRefusal(c, err)
	}
	amount, err := search.ReservationTarget(chat.PriceData.QuotaToPreConsume, cost)
	if err != nil {
		return gatewayRefusal(c, err)
	}
	amount, err = includeCompactionBudget(c, chat, amount)
	if err != nil {
		return gatewayRefusal(c, err)
	}
	if chat.Billing == nil && chat.PriceData.FreeModel {
		chat.Billing = &BillingSession{relayInfo: chat, dubias: dubiasFunding(c, chat)}
	}
	session, ok := chat.Billing.(*BillingSession)
	if !ok {
		return gatewayRefusal(c, errBudgetPrice)
	}
	return session.reserveGatewayAttempt(c, scope, amount, search)
}

func (session *BillingSession) reserveGatewayAttempt(c *gin.Context, scope gatewaybudget.Scope, amount int, search *ServerSearchQuota) *types.NewAPIError {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.refunded || session.settled {
		return gatewayRefusal(c, gatewaybudget.ErrConflict)
	}
	if session.budget == nil {
		session.budget = &gatewayHold{reservation: gatewaybudget.New(common.RDB, scope)}
	}
	hold := session.budget
	hold.reservation.Restrict(scope.Limits)
	// During compaction the parent bound already includes previous tools.
	if search == nil && hold.search != nil && !isBudgetedCompaction(c, session.relayInfo) {
		target, err := hold.search.ReservationTarget(0, amount)
		if err != nil {
			return gatewayRefusal(c, err)
		}
		amount = target
	}
	if err := hold.reserve(c.Request.Context(), max(session.preConsumedQuota, amount)); err != nil {
		return gatewayRefusal(c, err)
	}
	if err := hold.journal.MarkSent(c.Request.Context()); err != nil {
		return gatewayRefusal(c, err)
	}
	if search != nil {
		search.limits = scope.Limits
		hold.search = search
	}
	return nil
}

// A batch reserves the aggregate in its own operation. The generic model
// guard must never charge its envelope or the metadata reads a second time.
type batchTransport struct {
	info   *relaycommon.RelayInfo
	method string
	digest [32]byte
	size   int64
	target string
}

func BindBatchTransport(ctx *gin.Context, info *relaycommon.RelayInfo, target string, body []byte) {
	path := info.RequestURLPath
	if path != "/v1/batches" && path != "/v1/files" && !strings.HasPrefix(path, "/v1/files/") && !strings.HasPrefix(path, "/v1/batches/") {
		return
	}
	ctx.Set("batch_transport", batchTransport{info: info, method: ctx.Request.Method, digest: sha256.Sum256(body), size: int64(len(body)), target: target})
}

func (transport batchTransport) matches(request *http.Request) bool {
	if request.Method != transport.method || request.URL.String() != transport.target || request.ContentLength != transport.size {
		return false
	}
	if request.GetBody == nil {
		return transport.size == 0 && (request.Body == nil || request.Body == http.NoBody)
	}
	reader, err := request.GetBody()
	if err != nil {
		return false
	}
	defer reader.Close()
	hash := sha256.New()
	count, err := io.Copy(hash, io.LimitReader(reader, transport.size+1))
	return err == nil && count == transport.size && [32]byte(hash.Sum(nil)) == transport.digest
}
