package dto

import (
	"fmt"
	"slices"
	"strings"

	"github.com/186526/new-api/relaykit/types"
)

// ValidateHTTPTransport validates save-time HTTP transport channel settings
// and the per-request image limits.
func (s *ChannelSettings) ValidateHTTPTransport() error {
	if s == nil {
		return nil
	}
	if err := s.Decision.Validate(); err != nil {
		return err
	}
	protocol := strings.ToLower(strings.TrimSpace(s.HTTPProtocol))
	switch protocol {
	case "", HTTPProtocolAuto, HTTPProtocolHTTP1:
	default:
		return fmt.Errorf("invalid http_protocol: %s", s.HTTPProtocol)
	}
	if s.HTTP2ConnectionShards < 0 || s.HTTP2ConnectionShards > MaxHTTP2ConnectionShards {
		return fmt.Errorf("invalid http2_connection_shards: %d", s.HTTP2ConnectionShards)
	}
	if s.ResponseHeaderTimeoutSeconds < 0 || s.ResponseHeaderTimeoutSeconds > MaxResponseHeaderTimeoutSeconds {
		return fmt.Errorf("invalid response_header_timeout_seconds: %d", s.ResponseHeaderTimeoutSeconds)
	}
	if s.ResponseHeaderTimeoutRetrySeconds < 0 || s.ResponseHeaderTimeoutRetrySeconds > MaxResponseHeaderTimeoutSeconds {
		return fmt.Errorf("invalid response_header_timeout_retry_seconds: %d", s.ResponseHeaderTimeoutRetrySeconds)
	}
	if s.MaxImagesPerRequest < 0 {
		return fmt.Errorf("invalid max_images_per_request: %d", s.MaxImagesPerRequest)
	}
	modelNames := make([]string, 0, len(s.MaxImagesPerModel))
	for name := range s.MaxImagesPerModel {
		modelNames = append(modelNames, name)
	}
	slices.Sort(modelNames)
	for _, name := range modelNames {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("invalid max_images_per_model: empty model name")
		}
		if limit := s.MaxImagesPerModel[name]; limit < 0 {
			return fmt.Errorf("invalid max_images_per_model[%s]: %d", name, limit)
		}
	}
	if protocol == HTTPProtocolHTTP1 && s.HTTP2ConnectionShards > 1 {
		return fmt.Errorf("http2_connection_shards must be 1 when http_protocol is http1")
	}
	provider := strings.ToLower(strings.TrimSpace(s.WebSearchProvider))
	switch provider {
	case "", WebSearchProviderAntigravity, WebSearchProviderDeepSeek, WebSearchProviderExa, WebSearchProviderLocal:
	default:
		return fmt.Errorf("invalid websearch_provider: %s", s.WebSearchProvider)
	}
	switch strings.ToLower(strings.TrimSpace(s.ServerSearch)) {
	case "", ServerSearchFallback, ServerSearchAlways:
	default:
		return fmt.Errorf("invalid server_search: %s", s.ServerSearch)
	}
	if s.WebSearchCacheTTLSeconds < -1 {
		return fmt.Errorf("invalid websearch_cache_ttl_seconds: %d", s.WebSearchCacheTTLSeconds)
	}
	if s.WebSearchFetchCacheTTLSeconds < -1 {
		return fmt.Errorf("invalid websearch_fetch_cache_ttl_seconds: %d", s.WebSearchFetchCacheTTLSeconds)
	}
	switch strings.ToLower(strings.TrimSpace(s.MistralBillingLedger)) {
	case "", VibeLedgerSettingAuto, string(LedgerVibe), string(LedgerAPI):
	default:
		return fmt.Errorf("invalid mistral_billing_ledger: %s", s.MistralBillingLedger)
	}
	switch strings.ToLower(strings.TrimSpace(s.MistralAffinityMode)) {
	case "", MistralAffinityToken, MistralAffinitySession:
	default:
		return fmt.Errorf("invalid mistral_affinity_mode: %s", s.MistralAffinityMode)
	}
	if s.MistralMonthlyLimitUSD < 0 {
		return fmt.Errorf("invalid mistral_monthly_limit_usd: %v", s.MistralMonthlyLimitUSD)
	}
	if s.AntigravityClientImpersonation < 0 || s.AntigravityClientImpersonation > 3 {
		return fmt.Errorf("invalid antigravity_client_impersonation: %d", s.AntigravityClientImpersonation)
	}
	switch strings.ToLower(strings.TrimSpace(s.ResponsesCompaction)) {
	case "", ResponsesCompactionNative, ResponsesCompactionChat:
	default:
		return fmt.Errorf("invalid responses_compaction: %s", s.ResponsesCompaction)
	}
	return nil
}

// ValidateToolLossPolicy validates the channel-level tool-loss policy. Empty
// keeps the default allow policy.
func (s *ChannelOtherSettings) ValidateToolLossPolicy() error {
	if s == nil {
		return nil
	}
	switch strings.TrimSpace(s.ToolLossPolicy) {
	case "", string(types.ConversionLossPolicyAllow), string(types.ConversionLossPolicySafe), string(types.ConversionLossPolicyStrict):
		return nil
	default:
		return fmt.Errorf("invalid tool_loss_policy: %s", s.ToolLossPolicy)
	}
}
