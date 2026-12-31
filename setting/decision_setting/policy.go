// Package decision_setting holds the immutable, validated decision alias snapshot.
package decision_setting

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
)

const EnabledKey = "decision_setting.enabled"
const AliasesKey = "decision_setting.aliases"

type Member struct {
	Model    string `json:"model"`
	Provider string `json:"provider,omitempty"`
}
type Alias struct {
	Name     string   `json:"name"`
	Members  []Member `json:"members"`
	Failover bool     `json:"cross_provider_failover,omitempty"`
}
type Policy struct {
	Enabled bool
	Aliases map[string]Alias
	version string
}

var active atomic.Pointer[Policy]

func init()                  { Publish(&Policy{Enabled: true}) }
func Publish(policy *Policy) { active.Store(policy) }
func Get() *Policy           { return active.Load() }
func Version() string        { return Get().version }
func valid(name string) bool {
	return name != "" && len(name) <= 255 && !strings.ContainsAny(name, " \t\n\r,?#") && !strings.Contains(name, "..")
}
func Parse(options map[string]string) (*Policy, error) {
	enabled, err := strconv.ParseBool(options[EnabledKey])
	if err != nil {
		return nil, err
	}
	var aliases []Alias
	raw := options[AliasesKey]
	if err = json.Unmarshal([]byte(raw), &aliases); err != nil {
		return nil, err
	}
	policy := &Policy{Enabled: enabled, Aliases: map[string]Alias{}, version: fmt.Sprintf("%x", sha256.Sum256([]byte(options[EnabledKey]+raw)))}
	for _, alias := range aliases {
		if !valid(alias.Name) || len(alias.Members) == 0 || len(alias.Members) > 64 || policy.Aliases[alias.Name].Name != "" {
			return nil, fmt.Errorf("invalid decision alias %q", alias.Name)
		}
		policy.Aliases[alias.Name] = alias
	}
	for _, alias := range aliases {
		seen := map[Member]bool{}
		for _, member := range alias.Members {
			if !valid(member.Model) || policy.Aliases[member.Model].Name != "" || seen[member] {
				return nil, fmt.Errorf("invalid decision member %q", member.Model)
			}
			seen[member] = true
		}
	}
	return policy, nil
}
