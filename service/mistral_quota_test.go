package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// paidKeyBudgetAnswer is the answer the channel's own key gave on 2026-11-21:
// 1.238795712% of the merged 150 USD allowance used, which leaves about 148.14
// USD, next to an API side of 0.00018766% of 15 USD.
const paidKeyBudgetAnswer = `{"vibe_budget":{"usage_percentage":1.238795712,"initial_budget":150.0,"currency":"USD","reset_at":"2026-12-01T00:00:00Z","payg_enabled":false},"api_budget":{"usage_percentage":0.00018766,"initial_budget":15.0,"currency":"USD","reset_at":"2026-12-01T00:00:00Z","payg_enabled":false}}`

// newMistralSourceServer serves one answer per path, and records the order the
// paths were asked for so a test can require that only the billing endpoint was
// reached. A path mapped to an empty answer is refused with 401, which is what a
// rotated key answers.
func newMistralSourceServer(t *testing.T, answers map[string]string) (*httptest.Server, *[]string) {
	t.Helper()
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		answer, ok := answers[r.URL.Path]
		if !ok {
			http.Error(w, "unexpected path", http.StatusInternalServerError)
			return
		}
		if answer == "" {
			http.Error(w, `{"message":"Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	return server, &asked
}

func newMistralTestClient(serverURL string) *MistralQuotaClient {
	return &MistralQuotaClient{
		APIBaseURL: serverURL,
		HTTPClient: newMistralHTTPClient(),
	}
}

// TestFetchMistralQuotaReadsTheKeyBudget requires the merged allowance to come
// from the public billing endpoint with the key the channel carries, and requires
// that no other endpoint is asked: the key is the only credential the allowance is
// read with.
func TestFetchMistralQuotaReadsTheKeyBudget(t *testing.T) {
	server, asked := newMistralSourceServer(t, map[string]string{
		mistralBillingBudgetPath: paidKeyBudgetAnswer,
	})

	quota, err := newMistralTestClient(server.URL).Fetch(context.Background(), MistralQuotaAccount{
		Channel: "Mistral (pro)", ChannelKey: "mstrl_channel", MonthlyLimitUSD: 150,
	})
	if err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	if got, want := mistralBudgetScopes(quota.Budgets), []string{MistralBudgetScopeVibe, MistralBudgetScopeAPI}; !equalPaths(got, want) {
		t.Fatalf("budget scopes = %v, want %v: the key answer carries a Vibe and an API side", got, want)
	}
	vibe := quota.Budgets[0]
	if vibe.UsagePercentage != 1.238795712 {
		t.Errorf("vibe usage percentage = %v, want the key endpoint's 1.238795712", vibe.UsagePercentage)
	}
	if vibe.LimitUSD != 150 {
		t.Errorf("vibe plan amount = %v, want the 150 the key endpoint reports", vibe.LimitUSD)
	}
	wantReset := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if !vibe.ResetAt.Equal(wantReset) {
		t.Errorf("ResetAt = %v, want %v", vibe.ResetAt, wantReset)
	}
	if api := quota.Budgets[1]; api.UsagePercentage != 0.00018766 || api.LimitUSD != 15 {
		t.Errorf("api budget = %#v, want 0.00018766%% of 15", api)
	}
	if want := []string{mistralBillingBudgetPath}; !equalPaths(*asked, want) {
		t.Errorf("paths asked = %v, want %v", *asked, want)
	}
}

// TestFetchMistralQuotaSendsTheChannelKey requires the allowance to be read with
// the key the account carries: on 2026-11-21 the key of channel 16 answered
// 1.238795712% of 150 USD, about 148.14 USD left, and a request that sent another
// key reported nothing left.
func TestFetchMistralQuotaSendsTheChannelKey(t *testing.T) {
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(paidKeyBudgetAnswer))
	}))
	t.Cleanup(server.Close)

	quota, err := newMistralTestClient(server.URL).Fetch(context.Background(), MistralQuotaAccount{
		Channel: "Mistral Vibe (xu.bo)", ChannelKey: "mstrl_channel", MonthlyLimitUSD: 150,
	})
	if err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	if authorization != "Bearer mstrl_channel" {
		t.Errorf("Authorization = %q, want the channel key", authorization)
	}
	if len(quota.Budgets) == 0 {
		t.Fatal("Budgets = empty, want the channel key's answer")
	}
	vibe := quota.Budgets[0]
	remaining := vibe.LimitUSD * (1 - vibe.UsagePercentage/100)
	if want := 148.14; remaining < want-0.01 || remaining > want+0.01 {
		t.Errorf("vibe remaining = %v USD, want about %v USD", remaining, want)
	}
}

// TestFetchMistralQuotaReportsARejectedKeyWhenNoSourceAnswers requires a refused
// key to surface the auth error, so the balance path reports an error instead of
// publishing a zero balance for a channel whose key was rotated.
func TestFetchMistralQuotaReportsARejectedKeyWhenNoSourceAnswers(t *testing.T) {
	server, _ := newMistralSourceServer(t, map[string]string{mistralBillingBudgetPath: ""})

	_, err := newMistralTestClient(server.URL).Fetch(context.Background(), MistralQuotaAccount{
		Channel: "Mistral (key only)", ChannelKey: "mstrl_rotated", MonthlyLimitUSD: 150,
	})
	var authErr *MistralQuotaAuthError
	if !errors.As(err, &authErr) || authErr.Status != http.StatusUnauthorized {
		t.Fatalf("Fetch() error = %v, want MistralQuotaAuthError with status 401", err)
	}
	if authErr.Credential != mistralCredentialKey {
		t.Errorf("credential = %q, want the API key to be named", authErr.Credential)
	}
}

// TestFetchMistralQuotaRequiresAKey requires an account without a key to be an
// error without a request: the endpoint cannot answer an allowance to no
// credential, and a zero would read as an exhausted plan.
func TestFetchMistralQuotaRequiresAKey(t *testing.T) {
	var asked int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
	}))
	t.Cleanup(server.Close)

	if _, err := newMistralTestClient(server.URL).Fetch(context.Background(), MistralQuotaAccount{
		Channel: "Mistral (no key)",
	}); err == nil {
		t.Fatal("Fetch() error = nil, want an account without a key to be rejected")
	}
	if asked != 0 {
		t.Errorf("requests = %d, want none for an account without a key", asked)
	}
}

func equalPaths(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

// mistralBudgetScopes lists the scopes of the budgets in the order they were
// reported, so a test can require both plan sides and their order.
func mistralBudgetScopes(budgets []MistralBudget) []string {
	scopes := make([]string, 0, len(budgets))
	for _, budget := range budgets {
		scopes = append(scopes, budget.Scope)
	}
	return scopes
}

// TestParseMistralBillingBudgetReadsBothSides requires the public endpoint's
// answer to report one budget per plan side, each with its own scope, plan amount
// and reset date: the #17 answer of 2026-11-29 carried a Vibe side at 88.39% of
// its plan and an API side at 100% of 15 USD, and keeping only one of them made
// the other unreadable.
func TestParseMistralBillingBudgetReadsBothSides(t *testing.T) {
	const twoLedgerAnswer = `{"vibe_budget":{"usage_percentage":88.39,"initial_budget":150,"currency":"USD","reset_at":"2026-12-01T00:00:00Z","payg_enabled":true},"api_budget":{"usage_percentage":100,"initial_budget":15,"currency":"USD","reset_at":"2026-12-15T00:00:00Z","payg_enabled":false}}`
	budgets, payg, err := parseMistralBillingBudget([]byte(twoLedgerAnswer))
	if err != nil {
		t.Fatalf("parseMistralBillingBudget() error: %v", err)
	}
	if got, want := mistralBudgetScopes(budgets), []string{MistralBudgetScopeVibe, MistralBudgetScopeAPI}; !equalPaths(got, want) {
		t.Fatalf("scopes = %v, want %v", got, want)
	}
	vibe, api := budgets[0], budgets[1]
	if vibe.UsagePercentage != 88.39 || vibe.LimitUSD != 150 {
		t.Errorf("vibe budget = %#v, want 88.39%% of 150", vibe)
	}
	if api.UsagePercentage != 100 || api.LimitUSD != 15 {
		t.Errorf("api budget = %#v, want 100%% of 15", api)
	}
	if want := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC); !api.ResetAt.Equal(want) {
		t.Errorf("api reset = %v, want its own %v", api.ResetAt, want)
	}
	if !payg {
		t.Error("PaygEnabled = false, want the Vibe side's true to carry over")
	}
}

// TestParseMistralBillingBudgetDropsAnAPISideWithoutAPlan requires an API side
// whose plan amount is zero to produce no budget: the endpoint reports
// usage_percentage 0 alongside initial_budget 0 for every account without an API
// plan, and a budget of zero dollars would read as an exhausted allowance.
func TestParseMistralBillingBudgetDropsAnAPISideWithoutAPlan(t *testing.T) {
	const studioKeyAnswer = `{"vibe_budget":{"usage_percentage":100,"initial_budget":150,"currency":"USD","reset_at":"2026-12-01T00:00:00Z"},"api_budget":{"usage_percentage":0.0,"initial_budget":0,"currency":"USD","reset_at":"2026-12-01T00:00:00Z"}}`
	budgets, _, err := parseMistralBillingBudget([]byte(studioKeyAnswer))
	if err != nil {
		t.Fatalf("parseMistralBillingBudget() error: %v", err)
	}
	if got, want := mistralBudgetScopes(budgets), []string{MistralBudgetScopeVibe}; !equalPaths(got, want) {
		t.Fatalf("scopes = %v, want %v: an API side without an amount is no API allowance", got, want)
	}
	if budgets[0].UsagePercentage != 100 {
		t.Errorf("vibe usage = %v, want the reported 100%%", budgets[0].UsagePercentage)
	}
}

// TestParseMistralBillingBudgetReadsTheAPISideAlone requires an answer whose Vibe
// side carries nothing to report the API side, with that side's PAYG flag, and an
// answer with neither side to be an error.
func TestParseMistralBillingBudgetReadsTheAPISideAlone(t *testing.T) {
	budgets, payg, err := parseMistralBillingBudget([]byte(`{"vibe_budget":{},"api_budget":{"usage_percentage":40,"initial_budget":15,"payg_enabled":true}}`))
	if err != nil {
		t.Fatalf("parseMistralBillingBudget() error: %v", err)
	}
	if got, want := mistralBudgetScopes(budgets), []string{MistralBudgetScopeAPI}; !equalPaths(got, want) {
		t.Fatalf("scopes = %v, want %v", got, want)
	}
	if budgets[0].UsagePercentage != 40 || budgets[0].LimitUSD != 15 {
		t.Errorf("api budget = %#v, want 40%% of 15", budgets[0])
	}
	if !payg {
		t.Error("PaygEnabled = false, want the API side's flag when the answer carries no Vibe side")
	}

	for _, body := range []string{
		`{"usage_percentage":0,"initial_budget":0}`,
		`{}`,
		`{"vibe_budget":{},"api_budget":{"usage_percentage":100,"initial_budget":0}}`,
	} {
		if _, _, err := parseMistralBillingBudget([]byte(body)); err == nil {
			t.Fatalf("parseMistralBillingBudget(%s) error = nil, want an error when no side is reported", body)
		}
	}
}

// TestApplyMistralAccountLimitsKeepsAReportedAmount requires a plan amount the
// endpoint reported to survive, and the configured amount to fill in only a
// missing one. Every budget of the account is filled in and clamped on its own.
func TestApplyMistralAccountLimitsKeepsAReportedAmount(t *testing.T) {
	quota := &MistralQuota{Budgets: []MistralBudget{
		{Scope: MistralBudgetScopeVibe, UsagePercentage: 65.79, LimitUSD: 150},
	}}
	applyMistralAccountLimits(MistralQuotaAccount{MonthlyLimitUSD: 10}, quota)
	if quota.Budgets[0].LimitUSD != 150 {
		t.Errorf("plan amount = %v, want the endpoint's 150 to survive a configured 10", quota.Budgets[0].LimitUSD)
	}

	quota = &MistralQuota{Budgets: []MistralBudget{
		{Scope: MistralBudgetScopeVibe, UsagePercentage: 65.79},
	}}
	applyMistralAccountLimits(MistralQuotaAccount{MonthlyLimitUSD: 150}, quota)
	if quota.Budgets[0].LimitUSD != 150 {
		t.Errorf("plan amount = %v, want the configured 150", quota.Budgets[0].LimitUSD)
	}

	quota = &MistralQuota{Budgets: []MistralBudget{
		{Scope: MistralBudgetScopeVibe, UsagePercentage: 140, LimitUSD: 150},
		{Scope: MistralBudgetScopeAPI, UsagePercentage: -5, LimitUSD: 15},
	}}
	applyMistralAccountLimits(MistralQuotaAccount{}, quota)
	if quota.Budgets[0].UsagePercentage != 100 {
		t.Errorf("vibe usage percentage = %v, want it held at 100", quota.Budgets[0].UsagePercentage)
	}
	if quota.Budgets[1].UsagePercentage != 0 {
		t.Errorf("api usage percentage = %v, want it held at 0", quota.Budgets[1].UsagePercentage)
	}
}
