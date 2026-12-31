package dto

import (
	"slices"
	"strings"
)

type ChannelSettings struct {
	Decision                  *DecisionSettings `json:"decision,omitempty"`
	NoChargeEmptyFailure      bool              `json:"no_charge_empty_failure,omitempty"`
	TaskPluginKey             string            `json:"task_plugin_key,omitempty"`
	ForceFormat               bool              `json:"force_format,omitempty"`
	ThinkingToContent         bool              `json:"thinking_to_content,omitempty"`
	Proxy                     string            `json:"proxy"`
	PassThroughBodyEnabled    bool              `json:"pass_through_body_enabled,omitempty"`
	ResponsesWebSocketEnabled bool              `json:"responses_websocket_enabled,omitempty"`
	SystemPrompt              string            `json:"system_prompt,omitempty"`
	SystemPromptOverride      bool              `json:"system_prompt_override,omitempty"`
	// GeminiExplicitCache lets the gateway keep one Gemini cachedContents
	// resource per conversation prefix on this channel. The global switch is
	// gemini_cache_setting; both must be on.
	GeminiExplicitCache bool `json:"gemini_explicit_cache,omitempty"`
	// TaskExtendPluginKeys lists the task plugins a New API channel (type 60)
	// is extended with. The upstream gateway may host many plugins, so the
	// channel serves every listed plugin's models while the request still pins
	// the executing plugin. TaskPluginKey remains the single type-61 binding
	// and stays valid on a New API channel as well.
	TaskExtendPluginKeys []string `json:"task_extend_plugin_keys,omitempty"`
	// HTTPProtocol controls outbound HTTP version negotiation for this channel.
	// Accepted values: "", "auto" (default), "http1".
	HTTPProtocol string `json:"http_protocol,omitempty"`
	// HTTP2ConnectionShards spreads HTTP/2 traffic across N independent transports
	// (1-8). Zero/unset means 1. Ignored when HTTPProtocol is "http1".
	HTTP2ConnectionShards int `json:"http2_connection_shards,omitempty"`
	// ResponseHeaderTimeoutSeconds overrides the global upstream header wait for
	// this channel. Zero keeps the global RELAY_RESPONSE_HEADER_TIMEOUT, which is
	// far longer than an edge proxy's own timeout; a channel that stalls before
	// sending headers should fail fast so the retry can reach another channel.
	ResponseHeaderTimeoutSeconds int `json:"response_header_timeout_seconds,omitempty"`
	// ResponseHeaderTimeoutRetrySeconds overrides the header wait of a second and
	// later attempt. Zero keeps the global RELAY_RESPONSE_HEADER_TIMEOUT_RETRY,
	// which falls back to the first attempt's budget when unset.
	ResponseHeaderTimeoutRetrySeconds int `json:"response_header_timeout_retry_seconds,omitempty"`
	// TLSInsecureSkipVerify accepts upstream certificates that fail
	// verification, such as self-signed ones, for this channel only.
	TLSInsecureSkipVerify bool `json:"tls_insecure_skip_verify,omitempty"`
	// PreferIPv4 dials the upstream over IPv4 first and falls back to the
	// transport's normal dialer after a short timeout. Off by default.
	PreferIPv4 bool `json:"prefer_ipv4,omitempty"`
	// BalanceSource selects the upstream API that reports the channel balance.
	// An empty value keeps the OpenAI billing endpoints; BalanceSourceCommandCode
	// reads Command Code's /alpha/billing/credits.
	BalanceSource string `json:"balance_source,omitempty"`
	// MistralVibeAttribution tags a Mistral plan key's requests so the upstream
	// bills them to the Vibe Code allowance. A missing value means on, which is
	// how the channels behaved before the setting existed; turning it off keeps
	// the requests on the API allowance. MistralBillingLedger replaced it, and
	// the field is still read as the fallback for a channel that has not been
	// saved since: false means MistralBillingLedgerAPI.
	MistralVibeAttribution *bool `json:"mistral_vibe_attribution,omitempty"`
	// MistralBillingLedger selects the monthly allowance a Mistral channel's
	// requests draw from. A missing value means auto, which starts every channel
	// on the Vibe allowance and moves to the other one when a request comes back
	// with the allowance exhausted.
	MistralBillingLedger string `json:"mistral_billing_ledger,omitempty"`
	// MistralMonthlyLimitUSD is the plan amount in US dollars that fills in a
	// monthly allowance whose report carries no initial_budget. Zero leaves the
	// channel without a plan amount.
	MistralMonthlyLimitUSD float64 `json:"mistral_monthly_limit_usd,omitempty"`
	// MistralAffinityMode selects how x-affinity is derived when the client
	// provides no stable session id. Empty and "session" reuse the conversation
	// id a client declares, so separate conversations of one caller spread
	// across upstream shards while a compacted history keeps its route; "token"
	// keeps one caller-derived cache route. Message text is never hashed: a
	// client rewrites its opening message when it compacts the history.
	MistralAffinityMode string `json:"mistral_affinity_mode,omitempty"`
	// MaxImagesPerRequest holds the upstream's per-request image limit, which is
	// how many images one request may carry. A request carrying more image
	// occurrences is refused locally with context_length_exceeded, so the client
	// compacts the conversation instead of the upstream rejecting the request.
	// When MaxImagesPerModel names the requested model, its value applies
	// instead. Zero leaves the channel unlimited.
	MaxImagesPerRequest int `json:"max_images_per_request,omitempty"`
	// MaxImagesPerModel holds the per-request image limit of single upstream
	// models, keyed by the model name the client requests or by the name the
	// channel's model_mapping turns it into. One channel often serves models
	// with different limits, so the channel-wide MaxImagesPerRequest cannot
	// cover all of them. A model missing here falls back to
	// MaxImagesPerRequest.
	MaxImagesPerModel map[string]int `json:"max_images_per_model,omitempty"`
	// WebSearchProvider binds the channel to one search and fetch provider
	// instead of deriving it from the channel type. Accepted values are
	// "antigravity", "deepseek", "exa" and "local"; an empty value derives the
	// provider from the channel type. It only decides which provider is tried
	// first: the channel's own upstream and any provider the global settings
	// hold a key for stay in the candidate list behind it.
	WebSearchProvider string `json:"websearch_provider,omitempty"`
	ServerSearch      string `json:"server_search,omitempty"`
	// AntigravityWebSearchModel is the model an Antigravity search is sent to.
	// Google encodes the capability in the model id, so this cannot be read
	// from the credential; an empty value keeps the built-in default.
	AntigravityWebSearchModel string `json:"antigravity_web_search_model,omitempty"`
	// WebSearchCacheTTLSeconds overrides how long a search answer is cached.
	// Zero keeps the built-in default, a negative value disables the cache.
	WebSearchCacheTTLSeconds int `json:"websearch_cache_ttl_seconds,omitempty"`
	// WebSearchFetchCacheTTLSeconds overrides how long a fetched page is
	// cached. Zero keeps the built-in default, a negative value disables the
	// cache.
	WebSearchFetchCacheTTLSeconds    int  `json:"websearch_fetch_cache_ttl_seconds,omitempty"`
	AntigravityForwardSafetySettings bool `json:"antigravity_forward_safety_settings,omitempty"`
	AntigravityEnableCreditTypes     bool `json:"antigravity_enable_credit_types,omitempty"`
	// AntigravityClientImpersonation selects how much of the Antigravity CLI's
	// client-side request shape is reproduced: 0 sends the plain request, and
	// each higher level adds the wrapping, the system instruction and then the
	// resource sections of the next one. Accepted values are 0-3.
	AntigravityClientImpersonation int `json:"antigravity_client_impersonation,omitempty"`
	// ResponsesCompaction selects how /v1/responses/compact is served on a
	// channel whose upstream has no native compaction endpoint. Empty and
	// "native" keep the native endpoint; "chat" summarizes the conversation
	// through one Chat completion instead.
	ResponsesCompaction string `json:"responses_compaction,omitempty"`
	// CacheControlPassthrough sends a Claude cache_control breakpoint on the
	// content parts of a Chat request. Most OpenAI-compatible upstreams reject
	// the member as an unknown field, so it is off unless the channel's
	// operator turns it on; OpenRouter's Claude surface accepts it regardless.
	CacheControlPassthrough bool `json:"cache_control_passthrough,omitempty"`
	// DeepSeekReasoningHistory makes the DeepSeek adaptor store each reply's
	// reasoning under the conversation key and write it back into replayed
	// assistant turns. The DeepSeek channel type always does so; a clone that
	// speaks the same protocol and rejects a continuation without
	// reasoning_content turns this on for itself, because a channel that does
	// not use the field would only be sent one it ignores.
	DeepSeekReasoningHistory bool `json:"deepseek_reasoning_history,omitempty"`
}

const (
	// ResponsesCompactionNative serves compaction on the channel's own compact
	// endpoint, which is what every channel did before this setting existed.
	ResponsesCompactionNative = "native"
	// ResponsesCompactionChat serves compaction through one Chat completion on a
	// channel whose upstream has no compact endpoint.
	ResponsesCompactionChat = "chat"
)

// UsesChatCompaction reports whether the channel answers a compact request
// through a Chat completion. An unset value is native.
func (s ChannelSettings) UsesChatCompaction() bool {
	return strings.EqualFold(strings.TrimSpace(s.ResponsesCompaction), ResponsesCompactionChat)
}

// WebSearchProvider names the search and fetch providers a channel can be
// bound to through the WebSearchProvider setting.
const (
	WebSearchProviderAntigravity = "antigravity"
	WebSearchProviderDeepSeek    = "deepseek"
	WebSearchProviderExa         = "exa"
	WebSearchProviderLocal       = "local"
)

const (
	ServerSearchFallback = "fallback"
	ServerSearchAlways   = "always"
)

// ImageLimitForModel returns the image limit for a request to any of the given
// model names, which are the names the same request may be sent under, such as
// the requested name and its mapping target. A configured model wins over the
// channel-wide limit; without either, the channel is unlimited.
func (s ChannelSettings) ImageLimitForModel(modelNames ...string) int {
	for _, name := range modelNames {
		if name == "" {
			continue
		}
		if limit, ok := s.MaxImagesPerModel[name]; ok {
			return limit
		}
	}
	return s.MaxImagesPerRequest
}

// Ledger names one of the two monthly allowances a Mistral plan carries: the
// Vibe allowance and the API allowance. Each is exhausted on its own, so the
// relay decides per request which one a request draws from.
type Ledger string

const (
	// LedgerVibe is the "Included Vibe & Studio usage" allowance of a plan. The
	// upstream bills a request to it only when the request body carries the Vibe
	// tags.
	LedgerVibe Ledger = "vibe"
	// LedgerAPI is the plan's API allowance, the one the upstream draws from
	// when the request carries no Vibe tag.
	LedgerAPI Ledger = "api"
)

// VibeLedgerSettingAuto starts a channel on the Vibe allowance and moves to the
// API allowance when the upstream reports the Vibe one exhausted. It is the
// default because the Vibe allowance is the one a plan spends first.
const VibeLedgerSettingAuto = "auto"

// PinsLedger answers the ledger the channel is pinned to, and whether it is
// pinned at all: an auto channel is not. A pinned channel never draws from the
// other ledger, so the choice is also the decision on whether to tag a request
// for the Vibe allowance.
func (s ChannelSettings) PinsLedger() (Ledger, bool) {
	switch strings.ToLower(strings.TrimSpace(s.MistralBillingLedger)) {
	case string(LedgerVibe):
		return LedgerVibe, true
	case string(LedgerAPI):
		return LedgerAPI, true
	}
	return "", false
}

// IsMistralBillingLedgerAuto reports whether the channel leaves the ledger
// choice to the relay. An unset value is auto.
func (s ChannelSettings) IsMistralBillingLedgerAuto() bool {
	_, pinned := s.PinsLedger()
	return !pinned
}

// UsesMistralVibeAttribution reports whether a Mistral channel tags its requests
// for the Vibe allowance. A channel that names a ledger follows it, so an API
// ledger never tags and a Vibe ledger always does. A channel saved before the
// setting existed keeps the switch it had: an unset value means on.
func (s ChannelSettings) UsesMistralVibeAttribution() bool {
	if pinned, ok := s.PinsLedger(); ok {
		return pinned == LedgerVibe
	}
	return s.MistralVibeAttribution == nil || *s.MistralVibeAttribution
}

// MistralMonthlyLimit returns the plan amount in US dollars the channel was
// configured with, or zero when it carries none.
func (s ChannelSettings) MistralMonthlyLimit() float64 {
	return s.MistralMonthlyLimitUSD
}

// UsesSessionAffinity reports whether the channel prefers the conversation id
// a client declares over the caller identity. Session is the default, so only
// an explicit token mode ignores a declared conversation id.
func (s ChannelSettings) UsesSessionAffinity() bool {
	return !strings.EqualFold(strings.TrimSpace(s.MistralAffinityMode), MistralAffinityToken)
}

const (
	// MistralAffinityToken keeps one cache route per relay token.
	MistralAffinityToken = "token"
	// MistralAffinitySession keeps one cache route per declared conversation,
	// falling back to the relay token when the request declares no conversation
	// id.
	MistralAffinitySession = "session"
)

// AntigravityImpersonationLevel returns how much of the Antigravity CLI's
// request shape the channel reproduces: 0 sends the plain request, and each
// higher level adds the wrapping, the system instruction and then the resource
// sections of the next one.
func (s ChannelSettings) AntigravityImpersonationLevel() int {
	return s.AntigravityClientImpersonation
}

// BindsTaskPlugin reports whether the channel is bound to the task plugin,
// either through the single binding or the New API extension list.
func (s ChannelSettings) BindsTaskPlugin(key string) bool {
	if key == "" {
		return false
	}
	return s.TaskPluginKey == key || slices.Contains(s.TaskExtendPluginKeys, key)
}

// TaskPluginBindings returns the sorted, de-duplicated set of task plugins the
// channel binds through either field, so callers can compare bindings as a set.
func (s ChannelSettings) TaskPluginBindings() []string {
	bindings := make([]string, 0, len(s.TaskExtendPluginKeys)+1)
	if s.TaskPluginKey != "" {
		bindings = append(bindings, s.TaskPluginKey)
	}
	for _, key := range s.TaskExtendPluginKeys {
		if key != "" && !slices.Contains(bindings, key) {
			bindings = append(bindings, key)
		}
	}
	slices.Sort(bindings)
	return bindings
}

const (
	HTTPProtocolAuto         = "auto"
	HTTPProtocolHTTP1        = "http1"
	MaxHTTP2ConnectionShards = 8
	// MaxResponseHeaderTimeoutSeconds caps the per-channel upstream header wait
	// at one hour, matching the largest useful value of the global setting.
	MaxResponseHeaderTimeoutSeconds = 3600
	// BalanceSourceCommandCode makes an OpenAI channel read its balance from
	// Command Code instead of the OpenAI billing endpoints.
	BalanceSourceCommandCode = "commandcode"
)

type VertexKeyType string

const (
	VertexKeyTypeJSON   VertexKeyType = "json"
	VertexKeyTypeAPIKey VertexKeyType = "api_key"
)

type AwsKeyType string

const (
	AwsKeyTypeAKSK   AwsKeyType = "ak_sk" // 默认
	AwsKeyTypeApiKey AwsKeyType = "api_key"
)

type AwsApiType string

const (
	AwsApiTypeInvokeModel AwsApiType = "invoke_model"
	AwsApiTypeMantle      AwsApiType = "mantle"
	// AwsApiTypeConverse is Bedrock's structured Converse API. It carries
	// cachePoint markers and the multi-turn tool loop through SDK types
	// instead of a serialized InvokeModel body.
	AwsApiTypeConverse AwsApiType = "converse"
)

type ChannelOtherSettings struct {
	AzureResponsesVersion                 string                `json:"azure_responses_version,omitempty"`
	VertexKeyType                         VertexKeyType         `json:"vertex_key_type,omitempty"`    // "json" or "api_key"
	VertexProjectID                       string                `json:"vertex_project_id,omitempty"`  // 仅当 vertex_key_type=api_key 时使用；JSON 模式下从 service account 解析
	VertexAPIVersion                      string                `json:"vertex_api_version,omitempty"` // Google 模型（Gemini、Imagen）请求路径版本："v1"（默认）或 "v1beta1"
	OpenRouterEnterprise                  *bool                 `json:"openrouter_enterprise,omitempty"`
	ClaudeBetaQuery                       bool                  `json:"claude_beta_query,omitempty"`          // Claude 渠道是否强制追加 ?beta=true
	AllowServiceTier                      bool                  `json:"allow_service_tier,omitempty"`         // 是否允许 service_tier 透传（默认过滤以避免额外计费）
	AllowInferenceGeo                     bool                  `json:"allow_inference_geo,omitempty"`        // 是否允许 inference_geo 透传（仅 Claude，默认过滤以满足数据驻留合规
	AllowSpeed                            bool                  `json:"allow_speed,omitempty"`                // 是否允许 speed 透传（仅 Claude，默认过滤以避免意外切换推理速度模式）
	AllowSafetyIdentifier                 bool                  `json:"allow_safety_identifier,omitempty"`    // 是否允许 safety_identifier 透传（默认过滤以保护用户隐私）
	DisableStore                          bool                  `json:"disable_store,omitempty"`              // 是否禁用 store 透传（默认允许透传，禁用后可能导致 Codex 无法使用）
	AllowIncludeObfuscation               bool                  `json:"allow_include_obfuscation,omitempty"`  // 是否允许 stream_options.include_obfuscation 透传（默认过滤以避免关闭流混淆保护）
	DisableTaskPollingSleep               bool                  `json:"disable_task_polling_sleep,omitempty"` // 是否跳过异步任务轮询间隔
	AwsKeyType                            AwsKeyType            `json:"aws_key_type,omitempty"`
	AwsApiType                            AwsApiType            `json:"aws_api_type,omitempty"`
	UpstreamModelUpdateCheckEnabled       bool                  `json:"upstream_model_update_check_enabled,omitempty"`        // 是否检测上游模型更新
	UpstreamModelUpdateAutoSyncEnabled    bool                  `json:"upstream_model_update_auto_sync_enabled,omitempty"`    // 是否自动同步上游模型更新
	UpstreamModelUpdateLastCheckTime      int64                 `json:"upstream_model_update_last_check_time,omitempty"`      // 上次检测时间
	UpstreamModelUpdateLastDetectedModels []string              `json:"upstream_model_update_last_detected_models,omitempty"` // 上次检测到的可加入模型
	UpstreamModelUpdateLastRemovedModels  []string              `json:"upstream_model_update_last_removed_models,omitempty"`  // 上次检测到的可删除模型
	UpstreamModelUpdateIgnoredModels      []string              `json:"upstream_model_update_ignored_models,omitempty"`       // 手动忽略的模型
	AdvancedCustom                        *AdvancedCustomConfig `json:"advanced_custom,omitempty"`
	// OllamaOpenAIChat routes Ollama chat completions to the OpenAI-compatible
	// /v1/chat/completions endpoint. When unset, chat completions keep using
	// the native /api/chat protocol.
	OllamaOpenAIChat bool `json:"ollama_openai_chat,omitempty"`
	// ToolLossPolicy is a channel-level opt-in for conversion loss handling:
	// the request phase rejects under safe and strict, and a stream that cannot
	// represent a hosted-tool block ends with a protocol-native failure event.
	// Empty follows the default allow policy. Accepted values:
	// "", "allow", "safe", "strict".
	ToolLossPolicy string `json:"tool_loss_policy,omitempty"`
}

func (s *ChannelOtherSettings) IsOpenRouterEnterprise() bool {
	if s == nil || s.OpenRouterEnterprise == nil {
		return false
	}
	return *s.OpenRouterEnterprise
}

// TargetRequestFields names, for the upstream one request attempt targets, the
// members that upstream can read. The host fills it from the selected channel;
// the zero value keeps nothing that is not universally understood, which
// strips previous_response_id, conversation and every prompt_cache_* hint.
//
// The prompt-cache members are split because one upstream does not read the
// same subset as another: Mistral declares prompt_cache_key and rejects
// prompt_cache_options and prompt_cache_retention, while the OpenAI-family
// adaptors forward all three.
type TargetRequestFields struct {
	// ResponsesStateful reports an upstream that holds Responses state, so
	// previous_response_id and conversation reach it.
	ResponsesStateful bool
	// ReadsPromptCacheKey reports an upstream that reads prompt_cache_key: the
	// OpenAI family and Mistral.
	ReadsPromptCacheKey bool
	// ReadsPromptCacheOptions reports an upstream that reads
	// prompt_cache_options and prompt_cache_retention, the two OpenAI-only
	// extensions.
	ReadsPromptCacheOptions bool
}
