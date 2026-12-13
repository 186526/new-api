package xunfei

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// https://console.xfyun.cn/services/cbm
// https://www.xfyun.cn/doc/spark/Web.html

// xunfeiTopK narrows the client's top_k to the range the Spark Web API
// documents for parameter.chat.top_k. An absent top_k and a top_k of 0 both
// leave the field unsent, because 0 means "off" on the OpenAI and Anthropic
// side and the field is an int with omitempty: only 0 falls out of the body.
// A negative value is a request for the narrowest sampling and is clamped to
// the low edge.
func xunfeiTopK(topK *int) int {
	if topK == nil || *topK == 0 {
		return 0
	}
	return min(max(*topK, xunfeiTopKMin), xunfeiTopKMax)
}

func requestOpenAI2Xunfei(request dto.GeneralOpenAIRequest, xunfeiAppId string, domain string) *XunfeiChatRequest {
	messages := make([]XunfeiMessage, 0, len(request.Messages))
	shouldCovertSystemMessage := !strings.HasSuffix(request.Model, "3.5")
	for _, message := range request.Messages {
		if message.Role == "system" && shouldCovertSystemMessage {
			messages = append(messages, XunfeiMessage{
				Role:    "user",
				Content: message.StringContent(),
			})
			messages = append(messages, XunfeiMessage{
				Role:    "assistant",
				Content: "Okay",
			})
		} else {
			messages = append(messages, XunfeiMessage{
				Role:    message.Role,
				Content: message.StringContent(),
			})
		}
	}
	xunfeiRequest := XunfeiChatRequest{}
	xunfeiRequest.Header.AppId = xunfeiAppId
	xunfeiRequest.Parameter.Chat.Domain = domain
	xunfeiRequest.Parameter.Chat.Temperature = request.Temperature
	xunfeiRequest.Parameter.Chat.TopK = xunfeiTopK(request.TopK)
	xunfeiRequest.Parameter.Chat.MaxTokens = request.GetMaxTokens()
	xunfeiRequest.Payload.Message.Text = messages
	return &xunfeiRequest
}

func responseXunfei2OpenAI(response *XunfeiChatResponse) *dto.OpenAITextResponse {
	if len(response.Payload.Choices.Text) == 0 {
		response.Payload.Choices.Text = []XunfeiChatResponseTextItem{
			{
				Content: "",
			},
		}
	}
	choice := dto.OpenAITextResponseChoice{
		Index: 0,
		Message: dto.Message{
			Role:    "assistant",
			Content: response.Payload.Choices.Text[0].Content,
		},
		FinishReason: constant.FinishReasonStop,
	}
	fullTextResponse := dto.OpenAITextResponse{
		Object:  "chat.completion",
		Created: common.GetTimestamp(),
		Choices: []dto.OpenAITextResponseChoice{choice},
		Usage:   response.Payload.Usage.Text,
	}
	return &fullTextResponse
}

func streamResponseXunfei2OpenAI(xunfeiResponse *XunfeiChatResponse) *dto.ChatCompletionsStreamResponse {
	if len(xunfeiResponse.Payload.Choices.Text) == 0 {
		xunfeiResponse.Payload.Choices.Text = []XunfeiChatResponseTextItem{
			{
				Content: "",
			},
		}
	}
	var choice dto.ChatCompletionsStreamResponseChoice
	choice.Delta.SetContentString(xunfeiResponse.Payload.Choices.Text[0].Content)
	if xunfeiResponse.Payload.Choices.Status == 2 {
		choice.FinishReason = &constant.FinishReasonStop
	}
	response := dto.ChatCompletionsStreamResponse{
		Object:  "chat.completion.chunk",
		Created: common.GetTimestamp(),
		Model:   "SparkDesk",
		Choices: []dto.ChatCompletionsStreamResponseChoice{choice},
	}
	return &response
}

func buildXunfeiAuthUrl(hostUrl string, apiKey, apiSecret string) string {
	HmacWithShaToBase64 := func(algorithm, data, key string) string {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(data))
		encodeData := mac.Sum(nil)
		return base64.StdEncoding.EncodeToString(encodeData)
	}
	ul, err := url.Parse(hostUrl)
	if err != nil {
		fmt.Println(err)
	}
	date := time.Now().UTC().Format(time.RFC1123)
	signString := []string{"host: " + ul.Host, "date: " + date, "GET " + ul.Path + " HTTP/1.1"}
	sign := strings.Join(signString, "\n")
	sha := HmacWithShaToBase64("hmac-sha256", sign, apiSecret)
	authUrl := fmt.Sprintf("hmac username=\"%s\", algorithm=\"%s\", headers=\"%s\", signature=\"%s\"", apiKey,
		"hmac-sha256", "host date request-line", sha)
	authorization := base64.StdEncoding.EncodeToString([]byte(authUrl))
	v := url.Values{}
	v.Add("host", ul.Host)
	v.Add("date", date)
	v.Add("authorization", authorization)
	callUrl := hostUrl + "?" + v.Encode()
	return callUrl
}

func xunfeiStreamHandler(c *gin.Context, textRequest dto.GeneralOpenAIRequest, appId string, apiSecret string, apiKey string) (*dto.Usage, *types.NewAPIError) {
	domain, authUrl := getXunfeiAuthUrl(c, apiKey, apiSecret, textRequest.Model)
	dataChan, stopChan, done, err := xunfeiMakeRequest(textRequest, domain, authUrl, appId)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeDoRequestFailed)
	}
	defer close(done)
	helper.SetEventStreamHeaders(c)
	var usage dto.Usage
	var writeErr *types.NewAPIError
	c.Stream(func(w io.Writer) bool {
		select {
		case xunfeiResponse := <-dataChan:
			usage.PromptTokens += xunfeiResponse.Payload.Usage.Text.PromptTokens
			usage.CompletionTokens += xunfeiResponse.Payload.Usage.Text.CompletionTokens
			usage.TotalTokens += xunfeiResponse.Payload.Usage.Text.TotalTokens
			response := streamResponseXunfei2OpenAI(&xunfeiResponse)
			jsonResponse, err := json.Marshal(response)
			if err != nil {
				common.SysLog(common.LogText("error marshalling stream response: %s", err.Error()))
				return true
			}
			if err := writeStreamFrame(c, string(jsonResponse)); err != nil {
				writeErr = streamWriteError(c, err)
				return false
			}
			return true
		case <-stopChan:
			if err := writeStreamFrame(c, "[DONE]"); err != nil {
				writeErr = streamWriteError(c, err)
			}
			return false
		}
	})
	return &usage, writeErr
}

// writeStreamFrame writes one SSE data frame and flushes it. A frame the
// connection refused and a failed flush are both reported, so the caller can
// stop instead of writing into a dead connection.
func writeStreamFrame(c *gin.Context, payload string) error {
	if err := (common.CustomEvent{Data: "data: " + payload}).Render(c.Writer); err != nil {
		return err
	}
	return helper.FlushWriter(c)
}

// streamWriteError is the error a frame this adaptor could not deliver to the
// client is raised as. It carries the channel name, because this write is the
// only place the failure is seen, and it asks for no retry: the bytes the
// client already read cannot be unsent. A client that left is not a failed
// request: the loop still stops, nothing more is written, and the request
// settles the way a delivered answer does, as every other lane settles it.
func streamWriteError(c *gin.Context, err error) *types.NewAPIError {
	common.SysLog(common.LogText("%s stream write failed: %s", ChannelName, err.Error()))
	if c.Request != nil && c.Request.Context().Err() != nil {
		return nil
	}
	return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
}

// xunfeiOpenUpstream opens the upstream socket and hands back its frames. Tests
// replace it to feed a handler a fixed answer without a live socket.
var xunfeiOpenUpstream = xunfeiMakeRequest

func xunfeiHandler(c *gin.Context, textRequest dto.GeneralOpenAIRequest, appId string, apiSecret string, apiKey string) (*dto.Usage, *types.NewAPIError) {
	domain, authUrl := getXunfeiAuthUrl(c, apiKey, apiSecret, textRequest.Model)
	dataChan, stopChan, done, err := xunfeiOpenUpstream(textRequest, domain, authUrl, appId)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeDoRequestFailed)
	}
	defer close(done)
	var usage dto.Usage
	var content string
	var xunfeiResponse XunfeiChatResponse
	stop := false
	for !stop {
		select {
		case xunfeiResponse = <-dataChan:
			if len(xunfeiResponse.Payload.Choices.Text) == 0 {
				continue
			}
			content += xunfeiResponse.Payload.Choices.Text[0].Content
			usage.PromptTokens += xunfeiResponse.Payload.Usage.Text.PromptTokens
			usage.CompletionTokens += xunfeiResponse.Payload.Usage.Text.CompletionTokens
			usage.TotalTokens += xunfeiResponse.Payload.Usage.Text.TotalTokens
		case stop = <-stopChan:
		}
	}
	if len(xunfeiResponse.Payload.Choices.Text) == 0 {
		xunfeiResponse.Payload.Choices.Text = []XunfeiChatResponseTextItem{
			{
				Content: "",
			},
		}
	}
	xunfeiResponse.Payload.Choices.Text[0].Content = content

	response := responseXunfei2OpenAI(&xunfeiResponse)
	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	if _, err := c.Writer.Write(jsonResponse); err != nil {
		common.SysLog(common.LogText("%s response write failed: %s", ChannelName, err.Error()))
		return &usage, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	return &usage, nil
}

// xunfeiDialSocket opens the upstream socket. The handshake status is checked
// by the dialer itself: gorilla returns ErrBadHandshake for any answer other
// than 101 and closes the connection it opened, so a failed dial leaves nothing
// to release here. Tests replace it to hand back a socket they control.
var xunfeiDialSocket = func(authUrl string) (*websocket.Conn, error) {
	d := websocket.Dialer{
		HandshakeTimeout: 5 * time.Second,
	}
	conn, _, err := d.Dial(authUrl, nil)
	return conn, err
}

// xunfeiMakeRequest opens the upstream socket and returns its frames. Closing
// done closes that socket, which is the only thing that ends the reader's
// ReadMessage: the reader cannot watch done while it waits for a frame, so a
// caller that stops consuming (a client that left, a failed write) would
// otherwise leave both the read and the socket alive until the upstream closed
// it.
func xunfeiMakeRequest(textRequest dto.GeneralOpenAIRequest, domain, authUrl, appId string) (chan XunfeiChatResponse, chan bool, chan struct{}, error) {
	conn, err := xunfeiDialSocket(authUrl)
	if err != nil {
		return nil, nil, nil, err
	}

	data := requestOpenAI2Xunfei(textRequest, appId, domain)
	err = conn.WriteJSON(data)
	if err != nil {
		conn.Close()
		return nil, nil, nil, err
	}

	dataChan := make(chan XunfeiChatResponse)
	stopChan := make(chan bool, 1)
	done := make(chan struct{})
	go func() {
		<-done
		conn.Close()
	}()
	go func() {
		defer func() {
			conn.Close()
		}()
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				// A read that fails because done closed the socket is not an
				// upstream failure, so it is not logged as one.
				select {
				case <-done:
				default:
					common.SysLog(common.LogText("error reading stream response: %s", err.Error()))
				}
				break
			}
			var response XunfeiChatResponse
			err = json.Unmarshal(msg, &response)
			if err != nil {
				common.SysLog(common.LogText("error unmarshalling stream response: %s", err.Error()))
				break
			}
			select {
			case dataChan <- response:
			case <-done:
				return
			}
			if response.Payload.Choices.Status == 2 {
				if err != nil {
					common.SysLog(common.LogText("error closing websocket connection: %s", err.Error()))
				}
				break
			}
		}
		select {
		case stopChan <- true:
		case <-done:
		}
	}()

	return dataChan, stopChan, done, nil
}

func apiVersion2domain(apiVersion string) string {
	switch apiVersion {
	case "v1.1":
		return "lite"
	case "v2.1":
		return "generalv2"
	case "v3.1":
		return "generalv3"
	case "v3.5":
		return "generalv3.5"
	case "v4.0":
		return "4.0Ultra"
	}
	return "general" + apiVersion
}

func getXunfeiAuthUrl(c *gin.Context, apiKey string, apiSecret string, modelName string) (string, string) {
	apiVersion := getAPIVersion(c, modelName)
	domain := apiVersion2domain(apiVersion)
	authUrl := buildXunfeiAuthUrl(fmt.Sprintf("wss://spark-api.xf-yun.com/%s/chat", apiVersion), apiKey, apiSecret)
	return domain, authUrl
}

func getAPIVersion(c *gin.Context, modelName string) string {
	query := c.Request.URL.Query()
	apiVersion := query.Get("api-version")
	if apiVersion != "" {
		return apiVersion
	}
	parts := strings.Split(modelName, "-")
	if len(parts) == 2 {
		apiVersion = parts[1]
		return apiVersion

	}
	apiVersion = c.GetString("api_version")
	if apiVersion != "" {
		return apiVersion
	}
	apiVersion = "v1.1"
	common.SysLog(common.LogText("api_version not found, using default: %s", apiVersion))
	return apiVersion
}
