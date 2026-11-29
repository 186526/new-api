package coze

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type Adaptor struct {
}

func (a *Adaptor) ConvertGeminiRequest(*gin.Context, *common.RelayInfo, *dto.GeminiChatRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

// ConvertAudioRequest implements channel.Adaptor.
func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *common.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	return nil, errors.New("not implemented")
}

// ConvertClaudeRequest implements channel.Adaptor.
func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *common.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/messages")
}

// ConvertEmbeddingRequest implements channel.Adaptor.
func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *common.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	return nil, errors.New("not implemented")
}

// ConvertImageRequest implements channel.Adaptor.
func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *common.RelayInfo, request dto.ImageRequest) (any, error) {
	return nil, errors.New("not implemented")
}

// ConvertOpenAIRequest implements channel.Adaptor.
func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *common.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	return convertCozeChatRequest(c, *request), nil
}

// ConvertOpenAIResponsesRequest implements channel.Adaptor.
func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *common.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/responses")
}

// ConvertRerankRequest implements channel.Adaptor.
func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, errors.New("not implemented")
}

// chatCompletionTimeout bounds a non-streaming request's wait for the upstream
// chat to leave the in_progress state. The poll loop has no other deadline, so
// an upstream chat that never finishes used to keep the request goroutine
// alive forever.
var chatCompletionTimeout = 10 * time.Minute

// chatPollInterval is the pause between two status reads of the same chat.
var chatPollInterval = time.Second

// readChatCreation reads the answer of the chat creation call and releases its
// body. The body is not handed to a handler, so this is the only place that
// closes it; leaving it open held the connection until the poll loop ended.
func readChatCreation(resp *http.Response) (CozeChatResponse, error) {
	var cozeResponse CozeChatResponse
	respBody, err := io.ReadAll(resp.Body)
	service.CloseResponseBodyGracefully(resp)
	if err != nil {
		return cozeResponse, err
	}
	if err := json.Unmarshal(respBody, &cozeResponse); err != nil {
		return cozeResponse, err
	}
	if cozeResponse.Code != 0 {
		return cozeResponse, errors.New(cozeResponse.Msg)
	}
	return cozeResponse, nil
}

// DoRequest implements channel.Adaptor.
func (a *Adaptor) DoRequest(c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (any, error) {
	if info.IsStream {
		return channel.DoApiRequest(a, c, info, requestBody)
	}
	// 首先发送创建消息请求，成功后再发送获取消息请求
	// 发送创建消息请求
	resp, err := channel.DoApiRequest(a, c, info, requestBody)
	if err != nil {
		return nil, err
	}
	// 解析 resp
	cozeResponse, err := readChatCreation(resp)
	if err != nil {
		return nil, err
	}
	c.Set("coze_conversation_id", cozeResponse.Data.ConversationId)
	c.Set("coze_chat_id", cozeResponse.Data.Id)

	pollCtx, cancel := context.WithTimeout(c.Request.Context(), chatCompletionTimeout)
	defer cancel()
	// 轮询检查消息是否完成
	for {
		isComplete, err := checkIfChatComplete(pollCtx, a, c, info)
		if err != nil {
			return nil, err
		}
		if isComplete {
			break
		}
		select {
		case <-pollCtx.Done():
			return nil, fmt.Errorf("waiting for the Coze chat to complete: %w", pollCtx.Err())
		case <-time.After(chatPollInterval):
		}
	}
	// 发送获取消息请求。本次请求用请求自身的 context：消息列表的响应体要到
	// cozeChatHandler 里才读完，而 pollCtx 的 defer cancel() 在 DoRequest 返回时
	// 就执行，传输层会中止尚未读完的 body，长回答因此被截断。
	return getChatDetail(c.Request.Context(), a, c, info)
}

// DoResponse implements channel.Adaptor.
func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *common.RelayInfo) (usage any, err *types.NewAPIError) {
	if info.IsStream {
		usage, err = cozeChatStreamHandler(c, info, resp)
	} else {
		usage, err = cozeChatHandler(c, info, resp)
	}
	return
}

// GetChannelName implements channel.Adaptor.
func (a *Adaptor) GetChannelName() string {
	return ChannelName
}

// GetModelList implements channel.Adaptor.
func (a *Adaptor) GetModelList() []string {
	return ModelList
}

// GetRequestURL implements channel.Adaptor.
func (a *Adaptor) GetRequestURL(info *common.RelayInfo) (string, error) {
	return fmt.Sprintf("%s/v3/chat", info.ChannelBaseUrl), nil
}

// Init implements channel.Adaptor.
func (a *Adaptor) Init(info *common.RelayInfo) {

}

// SetupRequestHeader implements channel.Adaptor.
func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *common.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	req.Set("Authorization", "Bearer "+info.ApiKey)
	return nil
}
