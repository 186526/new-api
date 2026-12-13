package coze

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
)

func convertCozeChatRequest(c *gin.Context, request dto.GeneralOpenAIRequest) *CozeChatRequest {
	var messages []CozeEnterMessage
	// 将 request的messages的role为user的content转换为CozeMessage
	for _, message := range request.Messages {
		if message.Role == "user" {
			messages = append(messages, CozeEnterMessage{
				Role:    "user",
				Content: message.Content,
				// TODO: support more content type
				ContentType: "text",
			})
		}
	}
	user := request.User
	if len(user) == 0 {
		user = json.RawMessage(helper.GetResponseID(c))
	}
	cozeRequest := &CozeChatRequest{
		BotId:              c.GetString("bot_id"),
		UserId:             user,
		AdditionalMessages: messages,
		Stream:             lo.FromPtrOr(request.Stream, false),
	}
	return cozeRequest
}

func cozeChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	service.CloseResponseBodyGracefully(resp)
	// convert coze response to openai response
	var response dto.TextResponse
	var cozeResponse CozeChatDetailResponse
	response.Model = info.UpstreamModelName
	err = json.Unmarshal(responseBody, &cozeResponse)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if cozeResponse.Code != 0 {
		return nil, types.NewError(errors.New(cozeResponse.Msg), types.ErrorCodeBadResponseBody)
	}
	// 从上下文获取 usage
	var usage dto.Usage
	usage.PromptTokens = c.GetInt("coze_input_count")
	usage.CompletionTokens = c.GetInt("coze_output_count")
	usage.TotalTokens = c.GetInt("coze_token_count")
	response.Usage = usage
	response.Id = helper.GetResponseID(c)

	var responseContent json.RawMessage
	for _, data := range cozeResponse.Data {
		if data.Type == "answer" {
			responseContent = data.Content
			response.Created = data.CreatedAt
		}
	}
	// 添加 response.Choices
	response.Choices = []dto.OpenAITextResponseChoice{
		{
			Index:        0,
			Message:      dto.Message{Role: "assistant", Content: responseContent},
			FinishReason: "stop",
		},
	}
	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err := c.Writer.Write(jsonResponse); err != nil {
		common.SysLog(common.LogText("%s response write failed: %s", ChannelName, err.Error()))
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}

	return &usage, nil
}

func cozeChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	resp.Body = newCozeStreamBody(resp.Body)
	id := helper.GetResponseID(c)
	var responseText strings.Builder
	usage := &dto.Usage{}

	// StreamScannerHandler owns the upstream body from here: it delivers the
	// relay's ping keepalive, the upstream-silence watchdog, client-disconnect
	// detection and the goroutine cleanup, and closes the body when it stops.
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var frame cozeStreamFrame
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			common.SysLog(common.LogText("error_unmarshalling_stream_response: %s", err.Error()))
			sr.Error(err)
			return
		}

		switch frame.Event {
		case "conversation.chat.completed":
			var chatData CozeChatResponseData
			if err := json.Unmarshal(frame.Payload, &chatData); err != nil {
				common.SysLog(common.LogText("error_unmarshalling_stream_response: %s", err.Error()))
				sr.Error(err)
				return
			}
			usage.PromptTokens = chatData.Usage.InputCount
			usage.CompletionTokens = chatData.Usage.OutputCount
			usage.TotalTokens = chatData.Usage.TokenCount
			stopResponse := helper.GenerateStopResponse(id, common.GetTimestamp(), info.UpstreamModelName, "stop")
			if err := helper.ObjectData(c, stopResponse); err != nil {
				sr.Error(err)
			}

		case "conversation.message.delta":
			var messageData CozeChatV3MessageDetail
			if err := json.Unmarshal(frame.Payload, &messageData); err != nil {
				common.SysLog(common.LogText("error_unmarshalling_stream_response: %s", err.Error()))
				sr.Error(err)
				return
			}
			var content string
			if err := json.Unmarshal(messageData.Content, &content); err != nil {
				common.SysLog(common.LogText("error_unmarshalling_stream_response: %s", err.Error()))
				sr.Error(err)
				return
			}
			responseText.WriteString(content)

			openaiResponse := dto.ChatCompletionsStreamResponse{
				Id:      id,
				Object:  "chat.completion.chunk",
				Created: common.GetTimestamp(),
				Model:   info.UpstreamModelName,
				Choices: []dto.ChatCompletionsStreamResponseChoice{{Index: 0}},
			}
			openaiResponse.Choices[0].Delta.SetContentString(content)
			if err := helper.ObjectData(c, openaiResponse); err != nil {
				sr.Error(err)
			}

		case "error":
			var errorData CozeError
			if err := json.Unmarshal(frame.Payload, &errorData); err != nil {
				common.SysLog(common.LogText("error_unmarshalling_stream_response: %s", err.Error()))
				sr.Error(err)
				return
			}
			common.SysLog(common.LogText("stream event error: %v %v", errorData.Code, errorData.Message))
		}
	})

	// StreamScannerHandler published the status, so a refused [DONE] was recorded
	// by recordWriteFailure. The deltas the client already read are delivered, so
	// the refusal is logged here instead of returned as a refund.
	if err := helper.Done(c); err != nil {
		common.SysLog(common.LogText("error_writing_stream_done: %s", err.Error()))
	}
	if usage.TotalTokens == 0 {
		usage = service.ResponseText2Usage(c, responseText.String(), info.UpstreamModelName, c.GetInt("coze_input_count"))
	}
	return usage, nil
}

// cozeStreamFrame is one SSE frame of the Coze chat stream folded into a single
// data line. Coze names the event in a separate "event:" line and repeats
// nothing of it in the payload, while helper.StreamScannerHandler delivers only
// "data:" lines; the name has to travel with the payload because
// conversation.message.delta and conversation.message.completed carry bodies of
// the same shape.
type cozeStreamFrame struct {
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload"`
}

// cozeStreamBody folds Coze's two-line SSE frames into the one-line frames
// helper.StreamScannerHandler delivers.
type cozeStreamBody struct {
	source  *bufio.Reader
	closer  io.Closer
	pending []byte
}

func newCozeStreamBody(body io.ReadCloser) *cozeStreamBody {
	return &cozeStreamBody{source: bufio.NewReader(body), closer: body}
}

func (b *cozeStreamBody) Close() error {
	return b.closer.Close()
}

func (b *cozeStreamBody) Read(p []byte) (int, error) {
	for len(b.pending) == 0 {
		line, err := b.next()
		if line == "" && err != nil {
			return 0, err
		}
		b.pending = []byte(line)
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}

// next reads one SSE frame and returns it as a single data line. Frames without
// a payload are skipped, as the event-only lines Coze writes before them carry
// nothing the handler reads.
func (b *cozeStreamBody) next() (string, error) {
	var event, payload string
	for {
		line, err := b.source.ReadString('\n')
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			payload = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
		frameEnded := strings.TrimRight(line, "\r\n") == "" || err != nil
		if frameEnded && payload != "" {
			return formatCozeStreamFrame(event, payload), nil
		}
		if err != nil {
			return "", err
		}
	}
}

func formatCozeStreamFrame(event, payload string) string {
	envelope, err := json.Marshal(cozeStreamFrame{Event: event, Payload: json.RawMessage(payload)})
	if err != nil {
		return "data: " + payload + "\n\n"
	}
	return "data: " + string(envelope) + "\n\n"
}

func checkIfChatComplete(ctx context.Context, a *Adaptor, c *gin.Context, info *relaycommon.RelayInfo) (bool, error) {
	requestURL := fmt.Sprintf("%s/v3/chat/retrieve", info.ChannelBaseUrl)

	requestURL = requestURL + "?conversation_id=" + c.GetString("coze_conversation_id") + "&chat_id=" + c.GetString("coze_chat_id")
	// 将 conversationId和chatId作为参数发送get请求
	req, err := http.NewRequestWithContext(ctx, "GET", requestURL, nil)
	if err != nil {
		return false, err
	}
	err = a.SetupRequestHeader(c, &req.Header, info)
	if err != nil {
		return false, err
	}

	resp, err := doRequest(req, info) // 调用 doRequest
	if err != nil {
		return false, err
	}
	if resp == nil { // 确保在 doRequest 失败时 resp 不为 nil 导致 panic
		return false, fmt.Errorf("resp is nil")
	}
	defer resp.Body.Close() // 确保响应体被关闭

	// 解析 resp 到 CozeChatResponse
	var cozeResponse CozeChatResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, fmt.Errorf("read response body failed: %w", err)
	}
	err = json.Unmarshal(responseBody, &cozeResponse)
	if err != nil {
		return false, fmt.Errorf("unmarshal response body failed: %w", err)
	}
	if cozeResponse.Data.Status == "completed" {
		// 在上下文设置 usage
		c.Set("coze_token_count", cozeResponse.Data.Usage.TokenCount)
		c.Set("coze_output_count", cozeResponse.Data.Usage.OutputCount)
		c.Set("coze_input_count", cozeResponse.Data.Usage.InputCount)
		return true, nil
	} else if cozeResponse.Data.Status == "failed" || cozeResponse.Data.Status == "canceled" || cozeResponse.Data.Status == "requires_action" {
		return false, fmt.Errorf("chat status: %s", cozeResponse.Data.Status)
	} else {
		return false, nil
	}
}

func getChatDetail(ctx context.Context, a *Adaptor, c *gin.Context, info *relaycommon.RelayInfo) (*http.Response, error) {
	requestURL := fmt.Sprintf("%s/v3/chat/message/list", info.ChannelBaseUrl)

	requestURL = requestURL + "?conversation_id=" + c.GetString("coze_conversation_id") + "&chat_id=" + c.GetString("coze_chat_id")
	req, err := http.NewRequestWithContext(ctx, "GET", requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("new request failed: %w", err)
	}
	err = a.SetupRequestHeader(c, &req.Header, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	resp, err := doRequest(req, info)
	if err != nil {
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	return resp, nil
}

func doRequest(req *http.Request, info *relaycommon.RelayInfo) (*http.Response, error) {
	client, err := service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil { // 增加对 client.Do(req) 返回错误的检查
		return nil, fmt.Errorf("client.Do failed: %w", err)
	}
	// _ = resp.Body.Close()
	return resp, nil
}
