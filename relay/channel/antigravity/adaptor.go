package antigravity

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/antigravity/modelname"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

const streamPath = "/v1internal:streamGenerateContent"

type Adaptor struct {
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil || info.ChannelMeta == nil {
		return
	}
	info.ChannelSetting.HTTPProtocol = dto.HTTPProtocolHTTP1
	info.ChannelSetting.HTTP2ConnectionShards = 1
	if info.ChannelSetting.ResponseHeaderTimeoutSeconds == 0 {
		info.ChannelSetting.ResponseHeaderTimeoutSeconds = dto.MaxResponseHeaderTimeoutSeconds
	}
}

// GetRequestURL 始终走上游的流式接口：非流式下游由 DoResponse 聚合流式帧得到，
// 因为 Antigravity 对 Claude 这类模型不接受一次性返回。
func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return strings.TrimRight(a.baseURL(info), "/") + streamPath + "?alt=sse", nil
}

func (a *Adaptor) baseURL(info *relaycommon.RelayInfo) string {
	baseURL := strings.TrimSpace(info.ChannelBaseUrl)
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(constant.ChannelTypeAntigravity)
	}
	return baseURL
}

func (a *Adaptor) credential(c *gin.Context, info *relaycommon.RelayInfo) (*service.AntigravityCredential, error) {
	return service.EnsureAntigravityCredential(
		c.Request.Context(),
		info.ChannelId,
		info.ApiKey,
		a.baseURL(info),
		info.ChannelSetting,
	)
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	credential, err := a.credential(c, info)
	if err != nil {
		return err
	}
	req.Set("Authorization", "Bearer "+credential.AccessToken)
	req.Set("Content-Type", "application/json")
	req.Set("User-Agent", credential.UserAgent)
	return nil
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	result, err := service.ConvertRequest(c, info, types.RelayFormatGemini, request)
	if err != nil {
		return nil, err
	}
	return a.wrapGeminiRequest(c, info, result.Value)
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	result, err := service.ConvertRequest(c, info, types.RelayFormatGemini, request)
	if err != nil {
		return nil, err
	}
	return a.wrapGeminiRequest(c, info, result.Value)
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	result, err := service.ConvertRequest(c, info, types.RelayFormatGemini, &request)
	if err != nil {
		return nil, err
	}
	return a.wrapGeminiRequest(c, info, result.Value)
}

func (a *Adaptor) ConvertGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (any, error) {
	originalThinking := request.GenerationConfig.ThinkingConfig
	if err := relayconvert.ApplyGeminiThinkingConfigChecked(request, info); err != nil {
		return nil, err
	}
	if originalThinking != nil && originalThinking != request.GenerationConfig.ThinkingConfig {
		config := request.GenerationConfig.ThinkingConfig
		if config == nil {
			config = &dto.GeminiThinkingConfig{}
			request.GenerationConfig.ThinkingConfig = config
		}
		config.IncludeRawThoughts = originalThinking.IncludeRawThoughts
		config.EnableThinking = originalThinking.EnableThinking
		config.PrefixMismatchBehavior = originalThinking.PrefixMismatchBehavior
	}
	if len(request.Contents) > 0 && request.Contents[0].Role == "" {
		request.Contents[0].Role = "user"
	}
	return a.wrapGeminiRequest(c, info, request)
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/rerank")
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	return nil, errors.New("antigravity channel does not support the embeddings endpoint")
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	return nil, errors.New("antigravity channel does not support the audio endpoint")
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	return nil, errors.New("antigravity channel does not support the images endpoint; use a chat model that returns inline images")
}

func (a *Adaptor) wrapGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, value any) (any, error) {
	geminiRequest, err := geminiRequestFromValue(value)
	if err != nil {
		return nil, err
	}
	credential, err := a.credential(c, info)
	if err != nil {
		return nil, err
	}
	upstreamModel := modelname.Resolve(info.UpstreamModelName, requestEffort(info, geminiRequest))
	info.FinalRequestRelayFormat = types.RelayFormatGemini
	return buildRequestBody(upstreamModel, credential.ProjectID, geminiRequest, requestOptions{
		settings: info.ChannelSetting,
		configuredThoughtSignature: info.RelayFormat != types.RelayFormatGemini &&
			relayconvert.AntigravityConfiguredThoughtSignature(info.ConvOptions()),
		seed: requestSeed{
			channelID:     info.GetChannelID(),
			clientTokenID: info.TokenId,
			fingerprint:   carriedFingerprint(info, geminiRequest),
		},
	})
}

// requestEffort 取客户端的 reasoning 档位：优先用 RelayInfo 里规整过的值，
// 其次用 Gemini 请求体里的 thinkingLevel，都没有时由 modelname.Resolve 用缺省档位。
func requestEffort(info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) string {
	if effort := info.GetReasoningEffort(); effort != "" {
		return effort
	}
	if request != nil && request.GenerationConfig.ThinkingConfig != nil {
		return request.GenerationConfig.ThinkingConfig.ThinkingLevel
	}
	return ""
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	if info.IsStream {
		// An error that replaces the whole answer must not be read as a stream
		// that ended: the handler would close it with a fabricated stop before
		// the error surfaced. The first event is read ahead, so a whole-answer
		// error is reported here as the non-stream lane reports the same
		// envelope — 502 + bad_response_body, on the always-skip-retry list, so
		// the consumed body is never replayed. An error after frames is recorded
		// by the reader and reported once the handler delivered them.
		if firstErr := streamFirstError(resp); firstErr != nil {
			// The scanner never starts on this path, so the body stays open
			// unless it is closed here. DoResponse owns what it consumed.
			resp.Body.Close()
			return nil, types.NewOpenAIError(firstErr, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
		unwrapped := newUnwrapReader(resp.Body)
		resp.Body = unwrapped
		usage, apiErr := a.streamResponse(c, resp, info)
		if apiErr != nil {
			return usage, apiErr
		}
		// The reader refused a frame the upstream wrote after the answer had
		// already been delivered. The client read everything up to that point and
		// the handler has ended the stream on the error, so the answer is billed
		// for what it delivered instead of being refunded as a request that never
		// produced anything: returning nil here skipped settlement and left the
		// reservation to the refund path in RefundFailedRequestBilling.
		if unwrapped.err != nil && unwrapped.parsedFrames() > 0 {
			return usage, nil
		}
		if unwrapped.err != nil {
			return nil, types.NewOpenAIError(unwrapped.err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
		return usage, nil
	}

	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	unwrapped, err := unwrapResponseBody(raw)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	resp.Body = io.NopCloser(bytes.NewReader(unwrapped))
	// 上游恒为 SSE，聚合后的正文是单个 JSON 文档；上游的媒体类型与附件头
	// 描述的是它自己的流式帧，若原样转给客户端，浏览器会把 JSON 当附件下载。
	resp.Header.Set("Content-Type", "application/json")
	resp.Header.Del("Content-Disposition")
	return a.handleResponse(c, resp, info)
}

// streamResponse dispatches a streaming response to the handler the mode needs.
func (a *Adaptor) streamResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	if info.RelayMode == relayconstant.RelayModeResponses {
		return gemini.GeminiResponsesStreamHandler(c, info, resp)
	}
	if info.RelayMode == relayconstant.RelayModeGemini {
		return gemini.GeminiTextGenerationStreamHandler(c, info, resp)
	}
	return gemini.GeminiChatStreamHandler(c, info, resp)
}

// handleResponse dispatches a response the non-stream lane already unwrapped.
func (a *Adaptor) handleResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	if info.RelayMode == relayconstant.RelayModeResponses {
		return gemini.GeminiResponsesHandler(c, info, resp)
	}
	if info.RelayMode == relayconstant.RelayModeGemini {
		return gemini.GeminiTextGenerationHandler(c, info, resp)
	}
	return gemini.GeminiChatHandler(c, info, resp)
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
