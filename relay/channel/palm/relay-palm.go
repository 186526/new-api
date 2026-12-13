package palm

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// https://developers.generativeai.google/api/rest/generativelanguage/models/generateMessage#request-body
// https://developers.generativeai.google/api/rest/generativelanguage/models/generateMessage#response-body

func responsePaLM2OpenAI(response *PaLMChatResponse) *dto.OpenAITextResponse {
	fullTextResponse := dto.OpenAITextResponse{
		Choices: make([]dto.OpenAITextResponseChoice, 0, len(response.Candidates)),
	}
	for i, candidate := range response.Candidates {
		choice := dto.OpenAITextResponseChoice{
			Index: i,
			Message: dto.Message{
				Role:    "assistant",
				Content: candidate.Content,
			},
			FinishReason: "stop",
		}
		fullTextResponse.Choices = append(fullTextResponse.Choices, choice)
	}
	return &fullTextResponse
}

func streamResponsePaLM2OpenAI(palmResponse *PaLMChatResponse) *dto.ChatCompletionsStreamResponse {
	var choice dto.ChatCompletionsStreamResponseChoice
	if len(palmResponse.Candidates) > 0 {
		choice.Delta.SetContentString(palmResponse.Candidates[0].Content)
	}
	choice.FinishReason = &constant.FinishReasonStop
	var response dto.ChatCompletionsStreamResponse
	response.Object = "chat.completion.chunk"
	response.Model = "palm2"
	response.Choices = []dto.ChatCompletionsStreamResponseChoice{choice}
	return &response
}

// palmStreamFrame is one answer frame the reader hands the writer: the encoded
// chunk plus the text that chunk carries. The text travels with the frame so
// that the goroutine that consumes frames owns the running total; a variable
// the reader wrote and the handler read would be a data race on every return
// path the reader cannot see, such as the client leaving.
type palmStreamFrame struct {
	payload string
	text    string
}

func palmStreamHandler(c *gin.Context, resp *http.Response) (*types.NewAPIError, string) {
	responseId := helper.GetResponseID(c)
	createdTime := common.GetTimestamp()
	dataChan := make(chan palmStreamFrame)
	stopChan := make(chan bool, 1)
	// done tells the reader below that nothing reads its channel any more, so a
	// stream the client stopped taking releases it instead of leaving the
	// goroutine blocked on a send.
	done := make(chan struct{})
	go func() {
		responseBody, err := io.ReadAll(resp.Body)
		if err != nil {
			common.SysLog(common.LogText("error reading stream response: %s", err.Error()))
			stopChan <- true
			return
		}
		service.CloseResponseBodyGracefully(resp)
		var palmResponse PaLMChatResponse
		err = json.Unmarshal(responseBody, &palmResponse)
		if err != nil {
			common.SysLog(common.LogText("error unmarshalling stream response: %s", err.Error()))
			stopChan <- true
			return
		}
		fullTextResponse := streamResponsePaLM2OpenAI(&palmResponse)
		fullTextResponse.Id = responseId
		fullTextResponse.Created = createdTime
		var text string
		if len(palmResponse.Candidates) > 0 {
			text = palmResponse.Candidates[0].Content
		}
		jsonResponse, err := json.Marshal(fullTextResponse)
		if err != nil {
			common.SysLog(common.LogText("error marshalling stream response: %s", err.Error()))
			stopChan <- true
			return
		}
		select {
		case dataChan <- palmStreamFrame{payload: string(jsonResponse), text: text}:
		case <-done:
		}
		stopChan <- true
	}()
	helper.SetEventStreamHeaders(c)
	var writeErr *types.NewAPIError
	var responseText string
	c.Stream(func(w io.Writer) bool {
		select {
		case frame := <-dataChan:
			responseText += frame.text
			if err := writeStreamFrame(c, frame.payload); err != nil {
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
	close(done)
	service.CloseResponseBodyGracefully(resp)
	return writeErr, responseText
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

func palmHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	service.CloseResponseBodyGracefully(resp)
	var palmResponse PaLMChatResponse
	err = json.Unmarshal(responseBody, &palmResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if palmResponse.Error.Code != 0 || len(palmResponse.Candidates) == 0 {
		return nil, types.WithOpenAIError(types.OpenAIError{
			Message: palmResponse.Error.Message,
			Type:    palmResponse.Error.Status,
			Param:   "",
			Code:    palmResponse.Error.Code,
		}, resp.StatusCode)
	}
	fullTextResponse := responsePaLM2OpenAI(&palmResponse)
	usage := service.ResponseText2Usage(c, palmResponse.Candidates[0].Content, info.UpstreamModelName, info.GetEstimatePromptTokens())
	fullTextResponse.Usage = *usage
	jsonResponse, err := common.Marshal(fullTextResponse)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	service.IOCopyBytesGracefully(c, resp, jsonResponse)
	return usage, nil
}
