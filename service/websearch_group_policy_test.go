package service

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/websearch_setting"

	"github.com/stretchr/testify/assert"
)

// TestWebSearchGroupPolicyContractMapsConsolePaths pins the one mapping every
// reader of the contract shares: a console playground path serves the same
// contract as the API path it relays, so the group's provider rule applies to
// both. A path outside the console namespace keeps its own contract.
func TestWebSearchGroupPolicyContractMapsConsolePaths(t *testing.T) {
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/pg/tools/search", websearch_setting.ContractToolsSearch},
		{"/pg/tools/fetch", websearch_setting.ContractToolsFetch},
		{"/pg/alpha/search", websearch_setting.ContractAlphaSearch},
		{"/pg/moonshot.service/v1/search", websearch_setting.ContractMoonshotSearch},
		{"/pg/moonshot.service/v1/fetch", websearch_setting.ContractMoonshotFetch},
		{"/v1/tools/search", websearch_setting.ContractToolsSearch},
		{"/v1/tools/fetch", websearch_setting.ContractToolsFetch},
		{"/v1/alpha/search", websearch_setting.ContractAlphaSearch},
		{"/moonshot.service/v1/search", websearch_setting.ContractMoonshotSearch},
		{"/moonshot.service/v1/fetch", websearch_setting.ContractMoonshotFetch},
		{"/v1/chat/completions", ""},
		{"/pg/chat/completions", ""},
		{"/pg/systemone/v1/systemone", ""},
		{"/pgx/tools/search", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			assert.Equal(t, tc.want, webSearchGroupPolicyContract(tc.path))
		})
	}
}
