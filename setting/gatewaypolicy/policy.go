// Package gatewaypolicy holds the validated settings shared by relay and admin nodes.
package gatewaypolicy

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync/atomic"

	"github.com/186526/new-api/common"
)

const OptionKey = "gateway_policy.rules"

type TrafficExperiment struct {
	Version   string `json:"version"`
	Mode      string `json:"mode"`
	Model     string `json:"model"`
	ChannelID int    `json:"channel_id"`
	Percent   int    `json:"percent"`
	UserID    int    `json:"user_id,omitempty"`
	TokenID   int    `json:"token_id,omitempty"`
	Group     string `json:"group,omitempty"`
}

type ExactCachePolicy struct {
	Version string   `json:"version"`
	Models  []string `json:"models"`
}

type Policy struct {
	Experiments   []TrafficExperiment `json:"experiments,omitempty"`
	ExactCache    *ExactCachePolicy   `json:"exact_cache,omitempty"`
	Enabled       bool                `json:"enabled"`
	PublicFetch   bool                `json:"public_fetch"`
	SummaryModel  string              `json:"summary_model"`
	SummaryGroup  string              `json:"summary_group"`
	Health        bool                `json:"health"`
	HealthEWMA    bool                `json:"health_ewma,omitempty"`
	CacheDiff     bool                `json:"cache_diff"`
	Replay        bool                `json:"replay"`
	ReplayCapture *bool               `json:"replay_capture,omitempty"`
	SamplePercent int                 `json:"sample_percent"`
	ShadowQuota   int                 `json:"shadow_quota"`
	IntentModel   string              `json:"intent_model"`
	IntentGroup   string              `json:"intent_group"`
	Routes        []Route             `json:"routes"`
	Limits        []Limit             `json:"limits"`
	Rolling       []RollingLimit      `json:"rolling,omitempty"`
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
type RollingLimit struct {
	Group   string `json:"group,omitempty"`
	TokenID int    `json:"token_id,omitempty"`
	UserID  int    `json:"user_id,omitempty"`
	Window  string `json:"window"`
	Quota   int    `json:"quota"`
}

func (rule RollingLimit) Seconds() int {
	switch rule.Window {
	case "1h":
		return 3600
	case "24h":
		return 86400
	case "7d":
		return 7 * 86400
	case "30d":
		return 30 * 86400
	}
	return 0
}

func (rule RollingLimit) valid() bool {
	dimensions := 0
	if rule.UserID > 0 {
		dimensions++
	}
	if rule.TokenID > 0 {
		dimensions++
	}
	if rule.Group != "" {
		dimensions++
	}
	return dimensions == 1 && rule.TokenID >= 0 && rule.UserID >= 0 && strings.TrimSpace(rule.Group) == rule.Group && rule.Seconds() > 0 && rule.Quota > 0 && rule.Quota <= common.MaxQuota
}

type Limit struct {
	Group   string `json:"group,omitempty"`
	TokenID int    `json:"token_id,omitempty"`
	Round   int    `json:"round,omitempty"`
	Session int    `json:"session,omitempty"`
}

func (policy Policy) CaptureEnabled() bool {
	return policy.Enabled && policy.Replay && (policy.ReplayCapture == nil || *policy.ReplayCapture)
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
	if policy.ReplayCapture == nil {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &fields); err != nil || fields["replay_capture"] != nil {
			return Policy{}, fmt.Errorf("invalid replay_capture")
		}
	}
	if policy.SamplePercent < 0 || policy.SamplePercent > 100 || policy.ShadowQuota < 0 || policy.ShadowQuota > 1<<31-1 {
		return Policy{}, fmt.Errorf("invalid sampling rate or shadow quota")
	}
	if len(policy.IntentModel) > 255 || strings.ContainsAny(policy.IntentModel, " \t\n\r,?#") || strings.Contains(policy.IntentModel, "..") {
		return Policy{}, fmt.Errorf("invalid intent model")
	}
	for _, limit := range policy.Limits {
		if limit.TokenID < 0 || limit.Round < 0 || limit.Session < 0 || limit.Round > 1<<31-1 || limit.Session > 1<<31-1 || limit.Round+limit.Session == 0 {
			return Policy{}, fmt.Errorf("invalid gateway quota limit")
		}
	}
	for _, rule := range policy.Rolling {
		if !rule.valid() {
			return Policy{}, fmt.Errorf("invalid rolling budget")
		}
	}
	if len(policy.Experiments) > 128 {
		return Policy{}, fmt.Errorf("too many traffic experiments")
	}
	versions := map[string]bool{}
	for _, experiment := range policy.Experiments {
		if experiment.Version == "" || versions[experiment.Version] || len(experiment.Version) > 64 ||
			experiment.Mode != "canary" && experiment.Mode != "mirror" ||
			strings.TrimSpace(experiment.Model) == "" || experiment.ChannelID <= 0 ||
			experiment.Percent < 0 || experiment.Percent > 100 || experiment.UserID < 0 || experiment.TokenID < 0 {
			return Policy{}, fmt.Errorf("invalid traffic experiment")
		}
		versions[experiment.Version] = true
	}
	if cache := policy.ExactCache; cache != nil {
		if cache.Version == "" || len(cache.Version) > 64 || len(cache.Models) == 0 {
			return Policy{}, fmt.Errorf("invalid exact cache policy")
		}
		for _, name := range cache.Models {
			if strings.TrimSpace(name) == "" {
				return Policy{}, fmt.Errorf("invalid exact cache model")
			}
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
