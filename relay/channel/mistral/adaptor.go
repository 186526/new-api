package mistral

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type Adaptor struct {
}

func (a *Adaptor) ConvertGeminiRequest(*gin.Context, *relaycommon.RelayInfo, *dto.GeminiChatRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

// ConvertClaudeRequest turns a Claude Messages request into the chat body
// Mistral accepts. The upstream serves the Claude format nowhere, so the request
// is converted first and the resulting chat request is rewritten the way a chat
// request is, which keeps one set of rewrites for both entry formats. The stored
// body holds the Claude document the client sent, so the conversion result is
// rewritten directly instead of going through requestOpenAI2Mistral.
func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	if request == nil {
		return nil, types.NewErrorWithStatusCode(errors.New("request is nil"), types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	converted, err := service.ClaudeToOpenAIRequest(*request, info)
	if err != nil {
		return nil, err
	}
	// The session a client declares only in its headers has to be read before
	// attribution runs: attribution writes the caller-derived fallback ids into
	// the metadata, and reading them back would turn that fallback into a cache
	// key shared by every conversation of the token.
	backfillPromptCacheKey(c, converted, info)
	ledger, err := clientBodyLedger(c, info)
	if err != nil {
		return nil, err
	}
	if len(request.Metadata) > 0 {
		var hints vibeRequestHints
		hints.readMetadata(request.Metadata)
		converted.Metadata, err = encodeMistralMetadata(hints.metadata)
		if err != nil {
			return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
	}
	converted, err = attributedRequest(c, converted, info, ledger)
	if err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	cacheDeclaredAffinity(c, converted, info)
	body, err := requestTypedOpenAI2Mistral(converted, ledger)
	if err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	return body, nil
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
	info.ConvOptions().WebSearch = encodeWebSearch()
}

// GetRequestURL is the upstream endpoint for the body this adaptor built.
// Mistral serves only the chat and Responses endpoints, so a Claude Messages
// request is sent to the chat endpoint once ConvertClaudeRequest has turned it
// into a chat body; the client's own /v1/messages path would be a 404 there.
//
// The guard reads the final request format rather than RelayFormat, because a
// request the relay upgraded to the Responses protocol keeps RelayFormat at
// "claude" while its body is a Responses body: relay/claude_handler.go hands
// such a request to textRequestViaResponses, which sets the path to
// /v1/responses, and the conversion chain records "openai_responses". That body
// belongs on /v1/responses, so the chat endpoint is returned only when the body
// is not a Responses one. On the plain Claude path the chain ends at "openai"
// (appended by service.ClaudeToOpenAIRequest) and the chat endpoint is returned.
func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info.ChannelMeta != nil && info.ChannelType == constant.ChannelTypeMistral &&
		info.RelayFormat == types.RelayFormatClaude &&
		info.GetFinalRequestRelayFormat() != types.RelayFormatOpenAIResponses {
		return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, "/v1/chat/completions", info.ChannelType), nil
	}
	return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, info.RequestURLPath, info.ChannelType), nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	req.Set("Authorization", "Bearer "+info.ApiKey)
	if userAgent := c.Request.UserAgent(); userAgent != "" {
		req.Set("User-Agent", userAgent)
	}
	// x-affinity routes the prompt cache to the same upstream node; it does not
	// affect billing, so every Mistral request may carry it.
	affinity := info.MistralAffinity
	if affinity == "" {
		affinity = resolveVibeRequestIdentity(c, nil, info).Affinity
	}
	if affinity != "" {
		req.Set("x-affinity", affinity)
	}
	return nil
}

// ConvertOpenAIRequest turns a chat request into the chat body Mistral accepts.
// On a plain /v1/chat/completions request the client's stored body is forwarded
// and only the members Mistral rejects are rewritten, which is what keeps the
// upstream prompt cache matching.
//
// A bridged request is converted from the request object instead. On
// /v1/responses and on the Gemini entry the stored body is the client's own
// Responses or Gemini document, so reading it as a chat request leaves no
// messages array and the conversion fails with "unexpected end of JSON input".
// info.ProtocolBridgeApplied is set by relay/protocol_bridge.go only on an
// attempt the bridge converted, so the plain chat entry keeps its existing
// body byte for byte.
func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	ledger, err := clientBodyLedger(c, info)
	if err != nil {
		return nil, err
	}
	// A 402 retry rebuilds the body from this same request. Keep generated
	// metadata and the header-derived cache key local to one attempt.
	attempt := *request
	request = &attempt
	// Read a header-declared session before attribution fills the metadata with
	// the caller-derived fallback id.
	backfillPromptCacheKey(c, request, info)
	request, err = attributedRequest(c, request, info, ledger)
	if err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	cacheDeclaredAffinity(c, request, info)
	var body []byte
	if info != nil && info.ProtocolBridgeApplied != "" {
		body, err = requestTypedOpenAI2Mistral(request, ledger)
	} else {
		body, err = requestOpenAI2Mistral(c, request, ledger)
	}
	if err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	return body, nil
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, nil
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

// ConvertOpenAIResponsesRequest refuses the Responses protocol: Mistral
// channels serve chat completions only, and every inbound format is converted
// to a chat body before it is sent. Refusing here keeps a Responses request
// from reaching the upstream with a body the channel never sanitized, which is
// what the deleted passthrough did.
func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	return nil, types.NewErrorWithStatusCode(errors.New("Mistral channels accept only chat completions requests"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return channel.DoApiRequest(a, c, info, requestBody)
}

// DoResponse reads the answer in the format the attempt was sent in. A request
// converted to a chat body reaches the chat handlers below; a Responses request
// only reaches here when the channel forwards the body unchanged, because
// PrepareResponsesRequest returns before ConvertOpenAIResponsesRequest runs and
// the relay has already sent it to /v1/responses. That body needs the Responses
// readers, or the chat ones drop every event of a stream and read a Responses
// document as a chat answer with no completion tokens.
func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	if info.RelayFormat == types.RelayFormatOpenAIResponses {
		if info.IsStream {
			return openai.OaiResponsesStreamHandler(c, info, resp)
		}
		return openai.OaiResponsesHandler(c, info, resp)
	}
	if info.IsStream {
		resp.Body = rewriteContentPartsStream(resp.Body)
		usage, err = openai.OaiStreamHandler(c, info, resp)
	} else {
		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return nil, types.NewOpenAIError(readErr, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
		}
		body = rewriteResponseBody(body)
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
		usage, err = openai.OpenaiHandler(c, info, resp)
	}
	return
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}

// backfillPromptCacheKey gives the chat body the session id a Claude Code
// client declares only in its headers. The Claude conversion reads
// metadata.user_id or metadata.session_id, so a request that carries neither
// reaches Mistral with no prompt_cache_key and its prompt cache is keyed by
// nothing the gateway controls. Only a header the client sent is read: the
// token fallback routes through x-affinity, and copying it here would put
// every conversation of one token under the same cache key.
func backfillPromptCacheKey(c *gin.Context, converted *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) {
	if c == nil || converted == nil || converted.PromptCacheKey != "" || info == nil || info.ChannelMeta == nil {
		return
	}
	if !info.ChannelSetting.UsesSessionAffinity() {
		return
	}
	if declared := declaredHeaderSession(c); declared != "" {
		converted.PromptCacheKey = declared
	}
}

// declaredHeaderSession names the conversation a client declares in a request
// header, in the order the identity resolver reads them.
func declaredHeaderSession(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	for _, key := range []string{"x-affinity", "X-Claude-Code-Session-Id", "Session_id", "Session-Id", "Thread_id", "Thread-Id", "X-Session-Id"} {
		if value := strings.TrimSpace(c.GetHeader(key)); value != "" {
			return value
		}
	}
	return ""
}

// cacheDeclaredAffinity keeps the x-affinity the conversion resolved, so the
// header writer reuses it instead of resolving the identity a second time
// against a body that has already been rewritten. The attributed request is
// passed in because a bridged request carries its session in the converted
// object, not in the body the client sent.
func cacheDeclaredAffinity(c *gin.Context, request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) {
	if info == nil || info.ChannelMeta == nil || info.MistralAffinity != "" {
		return
	}
	resolveVibeRequestIdentity(c, request, info)
}
