package tencent

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

type Adaptor struct {
	Sign      string
	AppID     int64
	SecretId  string
	SecretKey string
	Action    string
	Version   string
	Timestamp int64
}

func (a *Adaptor) ConvertGeminiRequest(*gin.Context, *relaycommon.RelayInfo, *dto.GeminiChatRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) ConvertClaudeRequest(*gin.Context, *relaycommon.RelayInfo, *dto.ClaudeRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/messages")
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
	a.Action = "ChatCompletions"
	a.Version = "2023-09-01"
	a.Timestamp = common.GetTimestamp()
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return fmt.Sprintf("%s/", info.ChannelBaseUrl), nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	req.Set("Authorization", a.Sign)
	req.Set("X-TC-Action", a.Action)
	req.Set("X-TC-Version", a.Version)
	req.Set("X-TC-Timestamp", strconv.FormatInt(a.Timestamp, 10))
	return nil
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	apiKey := common.GetContextKeyString(c, constant.ContextKeyChannelKey)
	apiKey = strings.TrimPrefix(apiKey, "Bearer ")
	appId, secretId, secretKey, err := parseTencentConfig(apiKey)
	if err != nil {
		return nil, err
	}
	a.AppID = appId
	a.SecretId = secretId
	a.SecretKey = secretKey
	// The signature covers the bytes that are actually sent, so it is computed
	// in DoRequest: RemoveDisabledFields and the parameter override rewrite the
	// body after this converter returns.
	return requestOpenAI2Tencent(a, *request), nil
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/rerank")
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/responses")
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	// The timestamp and signature belong to the bytes that leave this call.
	// Signing in ConvertOpenAIRequest signed an earlier encoding of the body,
	// which RemoveDisabledFields and the parameter override rewrite afterwards.
	a.Timestamp = common.GetTimestamp()
	body, err := readRequestBodyBytes(requestBody)
	if err != nil {
		return nil, err
	}
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	contentType, err := a.OutboundContentType(c, info)
	if err != nil {
		return nil, fmt.Errorf("resolve content type failed: %w", err)
	}
	a.Sign = getTencentSign(body, a, fullRequestURL, contentType)
	return channel.DoApiRequest(a, c, info, bytes.NewReader(body))
}

// OutboundContentType resolves the content-type the request will carry.
// SetupApiRequestHeader forwards the client's header and a channel header
// override can still replace it, so signing this value keeps the canonical
// header equal to the one the upstream sees. A client that sends
// "application/json; charset=utf-8" would otherwise be signed as the bare
// media type and rejected.
func (a *Adaptor) OutboundContentType(c *gin.Context, info *relaycommon.RelayInfo) (string, error) {
	header := http.Header{}
	channel.SetupApiRequestHeader(info, c, &header)
	overrides, err := channel.ResolveHeaderOverride(info, c)
	if err != nil {
		return "", err
	}
	for key, value := range overrides {
		if strings.EqualFold(key, "content-type") {
			header.Set("Content-Type", value)
		}
	}
	return header.Get("Content-Type"), nil
}

// readRequestBodyBytes reads the outbound body once so its exact bytes can be
// signed, and hands them back for the request.
func readRequestBodyBytes(requestBody io.Reader) ([]byte, error) {
	if requestBody == nil {
		return nil, nil
	}
	body, err := io.ReadAll(requestBody)
	if err != nil {
		return nil, fmt.Errorf("read request body failed: %w", err)
	}
	return body, nil
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	if info.IsStream {
		usage, err = tencentStreamHandler(c, info, resp)
	} else {
		usage, err = tencentHandler(c, info, resp)
	}
	return
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
