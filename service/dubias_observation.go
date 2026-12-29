package service

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/dubias"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type dubiasKey struct{}

type DubiasObservation struct {
	mu         sync.Mutex
	receipt    dubias.Receipt
	operations map[string]*DubiasObservation
	input      *int
	permit     func(context.Context) error
}

func WithDubiasObservation(ctx context.Context, permit func(context.Context) error) (context.Context, *DubiasObservation) {
	observation := &DubiasObservation{receipt: dubias.Receipt{State: "unknown"}, permit: permit}
	return context.WithValue(ctx, dubiasKey{}, observation), observation
}

func dubiasObservation(c *gin.Context) *DubiasObservation {
	if c == nil || c.Request == nil {
		return nil
	}
	observation, _ := c.Request.Context().Value(dubiasKey{}).(*DubiasObservation)
	return observation
}

// Child billing operations have their own request IDs. Never retain Gin or
// a RelayInfo in a receipt that can outlive the response.
func dubiasFunding(c *gin.Context, info *relaycommon.RelayInfo) *DubiasObservation {
	observation := dubiasObservation(c)
	if observation == nil || info.RequestId == "" || info.RequestId == c.GetString(common.RequestIdKey) {
		return observation
	}
	return observation.operation(info.RequestId)
}

func (observation *DubiasObservation) operation(id string) *DubiasObservation {
	observation.mu.Lock()
	defer observation.mu.Unlock()
	if observation.operations == nil {
		observation.operations = make(map[string]*DubiasObservation)
	}
	if observation.operations[id] == nil {
		observation.operations[id] = &DubiasObservation{receipt: dubias.Receipt{State: "unknown"}}
	}
	return observation.operations[id]
}

func (observation *DubiasObservation) Snapshot() (dubias.Receipt, *int) {
	observation.mu.Lock()
	defer observation.mu.Unlock()
	receipt := observation.receipt
	receipt.Attempts = slices.Clone(receipt.Attempts)
	for _, operation := range observation.operations {
		child, _ := operation.Snapshot()
		receipt.Extra += child.Extra
		if child.Quota != nil {
			receipt.Extra += *child.Quota
		}
		if child.Quota == nil {
			receipt.State = "unknown"
		} else if child.State == "partial" && receipt.State != "unknown" {
			receipt.State = "partial"
		}
	}
	return receipt, observation.input
}

func (observation *DubiasObservation) record(state string, quota int) {
	if observation == nil {
		return
	}
	observation.mu.Lock()
	defer observation.mu.Unlock()
	switch observation.receipt.State {
	case "settled", "canceled", "refunded":
		return
	}
	observation.receipt.State = state
	if quota >= 0 {
		observation.receipt.Quota = &quota
	}
}

func (observation *DubiasObservation) refund(status string, retained int) {
	if status == model.RefundCompleted {
		if retained == 0 {
			observation.record("refunded", 0)
		} else {
			observation.record("partial", retained)
		}
	} else if status == model.RefundFailed {
		observation.record("unknown", -1)
	}
}

func (observation *DubiasObservation) fee(quota int) {
	if observation == nil {
		return
	}
	observation.mu.Lock()
	defer observation.mu.Unlock()
	observation.receipt.Extra = quota
}

func (observation *DubiasObservation) settlement(info *relaycommon.RelayInfo, actual int) {
	if observation == nil {
		return
	}
	state := "settled"
	if info.ClientCanceledUpstream {
		state = "canceled"
	}
	observation.record(state, actual)
}

func (observation *DubiasObservation) observeUsage(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
	if observation == nil || common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens) || (info.StreamStatus != nil && info.StreamStatus.Observation().UsageSource == relaycommon.StreamUsageSourceLocal) {
		return
	}
	observation.mu.Lock()
	defer observation.mu.Unlock()
	observation.input = dubiasUpstreamInput(info, usage)
}

func dubiasUpstreamInput(info *relaycommon.RelayInfo, usage *dto.Usage) *int {
	if usage == nil || usage.BillingUsage != nil && usage.BillingUsage.Estimated {
		return nil
	}
	usage = effectiveBillingUsage(usage)
	input := usage.PromptTokens
	if input < 0 || input > 1<<30 {
		return nil
	}
	if usageSemanticFromUsage(info, usage) == dto.BillingUsageSemanticAnthropic {
		cached := usage.PromptTokensDetails.CachedTokens
		created := usage.PromptTokensDetails.CacheCreationTokensTotal()
		if cached < 0 || created < 0 || cached > 1<<30 || created > 1<<30 {
			return nil
		}
		input += cached + created
	}
	if input == 0 || input > 1<<30 {
		return nil
	}
	return &input
}

func CheckDubiasDispatch(c *gin.Context) error {
	if observation := dubiasObservation(c); observation != nil {
		return observation.permit(c.Request.Context())
	}
	return nil
}

// Only the final transport knows which parameters survived channel overrides.
func ObserveDubiasDispatch(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request) func(*http.Response) {
	observation := dubiasObservation(c)
	if observation == nil {
		return nil
	}
	attempt := dubias.Attempt{Protocol: string(info.GetFinalRequestRelayFormat())}
	if req.GetBody != nil {
		if cursor, err := req.GetBody(); err == nil {
			raw, err := io.ReadAll(io.LimitReader(cursor, 1<<20))
			cursor.Close()
			if err == nil && gjson.ValidBytes(raw) {
				attempt.Tier = dubiasEnum(raw, "service_tier", "speed")
				attempt.Reasoning = dubiasEnum(raw, "reasoning_effort", "reasoning.effort", "output_config.effort", "generationConfig.thinkingConfig.thinkingLevel")
				if budget := gjson.GetBytes(raw, "generationConfig.thinkingConfig.thinkingBudget"); budget.Type == gjson.Number {
					attempt.Reasoning = strconv.FormatInt(budget.Int(), 10)
				}
			}
		}
	}
	return func(resp *http.Response) {
		if resp != nil {
			attempt.Status = resp.StatusCode
		}
		observation.mu.Lock()
		defer observation.mu.Unlock()
		observation.receipt.Attempts = append(observation.receipt.Attempts, attempt)
	}
}

func dubiasEnum(raw []byte, paths ...string) string {
	for _, path := range paths {
		value := strings.ToLower(gjson.GetBytes(raw, path).Str)
		switch value {
		case "none", "minimal", "low", "medium", "high", "xhigh", "max", "flex", "default", "priority", "fast", "ultrafast", "auto", "standard", "scale":
			return value
		}
	}
	return ""
}

func (observation *DubiasObservation) ConfirmTier(raw []byte) {
	observation.mu.Lock()
	defer observation.mu.Unlock()
	attempts := observation.receipt.Attempts
	if len(attempts) > 0 {
		attempts[len(attempts)-1].ConfirmedTier = dubiasEnum(raw, "service_tier", "speed", "usage.service_tier")
	}
}
