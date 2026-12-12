package service

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// HTTPTransportPolicy is the runtime-normalized outbound HTTP transport policy
// for a channel. Unknown or out-of-range stored values are clamped safely.
type HTTPTransportPolicy struct {
	Protocol              string // dto.HTTPProtocolAuto or dto.HTTPProtocolHTTP1
	Shards                int    // 1..dto.MaxHTTP2ConnectionShards
	TLSInsecureSkipVerify bool
	// PreferIPv4 wraps the dialer to try IPv4 before the normal addresses.
	PreferIPv4 bool
	// ResponseHeaderTimeoutSeconds overrides the global header wait when set.
	ResponseHeaderTimeoutSeconds int
	// ResponseHeaderTimeoutRetrySeconds overrides the header wait of a second
	// and later attempt when set; 0 falls back to the global retry budget.
	ResponseHeaderTimeoutRetrySeconds int
}

var httpTransportPolicyWarnings sync.Map

func defaultHTTPTransportPolicy() HTTPTransportPolicy {
	return HTTPTransportPolicy{
		Protocol: dto.HTTPProtocolAuto,
		Shards:   1,
	}
}

// NormalizeHTTPTransportPolicy converts channel settings into a safe runtime policy.
// Invalid stored values never panic; they clamp to defaults and warn once per bad value.
func NormalizeHTTPTransportPolicy(settings dto.ChannelSettings) HTTPTransportPolicy {
	policy := defaultHTTPTransportPolicy()
	policy.TLSInsecureSkipVerify = settings.TLSInsecureSkipVerify
	policy.PreferIPv4 = settings.PreferIPv4
	policy.ResponseHeaderTimeoutSeconds = settings.ResponseHeaderTimeoutSeconds
	policy.ResponseHeaderTimeoutRetrySeconds = settings.ResponseHeaderTimeoutRetrySeconds

	protocol := strings.ToLower(strings.TrimSpace(settings.HTTPProtocol))
	switch protocol {
	case "", dto.HTTPProtocolAuto:
		policy.Protocol = dto.HTTPProtocolAuto
	case dto.HTTPProtocolHTTP1:
		policy.Protocol = dto.HTTPProtocolHTTP1
	default:
		warnHTTPTransportPolicyOnce("http_protocol", settings.HTTPProtocol)
		policy.Protocol = dto.HTTPProtocolAuto
	}

	shards := settings.HTTP2ConnectionShards
	switch {
	case shards == 0:
		policy.Shards = 1
	case shards < 1:
		warnHTTPTransportPolicyOnce("http2_connection_shards", fmt.Sprintf("%d", shards))
		policy.Shards = 1
	case shards > dto.MaxHTTP2ConnectionShards:
		warnHTTPTransportPolicyOnce("http2_connection_shards", fmt.Sprintf("%d", shards))
		policy.Shards = dto.MaxHTTP2ConnectionShards
	default:
		policy.Shards = shards
	}

	if policy.Protocol == dto.HTTPProtocolHTTP1 {
		if settings.HTTP2ConnectionShards > 1 {
			warnHTTPTransportPolicyOnce(
				"http_protocol+http2_connection_shards",
				fmt.Sprintf("%s+%d", dto.HTTPProtocolHTTP1, settings.HTTP2ConnectionShards),
			)
		}
		policy.Shards = 1
	}
	if policy.Shards < 1 {
		policy.Shards = 1
	}
	if policy.ResponseHeaderTimeoutSeconds < 0 {
		warnHTTPTransportPolicyOnce("response_header_timeout_seconds", fmt.Sprintf("%d", policy.ResponseHeaderTimeoutSeconds))
		policy.ResponseHeaderTimeoutSeconds = 0
	}
	if policy.ResponseHeaderTimeoutSeconds > dto.MaxResponseHeaderTimeoutSeconds {
		warnHTTPTransportPolicyOnce("response_header_timeout_seconds", fmt.Sprintf("%d", policy.ResponseHeaderTimeoutSeconds))
		policy.ResponseHeaderTimeoutSeconds = dto.MaxResponseHeaderTimeoutSeconds
	}
	if policy.ResponseHeaderTimeoutRetrySeconds < 0 {
		warnHTTPTransportPolicyOnce("response_header_timeout_retry_seconds", fmt.Sprintf("%d", policy.ResponseHeaderTimeoutRetrySeconds))
		policy.ResponseHeaderTimeoutRetrySeconds = 0
	}
	if policy.ResponseHeaderTimeoutRetrySeconds > dto.MaxResponseHeaderTimeoutSeconds {
		warnHTTPTransportPolicyOnce("response_header_timeout_retry_seconds", fmt.Sprintf("%d", policy.ResponseHeaderTimeoutRetrySeconds))
		policy.ResponseHeaderTimeoutRetrySeconds = dto.MaxResponseHeaderTimeoutSeconds
	}
	return policy
}

// WithHeaderAttempt returns the policy of one relay attempt: the first attempt
// keeps the configured header wait, later attempts use the retry budget.
func (p HTTPTransportPolicy) WithHeaderAttempt(retryIndex int) HTTPTransportPolicy {
	if retryIndex <= 0 {
		return p
	}
	retry := p.ResponseHeaderTimeoutRetrySeconds
	if retry <= 0 {
		retry = common.RelayResponseHeaderTimeoutRetry
	}
	if retry <= 0 {
		retry = p.ResponseHeaderTimeoutSeconds
	}
	if retry <= 0 {
		return p
	}
	p.ResponseHeaderTimeoutSeconds = min(retry, dto.MaxResponseHeaderTimeoutSeconds)
	return p
}

func warnHTTPTransportPolicyOnce(field, value string) {
	key := field + "=" + value
	if _, loaded := httpTransportPolicyWarnings.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	logger.LogWarn(
		context.Background(),
		common.LogText("invalid channel http transport setting clamped: %s=%q", field, value),
	)
}

func (p HTTPTransportPolicy) cacheKeyPart() string {
	return fmt.Sprintf("%s|%d|%t|%t|%d", p.Protocol, p.Shards, p.TLSInsecureSkipVerify, p.PreferIPv4, p.ResponseHeaderTimeoutSeconds)
}

func (p HTTPTransportPolicy) String() string {
	return p.cacheKeyPart()
}
