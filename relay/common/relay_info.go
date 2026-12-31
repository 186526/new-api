package common

import (
	"fmt"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pkg/billingexpr"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/convmeta"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/setting/model_setting"
	hosttypes "github.com/186526/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

type ThinkingContentInfo struct {
	IsFirstThinkingContent  bool
	SendLastThinkingContent bool
	HasSentThinkingContent  bool
}

const (
	LastMessageTypeNone     = convmeta.LastMessageTypeNone
	LastMessageTypeText     = convmeta.LastMessageTypeText
	LastMessageTypeTools    = convmeta.LastMessageTypeTools
	LastMessageTypeThinking = convmeta.LastMessageTypeThinking
)

// ClaudeConvertInfo now lives with the converters (convmeta); the alias keeps
// host code and adaptors compiling unchanged.
type ClaudeConvertInfo = convmeta.ClaudeConvertInfo

type RerankerInfo struct {
	Documents       []any
	ReturnDocuments bool
}

type BuildInToolInfo struct {
	ToolName  string
	CallCount int
}

type ResponsesUsageInfo struct {
	BuiltInTools map[string]*BuildInToolInfo
}

type ChannelMeta struct {
	ChannelType          int
	ChannelId            int
	ChannelIsMultiKey    bool
	ChannelMultiKeyIndex int
	ChannelBaseUrl       string
	ApiType              int
	ApiVersion           string
	ApiKey               string
	Organization         string
	ChannelCreateTime    int64
	ParamOverride        map[string]any
	HeadersOverride      map[string]any
	ChannelSetting       dto.ChannelSettings
	ChannelOtherSettings dto.ChannelOtherSettings
	UpstreamModelName    string
	IsModelMapped        bool
	SupportStreamOptions bool // 是否支持流式选项
}

type TokenCountMeta struct {
	//promptTokens int
	estimatePromptTokens int
}

// UpstreamWireTrace records when each connection phase of the successful
// upstream attempt finished. Absolute times let the log writer derive the
// offset from RelayInfo.StartTime, which includes earlier failed attempts.
type UpstreamWireTrace struct {
	DNSStart        time.Time
	DNSDone         time.Time
	ConnectStart    time.Time
	ConnectDone     time.Time
	TLSStart        time.Time
	TLSDone         time.Time
	BodyWritten     time.Time
	FirstByte       time.Time
	ConnectAttempts int
	ConnReused      bool
	RemoteAddr      string
	Proto           string
}

// ContextCompaction is one gateway-run summarization of a compact_20260112
// edit: the earliest turns it replaced and the tokens its summary round spent.
// Those tokens are billed inside the inbound request's own settlement.
type ContextCompaction struct {
	ReplacedTurns    int `json:"replaced_turns"`
	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
}

// SessionAttribution survives asynchronous settlement. Keys are scoped HMACs,
// never a caller-supplied session identifier or credential.
type SessionAttribution struct {
	Key          string  `json:"key"`
	RootID       string  `json:"root_id"`
	OperationID  string  `json:"operation_id"`
	QuotaPerUnit float64 `json:"quota_per_unit"`
}

type RelayInfo struct {
	DecisionContextLimit int
	DecisionWireHash     [32]byte
	DecisionWireTarget   string

	SessionAttribution *SessionAttribution    `json:"-"`
	SessionTokens      hosttypes.SessionUsage `json:"-"`

	TokenId           int
	TokenKey          string
	TokenGroup        string
	UserId            int
	UsingGroup        string // 使用的分组，当auto跨分组重试时，会变动
	UserGroup         string // 用户所在分组
	TokenUnlimited    bool
	StartTime         time.Time
	FirstResponseTime time.Time
	// UpstreamHeaderTime is when the upstream response headers arrived. It stays
	// zero when the request never got that far, which separates a client that
	// timed out waiting for headers from one that timed out waiting for the
	// first byte.
	UpstreamHeaderTime time.Time
	// UpstreamWireTrace records the connection phases of the attempt that
	// produced the response headers. Nil when no trace was attached or the
	// attempt failed before the first byte.
	UpstreamWireTrace *UpstreamWireTrace
	// UpstreamResponseHeaders holds the diagnostic headers of the successful
	// attempt. The log writer keeps only the keys it knows how to redact.
	UpstreamResponseHeaders map[string]string
	// ClientCanceledUpstream is set when the client's own context canceled the
	// upstream request before response headers arrived. The billing path settles
	// the pre-consumed input estimate instead of refunding it.
	ClientCanceledUpstream bool
	// MistralAffinitySource names where a Mistral request's x-affinity value
	// came from (client header, metadata, session fallback or token fallback).
	MistralAffinitySource string
	// MistralAffinity is the x-affinity value the conversion resolved, kept so
	// the header writer does not resolve the identity a second time.
	MistralAffinity string
	isFirstResponse bool
	//SendLastReasoningResponse bool
	IsStream               bool
	IsGeminiBatchEmbedding bool
	IsPlayground           bool
	UsePrice               bool
	RelayMode              int
	OriginModelName        string
	ResponseModel          *ResponseModel

	// BillingModelName is the pricing identity for this request. It is kept
	// separate from OriginModelName and UpstreamModelName so virtual pricing
	// aliases never participate in channel selection or upstream routing.
	BillingModelName string

	RequestURLPath string
	RequestHeaders map[string]string
	// ContextCompaction records a compact_20260112 edit the gateway answered
	// itself: how many turns a summary replaced and what the summary round
	// spent. The spend is part of this request's settlement, so the consume log
	// shows it under other.compaction instead of writing a second charge.
	ContextCompaction *ContextCompaction
	// ContextCompactionUsage is the usage the summary round of a
	// compact_20260112 edit reported. The Claude helper adds it to the answer's
	// usage before it settles, so the round is part of this request's charge and
	// never a settlement of its own.
	ContextCompactionUsage *dto.Usage
	ShouldIncludeUsage     bool
	DisablePing            bool // 是否禁止向下游发送自定义 Ping
	ClientWs               *websocket.Conn
	TargetWs               *websocket.Conn
	InputAudioFormat       string
	OutputAudioFormat      string
	RealtimeTools          []dto.RealTimeTool
	IsFirstRequest         bool
	AudioUsage             bool
	ReasoningEffort        string
	// ReasoningConversion is the suffix-derived reasoning intent attached
	// after model mapping. Converters read it via ReasoningState().
	ReasoningConversion *dto.ReasoningConversionState
	AutoReasoning       *AutoReasoningMeta
	ImageCompression    *ImageCompressionMeta
	ToolExecution       *ToolExecutionMeta
	RequestRedaction    *RequestRedactionMeta
	UserSetting         dto.UserSetting
	UserEmail           string
	UserQuota           int
	RelayFormat         types.RelayFormat
	SendResponseCount   int
	// ClaudeToChatStreamState / ChatToGeminiStreamState hold per-attempt
	// stream converters. InitChannelMeta nils them so a retry cannot resume a
	// dirty converter (advanced tool index / finalized).
	ClaudeToChatStreamState any
	ChatToGeminiStreamState any
	ReceivedResponseCount   int
	FinalPreConsumedQuota   int // 最终预消耗的配额
	// ForcePreConsume 为 true 时禁用 BillingSession 的信任额度旁路，
	// 强制预扣全额。用于异步任务（视频/音乐生成等），因为请求返回后任务仍在运行，
	// 必须在提交前锁定全额。
	ForcePreConsume bool
	// Billing 是计费会话，封装了预扣费/结算/退款的统一生命周期。
	// 初始免费组可为 nil；若 auto 重试切换到付费组，会在发送前创建。
	Billing BillingSettler
	// BillingSource indicates whether this request is billed from wallet quota or subscription.
	// "" or "wallet" => wallet; "subscription" => subscription
	BillingSource string
	// SubscriptionId is the user_subscriptions.id used when BillingSource == "subscription"
	SubscriptionId int
	// SubscriptionPreConsumed is the amount pre-consumed on subscription item (quota units or 1)
	SubscriptionPreConsumed int64
	// SubscriptionPostDelta is the post-consume delta applied to amount_used (quota units; can be negative).
	SubscriptionPostDelta int64
	// SubscriptionPlanId / SubscriptionPlanTitle are used for logging/UI display.
	SubscriptionPlanId    int
	SubscriptionPlanTitle string
	// RequestId is used for idempotent pre-consume/refund
	RequestId string
	// SubscriptionAmountTotal / SubscriptionAmountUsedAfterPreConsume are used to compute remaining in logs.
	SubscriptionAmountTotal               int64
	SubscriptionAmountUsedAfterPreConsume int64
	IsClaudeBetaQuery                     bool // /v1/messages?beta=true
	IsChannelTest                         bool // channel test request
	RetryIndex                            int
	LastError                             *types.NewAPIError
	// DeepSeekReasoningKey and DeepSeekReasoningHistory carry the conversation
	// state the DeepSeek adapter read for this attempt, so the reply's reasoning
	// can be stored for the next request of the same conversation.
	DeepSeekReasoningKey       string
	DeepSeekReasoningHistory   *DeepSeekReasoningState
	upstreamReasoningContent   string
	RuntimeHeadersOverride     map[string]any
	RuntimeHeaderClientSources map[string]string
	UseRuntimeHeadersOverride  bool
	ParamOverrideAudit         []string

	PriceData hosttypes.PriceData

	// QuotaClamp is set (non-nil) when a quota conversion saturated at the
	// supported single-request bound (or NaN fallback) while computing this request's charge.
	// It is surfaced onto the consume/task log's admin_info for auditing.
	QuotaClamp *common.QuotaClamp

	// TieredBillingSnapshot captures tiered billing rules at pre-consume time.
	// Auto-group retries refresh its group-dependent fields before each attempt
	// and again before settlement. Non-nil only when billing mode is "tiered_expr".
	TieredBillingSnapshot *billingexpr.BillingSnapshot
	BillingRequestInput   *billingexpr.RequestInput
	BillingImageCount     *int
	// ImageRequestCount is the effective quantity sent on the current attempt;
	// ImageQuotaBeforeGroup is the frozen legacy estimate before request ratios.
	ImageRequestCount     int
	ImageQuotaBeforeGroup float64

	Request dto.Request
	// ConversationFingerprint is the opening user text of the request as the
	// client sent it, read before request preprocessing rewrites the body. The
	// Antigravity adaptor derives the conversation's cascade from it, so reading
	// the rewritten body would let an evicted image that became the first text
	// part — or a compressed payload — move a conversation onto a new cascade.
	// A nil pointer means preprocessing did not change the request text and the
	// adaptor derives the fingerprint from the request it receives; a pointer to
	// the empty string means the opening turn carried no text at all.
	ConversationFingerprint *string

	// RequestConversionChain records request format conversions in order, e.g.
	// ["openai", "openai_responses"] or ["openai", "claude"].
	RequestConversionChain []types.RelayFormat
	// RequestShape records how this attempt built its upstream body, and the
	// facts that decided it. It is a probe: no request-path decision reads it
	// back, so recording it cannot change what is sent; settlement publishes it
	// on the consume log. ResetRequestAttemptObservations clears it between
	// attempts, so it always describes the current one.
	RequestShape RequestShape
	// 最终请求到上游的格式。可由 adaptor 显式设置；
	// 若为空，调用 GetFinalRequestRelayFormat 会回退到 RequestConversionChain 的最后一项或 RelayFormat。
	FinalRequestRelayFormat types.RelayFormat
	// ProtocolBridgeApplied records the format relay/protocol_bridge.go converts
	// the answer back into, and is empty when the bridge did not take the
	// attempt. It is set where the request is prepared so the response half
	// reads the same decision instead of re-evaluating the switch.
	ProtocolBridgeApplied types.RelayFormat

	StreamStatus *StreamStatus
	// VendorToolUsage reads the upstream's own billed tool counts from a raw
	// response body (non-stream) or the raw terminal stream frame. The channel
	// adaptor's Init sets it for upstreams whose usage extension names a billed
	// count; it stays nil for everyone else. Keys are tool-price keys. A zero
	// value suppresses the protocol items counted under that key, so a vendor
	// count can supersede web_search_call items billed under a different key.
	VendorToolUsage func(raw []byte) map[string]int
	// WebSearchBillingKey overrides the tool-price key of hosted web search:
	// usage.server_tool_use.web_search_requests and web_search_tool_result
	// blocks in the Claude handler, and web_search_call items counted by
	// CountBillableToolCall. Set by a channel adaptor whose upstream bills
	// search under its own price list; empty keeps the protocol defaults.
	WebSearchBillingKey string
	// WebFetchBillingKey overrides the tool-price key of
	// usage.server_tool_use.web_fetch_requests in the Claude handler, for an
	// upstream that bills page fetches under its own price list; empty keeps
	// the protocol default web_fetch.
	WebFetchBillingKey string
	// requestInferredToolKey is the tool-price key RecordRequestInferredToolCall
	// billed for the current channel attempt.
	requestInferredToolKey string
	// PerformanceOutputTokens is captured by settlement and sampled once at
	// the request boundary, independently of billing success or failure.
	PerformanceOutputTokens      int64
	PerformanceBusinessRejection bool

	// convOptions caches the converter settings snapshot (see ConvOptions).
	convOptions *convmeta.Options
	// responsesToolState is written by request conversion and read by the
	// matching response conversion (see ResponsesToolState).
	responsesToolState *convmeta.ResponsesToolState

	conversionDiagnostics          []types.ConversionDiagnostic
	conversionDiagnosticKeys       map[conversionDiagnosticKey]struct{}
	conversionDiagnosticsTruncated bool
	conversionHadError             bool

	ThinkingContentInfo
	TokenCountMeta
	*ClaudeConvertInfo
	*RerankerInfo
	*ResponsesUsageInfo
	*ChannelMeta
	*TaskRelayInfo
}

// UpdateImageCount replaces the billable quantity without changing the frozen
// request parameters or multiplying the legacy and expression prices together.
func (info *RelayInfo) UpdateImageCount(count int64) {
	if info == nil || count <= 0 || count > int64(dto.MaxImageN) {
		return
	}
	if info.PriceData.UsePrice {
		info.PriceData.AddOtherRatio("n", float64(count))
	}
	if info.TieredBillingSnapshot != nil && info.TieredBillingSnapshot.EstimatedImageCount != nil {
		n := int(count)
		info.BillingImageCount = &n
	}
}

func (info *RelayInfo) RequestedImageCount() int {
	if info.ImageRequestCount > 0 {
		return info.ImageRequestCount
	}
	if info.TieredBillingSnapshot != nil && info.TieredBillingSnapshot.EstimatedImageCount != nil {
		return *info.TieredBillingSnapshot.EstimatedImageCount
	}
	if count, ok := info.PriceData.OtherRatios()["n"]; ok && count >= 1 && count <= dto.MaxImageN {
		return int(count)
	}
	return 1
}

func (info *RelayInfo) InitChannelMeta(c *gin.Context) {
	info.ResponseModel = nil
	info.FinalRequestRelayFormat = ""
	info.RequestConversionChain = nil
	info.InitRequestConversionChain()
	// Per-attempt only. Do not clear StreamStatus, conversion diagnostics,
	// LastError, or billing accumulators — those are request-scoped.
	info.SendResponseCount = 0
	info.ClaudeToChatStreamState = nil
	info.ChatToGeminiStreamState = nil
	// The heartbeat is a property of one attempt: an adaptor that withholds it
	// for a look-ahead must not leave the next channel's attempt without one.
	info.DisablePing = false
	// The Mistral x-affinity is resolved again per channel: a retry onto another
	// Mistral channel may sit in a different affinity mode, and the value of the
	// channel that failed must not be reused as its route or cache key.
	info.MistralAffinity = ""
	info.MistralAffinitySource = ""
	channelType := common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	paramOverride := common.GetContextKeyStringMap(c, constant.ContextKeyChannelParamOverride)
	headerOverride := common.GetContextKeyStringMap(c, constant.ContextKeyChannelHeaderOverride)
	apiType, _ := common.ChannelType2APIType(channelType)
	channelMeta := &ChannelMeta{
		ChannelType:          channelType,
		ChannelId:            common.GetContextKeyInt(c, constant.ContextKeyChannelId),
		ChannelIsMultiKey:    common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey),
		ChannelMultiKeyIndex: common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex),
		ChannelBaseUrl:       common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl),
		ApiType:              apiType,
		ApiVersion:           c.GetString("api_version"),
		ApiKey:               common.GetContextKeyString(c, constant.ContextKeyChannelKey),
		Organization:         c.GetString("channel_organization"),
		ChannelCreateTime:    c.GetInt64("channel_create_time"),
		ParamOverride:        paramOverride,
		HeadersOverride:      headerOverride,
		UpstreamModelName:    common.GetContextKeyString(c, constant.ContextKeyOriginalModel),
		IsModelMapped:        false,
		SupportStreamOptions: false,
	}

	if channelType == constant.ChannelTypeAzure {
		channelMeta.ApiVersion = GetAPIVersion(c)
	}
	if channelType == constant.ChannelTypeVertexAi {
		channelMeta.ApiVersion = c.GetString("region")
	}

	channelSetting, ok := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	if ok {
		channelMeta.ChannelSetting = channelSetting
	}

	channelOtherSettings, ok := common.GetContextKeyType[dto.ChannelOtherSettings](c, constant.ContextKeyChannelOtherSetting)
	if ok {
		channelMeta.ChannelOtherSettings = channelOtherSettings
	}

	if channelType == constant.ChannelTypeAdvancedCustom &&
		!channelMeta.ChannelSetting.PassThroughBodyEnabled &&
		c.Request != nil && c.Request.URL != nil {
		route, matched := channelMeta.ChannelOtherSettings.AdvancedCustom.MatchPathForModel(common.NormalizeRelayPath(c.Request.URL.Path), info.OriginModelName)
		if matched && route.PassThroughBodyEnabled {
			channelMeta.ChannelSetting.PassThroughBodyEnabled = true
		}
	}

	if streamSupportedChannels[channelMeta.ChannelType] {
		channelMeta.SupportStreamOptions = true
	}

	info.ChannelMeta = channelMeta

	// Channel identity feeds the converter options snapshot (e.g.
	// OpenRouterDialect); drop the cache so a cross-channel retry rebuilds it.
	info.convOptions = nil
	// The adaptor Init of this attempt sets the vendor billing hooks again.
	info.VendorToolUsage = nil
	info.WebSearchBillingKey = ""
	info.WebFetchBillingKey = ""
	if info.requestInferredToolKey != "" && info.ResponsesUsageInfo != nil {
		delete(info.ResponsesUsageInfo.BuiltInTools, info.requestInferredToolKey)
	}
	info.requestInferredToolKey = ""
	if info.AutoReasoning != nil {
		info.AutoReasoning.ResetAttempt()
	}
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || channelMeta.ChannelSetting.PassThroughBodyEnabled {
		info.ReasoningEffort = ""
		info.ReasoningConversion = nil
	} else {
		info.ReasoningEffort = reasoningEffortFromRequest(info.Request)
		info.ReasoningConversion = nil
	}

	// reset some fields based on channel meta
	// 重置某些字段，例如模型名称等
	if info.Request != nil {
		info.Request.SetModelName(info.OriginModelName)
	}
}

// 定义支持流式选项的通道类型
var streamSupportedChannels = map[int]bool{
	constant.ChannelTypeOpenAI:         true,
	constant.ChannelTypeAnthropic:      true,
	constant.ChannelTypeAws:            true,
	constant.ChannelTypeGemini:         true,
	constant.ChannelCloudflare:         true,
	constant.ChannelTypeAzure:          true,
	constant.ChannelTypeVolcEngine:     true,
	constant.ChannelTypeOllama:         true,
	constant.ChannelTypeXai:            true,
	constant.ChannelTypeDeepSeek:       true,
	constant.ChannelTypeBaiduV2:        true,
	constant.ChannelTypeZhipu_v4:       true,
	constant.ChannelTypeAli:            true,
	constant.ChannelTypeSubmodel:       true,
	constant.ChannelTypeCodex:          true,
	constant.ChannelTypeMoonshot:       true,
	constant.ChannelTypeMiniMax:        true,
	constant.ChannelTypeSiliconFlow:    true,
	constant.ChannelTypeAdvancedCustom: true,
	constant.ChannelTypeSub2API:        true,
	constant.ChannelTypeNewAPI:         true,
	constant.ChannelTypeVLLM:           true,
	constant.ChannelTypeSGLang:         true,
	constant.ChannelTypeAntigravity:    true,
	constant.ChannelTypeTencent:        true,
}

func (info *RelayInfo) ToString() string {
	if info == nil {
		return "RelayInfo<nil>"
	}

	// Basic info
	b := &strings.Builder{}
	fmt.Fprintf(b, "RelayInfo{ ")
	fmt.Fprintf(b, "RelayFormat: %s, ", info.RelayFormat)
	fmt.Fprintf(b, "RelayMode: %d, ", info.RelayMode)
	fmt.Fprintf(b, "IsStream: %t, ", info.IsStream)
	fmt.Fprintf(b, "IsPlayground: %t, ", info.IsPlayground)
	fmt.Fprintf(b, "RequestURLPath: %q, ", info.RequestURLPath)
	fmt.Fprintf(b, "OriginModelName: %q, ", info.OriginModelName)
	if info.BillingModelName != "" && info.BillingModelName != info.OriginModelName {
		fmt.Fprintf(b, "BillingModelName: %q, ", info.BillingModelName)
	}
	fmt.Fprintf(b, "EstimatePromptTokens: %d, ", info.estimatePromptTokens)
	fmt.Fprintf(b, "ShouldIncludeUsage: %t, ", info.ShouldIncludeUsage)
	fmt.Fprintf(b, "DisablePing: %t, ", info.DisablePing)
	fmt.Fprintf(b, "SendResponseCount: %d, ", info.SendResponseCount)
	fmt.Fprintf(b, "FinalPreConsumedQuota: %d, ", info.FinalPreConsumedQuota)

	// User & token info (mask secrets)
	fmt.Fprintf(b, "User{ Id: %d, Email: %q, Group: %q, UsingGroup: %q, Quota: %d }, ",
		info.UserId, common.MaskEmail(info.UserEmail), info.UserGroup, info.UsingGroup, info.UserQuota)
	fmt.Fprintf(b, "Token{ Id: %d, Unlimited: %t, Key: ***masked*** }, ", info.TokenId, info.TokenUnlimited)

	// Time info
	latencyMs := info.FirstResponseTime.Sub(info.StartTime).Milliseconds()
	fmt.Fprintf(b, "Timing{ Start: %s, FirstResponse: %s, LatencyMs: %d }, ",
		info.StartTime.Format(time.RFC3339Nano), info.FirstResponseTime.Format(time.RFC3339Nano), latencyMs)

	// Audio / realtime
	if info.InputAudioFormat != "" || info.OutputAudioFormat != "" || len(info.RealtimeTools) > 0 || info.AudioUsage {
		fmt.Fprintf(b, "Realtime{ AudioUsage: %t, InFmt: %q, OutFmt: %q, Tools: %d }, ",
			info.AudioUsage, info.InputAudioFormat, info.OutputAudioFormat, len(info.RealtimeTools))
	}

	// Reasoning
	if info.ReasoningEffort != "" {
		fmt.Fprintf(b, "ReasoningEffort: %q, ", info.ReasoningEffort)
	}

	// Price data (non-sensitive)
	if info.PriceData.UsePrice {
		fmt.Fprintf(b, "PriceData{ %s }, ", info.PriceData.ToSetting())
	}

	// Channel metadata (mask ApiKey)
	if info.ChannelMeta != nil {
		cm := info.ChannelMeta
		fmt.Fprintf(b, "ChannelMeta{ Type: %d, Id: %d, IsMultiKey: %t, MultiKeyIndex: %d, BaseURL: %q, ApiType: %d, ApiVersion: %q, Organization: %q, CreateTime: %d, UpstreamModelName: %q, IsModelMapped: %t, SupportStreamOptions: %t, ApiKey: ***masked*** }, ",
			cm.ChannelType, cm.ChannelId, cm.ChannelIsMultiKey, cm.ChannelMultiKeyIndex, cm.ChannelBaseUrl, cm.ApiType, cm.ApiVersion, cm.Organization, cm.ChannelCreateTime, cm.UpstreamModelName, cm.IsModelMapped, cm.SupportStreamOptions)
	}

	// Responses usage info (non-sensitive)
	if info.ResponsesUsageInfo != nil && len(info.ResponsesUsageInfo.BuiltInTools) > 0 {
		fmt.Fprintf(b, "ResponsesTools{ ")
		first := true
		for name, tool := range info.ResponsesUsageInfo.BuiltInTools {
			if !first {
				fmt.Fprintf(b, ", ")
			}
			first = false
			if tool != nil {
				fmt.Fprintf(b, "%s: calls=%d", name, tool.CallCount)
			} else {
				fmt.Fprintf(b, "%s: calls=0", name)
			}
		}
		fmt.Fprintf(b, " }, ")
	}

	fmt.Fprintf(b, "}")
	return b.String()
}
