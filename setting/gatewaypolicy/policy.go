// Package gatewaypolicy holds the validated settings shared by relay and admin nodes.
package gatewaypolicy

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
)

const OptionKey = "gateway_policy.rules"

type Policy struct {
	Enabled       bool    `json:"enabled"`
	PublicFetch   bool    `json:"public_fetch"`
	SummaryModel  string  `json:"summary_model"`
	SummaryGroup  string  `json:"summary_group"`
	Health        bool    `json:"health"`
	CacheDiff     bool    `json:"cache_diff"`
	Replay        bool    `json:"replay"`
	SamplePercent int     `json:"sample_percent"`
	ShadowQuota   int     `json:"shadow_quota"`
	IntentModel   string  `json:"intent_model"`
	IntentGroup   string  `json:"intent_group"`
	Routes        []Route `json:"routes"`
	Limits        []Limit `json:"limits"`
}
type Route struct {
	Name      string   `json:"name"`
	Groups    []string `json:"groups,omitempty"`
	TokenIDs  []int    `json:"token_ids,omitempty"`
	Members   []Member `json:"members"`
	PeakStart int      `json:"peak_start,omitempty"`
	PeakEnd   int      `json:"peak_end,omitempty"`
	Prune     bool     `json:"prune,omitempty"`
}
type Member struct {
	Model   string `json:"model"`
	Context int    `json:"context"`
	Vision  bool   `json:"vision,omitempty"`
	Cheap   bool   `json:"cheap,omitempty"`
}
type Limit struct {
	Group   string `json:"group,omitempty"`
	TokenID int    `json:"token_id,omitempty"`
	Round   int    `json:"round,omitempty"`
	Session int    `json:"session,omitempty"`
}

func Defaults() Policy {
	return Policy{Enabled: true, Health: true, CacheDiff: true, Replay: true, SamplePercent: 1, Routes: []Route{}, Limits: []Limit{}}
}

var current atomic.Pointer[Policy]

func init()                 { Publish(Defaults()) }
func Publish(policy Policy) { current.Store(&policy) }
func Get() Policy           { return *current.Load() }

func Parse(raw string) (Policy, error) {
	policy := Defaults()
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") || decoder.Decode(&policy) != nil || decoder.Decode(new(any)) != io.EOF {
		return Policy{}, fmt.Errorf("invalid gateway policy document")
	}
	if policy.SamplePercent < 0 || policy.SamplePercent > 100 || policy.ShadowQuota < 0 || policy.ShadowQuota > 1<<31-1 {
		return Policy{}, fmt.Errorf("invalid sampling rate or shadow quota")
	}
	if policy.IntentModel != "" && !common.IsSystemOneModel(policy.IntentModel) {
		return Policy{}, fmt.Errorf("intent model must support System One")
	}
	for _, limit := range policy.Limits {
		if limit.TokenID < 0 || limit.Round < 0 || limit.Session < 0 || limit.Round > 1<<31-1 || limit.Session > 1<<31-1 || limit.Round+limit.Session == 0 {
			return Policy{}, fmt.Errorf("invalid gateway quota limit")
		}
	}
	return policy, validateRoutes(policy)
}

func validateRoutes(policy Policy) error {
	names := map[string]bool{}
	for _, route := range policy.Routes {
		if route.Name == "" || strings.ContainsAny(route.Name, " /\t\n\r") || names[route.Name] || common.IsSystemOneModel(route.Name) || len(route.Members) == 0 {
			return fmt.Errorf("invalid or duplicate virtual model %q", route.Name)
		}
		names[route.Name] = true
	}
	for _, route := range policy.Routes {
		if route.PeakStart < 0 || route.PeakStart > 23 || route.PeakEnd < 0 || route.PeakEnd > 24 {
			return fmt.Errorf("invalid peak hours")
		}
		for _, id := range route.TokenIDs {
			if id <= 0 {
				return fmt.Errorf("invalid route token")
			}
		}
		strong := false
		for _, member := range route.Members {
			if strings.TrimSpace(member.Model) == "" || names[member.Model] || common.IsSystemOneModel(member.Model) || member.Context <= 0 {
				return fmt.Errorf("invalid member of %q", route.Name)
			}
			strong = strong || !member.Cheap
		}
		if !strong {
			return fmt.Errorf("virtual model %q needs a strong member", route.Name)
		}
	}
	if names[policy.SummaryModel] {
		return fmt.Errorf("summary model must be concrete")
	}
	return nil
}
