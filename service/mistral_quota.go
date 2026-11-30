package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// The public billing endpoint answers an API key with the plan that key is
	// billed on, which carries a Vibe and an API side, each with its own plan
	// amount and reset date. A key of a free plan reports that plan's 10 USD, so
	// the key of the channel itself is the credential the allowance is read with.
	defaultMistralAPIBaseURL = "https://api.mistral.ai"
	mistralBillingBudgetPath = "/v1/billing/budget"

	mistralQuotaTimeout   = 30 * time.Second
	mistralQuotaBodyLimit = 4 << 20

	// MistralBudgetScopeVibe labels the Vibe side of a plan's allowance, which is
	// the "Included Vibe & Studio usage" figure the console renders. The value
	// stays "vibe" because the dashboard panels and the quota alert rule group by
	// it.
	MistralBudgetScopeVibe = "vibe"

	// MistralBudgetScopeAPI labels the API side of a plan's allowance, which the
	// public billing endpoint reports next to the Vibe side with its own plan
	// amount and reset date. A plan whose API side carries no amount has no API
	// allowance, and the answer reports the Vibe side alone.
	MistralBudgetScopeAPI = "api"
)

// MistralQuotaAccount is one Mistral plan whose allowance is read. The public
// billing endpoint reports the ledgers of the plan an API key is billed on — a
// Vibe and an API side, each with its own plan amount and reset date — so the key
// is the only credential and it belongs to the channel that calls the upstream
// with it.
type MistralQuotaAccount struct {
	Channel string
	// ChannelKey is the key the channel itself calls the upstream with, which is
	// the key the channel is billed on.
	ChannelKey string
	// MonthlyLimitUSD fills in a budget whose source reports no amount.
	MonthlyLimitUSD float64
}

// MistralBudget is one allowance of a plan: the source reports the used
// percentage, the plan amount and the reset date, which together give the
// remaining dollars. A plan that carries two sides reports one budget per side,
// each with its own plan amount and reset date.
type MistralBudget struct {
	// Scope names the side the budget belongs to, one of MistralBudgetScopeVibe
	// and MistralBudgetScopeAPI.
	Scope           string
	UsagePercentage float64
	LimitUSD        float64
	ResetAt         time.Time
}

// MistralQuota holds the allowances one source reported for an account.
type MistralQuota struct {
	Channel     string
	Budgets     []MistralBudget
	PaygEnabled bool
	FetchedAt   time.Time
}

// MistralQuotaAuthError reports a rejected credential. The balance sweep treats
// it as an error the operator has to act on rather than as an allowance of zero,
// because a balance of zero would take the channel out of service for a key that
// only needs replacing.
type MistralQuotaAuthError struct {
	Status int
	// Credential names which credential was rejected, so a caller can tell a key
	// the channel no longer carries from another cause.
	Credential string
}

func (e *MistralQuotaAuthError) Error() string {
	if e.Credential == "" {
		return fmt.Sprintf("mistral quota credential rejected with status %d", e.Status)
	}
	return fmt.Sprintf("mistral %s rejected with status %d", e.Credential, e.Status)
}

const mistralCredentialKey = "API key"

// MistralQuotaClient reads the monthly allowance a channel's key is billed on.
type MistralQuotaClient struct {
	APIBaseURL string
	HTTPClient *http.Client
}

func NewMistralQuotaClient() *MistralQuotaClient {
	return &MistralQuotaClient{
		APIBaseURL: mistralEnvOrDefault("MISTRAL_QUOTA_API_BASE_URL", defaultMistralAPIBaseURL),
		HTTPClient: newMistralHTTPClient(),
	}
}

func FetchMistralQuota(ctx context.Context, account MistralQuotaAccount) (*MistralQuota, error) {
	return NewMistralQuotaClient().Fetch(ctx, account)
}

func (c *MistralQuotaClient) Fetch(ctx context.Context, account MistralQuotaAccount) (*MistralQuota, error) {
	if c == nil {
		return nil, errors.New("Mistral quota client is nil")
	}
	channel := strings.TrimSpace(account.Channel)
	if channel == "" {
		return nil, errors.New("Mistral quota account requires a channel")
	}

	budgets, payg, err := c.fetchKeyBudget(ctx, account)
	if err != nil {
		return nil, err
	}
	quota := &MistralQuota{
		Channel:     channel,
		Budgets:     budgets,
		PaygEnabled: payg,
		FetchedAt:   time.Now(),
	}
	applyMistralAccountLimits(account, quota)
	return quota, nil
}

// fetchKeyBudget reads the allowance the public billing endpoint reports to an
// API key. The answer names the plan the key is billed on and may carry a Vibe
// and an API side, so its own amounts are kept; a configured plan amount fills in
// only a side that reports none.
func (c *MistralQuotaClient) fetchKeyBudget(ctx context.Context, account MistralQuotaAccount) ([]MistralBudget, bool, error) {
	apiKey := strings.TrimSpace(account.ChannelKey)
	if apiKey == "" {
		return nil, false, errors.New("Mistral quota account has no API key")
	}
	baseURL := strings.TrimRight(c.billingBaseURL(), "/")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+mistralBillingBudgetPath, nil)
	if err != nil {
		return nil, false, fmt.Errorf("build Mistral billing request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+apiKey)
	request.Header.Set("Accept", "application/json")

	response, err := c.httpClient().Do(request)
	if err != nil {
		return nil, false, fmt.Errorf("request Mistral billing allowance: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, mistralQuotaBodyLimit))
	if err != nil {
		return nil, false, fmt.Errorf("read Mistral billing allowance: %w", err)
	}
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return nil, false, &MistralQuotaAuthError{Status: response.StatusCode, Credential: mistralCredentialKey}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, false, fmt.Errorf("Mistral billing allowance returned status %d", response.StatusCode)
	}
	return parseMistralBillingBudget(body)
}

func (c *MistralQuotaClient) billingBaseURL() string {
	if strings.TrimSpace(c.APIBaseURL) == "" {
		return mistralEnvOrDefault("MISTRAL_QUOTA_API_BASE_URL", defaultMistralAPIBaseURL)
	}
	return c.APIBaseURL
}

func (c *MistralQuotaClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return newMistralHTTPClient()
}

func newMistralHTTPClient() *http.Client {
	return &http.Client{
		Timeout: mistralQuotaTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// applyMistralAccountLimits fills the plan amount from the account entry when
// the source reported no amount, and keeps every percentage inside its range. A
// reported amount is never replaced: the endpoint reports the plan the key is
// billed on, and the configured amount is only the fallback for a side that
// reports the percentage alone.
func applyMistralAccountLimits(account MistralQuotaAccount, quota *MistralQuota) {
	for index := range quota.Budgets {
		budget := &quota.Budgets[index]
		if budget.LimitUSD <= 0 {
			budget.LimitUSD = account.MonthlyLimitUSD
		}
		if budget.UsagePercentage < 0 {
			budget.UsagePercentage = 0
		}
		if budget.UsagePercentage > 100 {
			budget.UsagePercentage = 100
		}
	}
}

func mistralField(payload map[string]any, names ...string) any {
	for _, name := range names {
		if value, exists := payload[name]; exists {
			return value
		}
	}
	return nil
}

func mistralNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	case json.Number:
		parsed, err := number.Float64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(number), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func mistralResetTime(value any) time.Time {
	switch reset := value.(type) {
	case string:
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(reset), "$D"))
		if text == "" {
			return time.Time{}
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if parsed, err := time.Parse(layout, text); err == nil {
				return parsed
			}
		}
	case float64:
		if reset > 0 {
			if reset > 1e12 {
				return time.UnixMilli(int64(reset))
			}
			return time.Unix(int64(reset), 0)
		}
	}
	return time.Time{}
}

// parseMistralBillingBudget reads the allowances out of the public billing
// endpoint's answer. The endpoint reports one budget per plan side, each with its
// own plan amount and reset date: the Vibe side is the "Included Vibe & Studio
// usage" figure, the API side the API plan of the same key. A plan whose API side
// carries no amount has no API allowance, so the answer reports the Vibe side
// alone; an answer that carries neither side is an error.
func parseMistralBillingBudget(body []byte) ([]MistralBudget, bool, error) {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, false, fmt.Errorf("decode Mistral billing allowance: %w", err)
	}
	vibe := newMistralBudgetFromObject(mistralObject(raw["vibe_budget"]))
	if vibe != nil {
		vibe.Scope = MistralBudgetScopeVibe
	}
	api := newMistralBudgetFromObject(mistralObject(raw["api_budget"]))
	if api != nil {
		api.Scope = MistralBudgetScopeAPI
	}
	budgets := make([]MistralBudget, 0, 2)
	if vibe != nil {
		budgets = append(budgets, *vibe)
	}
	// An API side without a plan amount is not an API allowance: the endpoint
	// reports usage_percentage 0 for it on every account, and a budget of zero
	// dollars would make the channel look exhausted.
	if api != nil && api.LimitUSD > 0 {
		budgets = append(budgets, *api)
	}
	if len(budgets) == 0 {
		return nil, false, errors.New("Mistral billing endpoint reported no monthly allowance")
	}
	// PAYG is read from the Vibe side, which is the side the console renders and
	// the one the answer carried before a plan split; the API side answers it only
	// when the answer carries no Vibe side.
	paygSide := mistralObject(raw["vibe_budget"])
	if vibe == nil {
		paygSide = mistralObject(raw["api_budget"])
	}
	payg, _ := mistralField(paygSide, "payg_enabled", "paygEnabled").(bool)
	return budgets, payg, nil
}

// newMistralBudgetFromObject reads one allowance out of a decoded object.
func newMistralBudgetFromObject(payload map[string]any) *MistralBudget {
	percentage, ok := mistralNumber(mistralField(payload, "usage_percentage", "usagePercentage"))
	if !ok || percentage < 0 {
		return nil
	}
	limit, _ := mistralNumber(mistralField(payload, "initial_budget", "initialBudget"))
	return &MistralBudget{
		UsagePercentage: percentage,
		LimitUSD:        limit,
		ResetAt:         mistralResetTime(mistralField(payload, "reset_at", "resetAt")),
	}
}

func mistralObject(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func mistralEnvOrDefault(name string, fallback string) string {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	return value
}
