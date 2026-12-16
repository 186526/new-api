package tencent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	contentType, err := a.OutboundContentType(c, info)
	if err != nil {
		return nil, fmt.Errorf("resolve content type failed: %w", err)
	}
	// Both halves of the canonical request are resolved before the hash is taken,
	// and the hash is taken before anything installs a reader on a request. The
	// only fallible step left after the install is the send itself, which
	// DoApiRequest already owns through its body handoff.
	payloadHash, outboundBody, err := hashRequestBody(requestBody)
	if err != nil {
		return nil, err
	}
	a.Sign = getTencentSign(payloadHash, a, fullRequestURL, contentType)
	return channel.DoApiRequest(a, c, info, outboundBody)
}

// hashRequestBody returns the sha256, in hex, of the bytes the request will send,
// together with the body to send them from.
//
// A replayable body hands out a cursor of its own, so the hash is taken there and
// the body goes back untouched: a disk-spilled body stays on disk instead of
// being read into one heap buffer, and the reader the transport closes stays the
// one ApplyUpstreamBodyMetadata installs from it. The cursor is closed on the
// failing path too, because only the transport closes an installed reader and
// this request may never reach it.
//
// A body without a replay source can only be read once, so it is read here and
// sent from the bytes that were hashed, which is what this lane always did for
// every body.
func hashRequestBody(requestBody io.Reader) (string, io.Reader, error) {
	if requestBody == nil {
		return sha256hex(""), nil, nil
	}
	if replayable, ok := requestBody.(common.ReplayableBody); ok {
		cursor, err := replayable.NewReader()
		if err != nil {
			return "", nil, fmt.Errorf("replay request body failed: %w", err)
		}
		hash := sha256.New()
		_, readErr := io.Copy(hash, cursor)
		closeErr := cursor.Close()
		if readErr != nil {
			return "", nil, fmt.Errorf("read request body failed: %w", readErr)
		}
		if closeErr != nil {
			return "", nil, fmt.Errorf("close request body failed: %w", closeErr)
		}
		return hex.EncodeToString(hash.Sum(nil)), requestBody, nil
	}
	body, err := io.ReadAll(requestBody)
	if err != nil {
		return "", nil, fmt.Errorf("read request body failed: %w", err)
	}
	return sha256hex(string(body)), bytes.NewReader(body), nil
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
