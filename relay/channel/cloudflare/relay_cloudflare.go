package cloudflare

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
)

// writeJSONResponse sends a handler's answer to the client. A write the
// connection refused means nothing reached the client, so the caller reports
// it instead of settling the request as a delivered answer.
func writeJSONResponse(c *gin.Context, status int, body []byte) *types.NewAPIError {
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(status)
	if _, err := c.Writer.Write(body); err != nil {
		logger.LogError(c, common.LogText("%s response write failed: %s", ChannelName, err.Error()))
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	return nil
}

func convertCf2CompletionsRequest(textRequest dto.GeneralOpenAIRequest) *CfRequest {
	p, _ := textRequest.Prompt.(string)
	return &CfRequest{
		Prompt:      p,
		MaxTokens:   textRequest.GetMaxTokens(),
		Stream:      lo.FromPtrOr(textRequest.Stream, false),
		Temperature: textRequest.Temperature,
	}
}

func cfStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*types.NewAPIError, *dto.Usage) {
	scanner := helper.NewStreamScanner(resp.Body)
	scanner.Split(bufio.ScanLines)

	helper.SetEventStreamHeaders(c)
	id := helper.GetResponseID(c)
	var responseText string
	isFirst := true

	for scanner.Scan() {
		data := scanner.Text()
		if len(data) < len("data: ") {
			continue
		}
		data = strings.TrimPrefix(data, "data: ")
		data = strings.TrimSuffix(data, "\r")

		if data == "[DONE]" {
			break
		}

		var response dto.ChatCompletionsStreamResponse
		err := json.Unmarshal([]byte(data), &response)
		if err != nil {
			logger.LogError(c, common.LogText("error_unmarshalling_stream_response: %s", err.Error()))
			continue
		}
		for _, choice := range response.Choices {
			choice.Delta.Role = "assistant"
			responseText += choice.Delta.GetContentString()
		}
		response.Id = id
		response.Model = info.UpstreamModelName
		err = helper.ObjectData(c, response)
		if isFirst {
			isFirst = false
			info.FirstResponseTime = time.Now()
		}
		if err != nil {
			logger.LogError(c, common.LogText("error_rendering_stream_response: %s", err.Error()))
		}
	}

	if err := scanner.Err(); err != nil {
		logger.LogError(c, common.LogText("error_scanning_stream_response: %s", err.Error()))
	}
	usage := service.ResponseText2Usage(c, responseText, info.UpstreamModelName, info.GetEstimatePromptTokens())
	if info.ShouldIncludeUsage {
		response := helper.GenerateFinalUsageResponse(id, info.StartTime.Unix(), info.UpstreamModelName, *usage)
		err := helper.ObjectData(c, response)
		if err != nil {
			logger.LogError(c, common.LogText("error_rendering_final_usage_response: %s", err.Error()))
		}
	}
	if err := helper.Done(c); err != nil {
		logger.LogError(c, common.LogText("error_writing_stream_done: %s", err.Error()))
		service.CloseResponseBodyGracefully(resp)
		if c.Request != nil && c.Request.Context().Err() != nil {
			// The client is gone, so nothing written could reach it and the
			// reservation settles at the usage the upstream produced. The
			// request context says it left; the end reason cannot, because
			// nothing recorded one for this lane's own scan.
			recordClientGoneStream(c, info)
			return nil, usage
		}
		return helper.WriteError(err), usage
	}

	service.CloseResponseBodyGracefully(resp)

	return nil, usage
}

func cfHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*types.NewAPIError, *dto.Usage) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	service.CloseResponseBodyGracefully(resp)
	var response dto.TextResponse
	err = json.Unmarshal(responseBody, &response)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	response.Model = info.UpstreamModelName
	var responseText string
	for _, choice := range response.Choices {
		responseText += choice.Message.StringContent()
	}
	usage := service.ResponseText2Usage(c, responseText, info.UpstreamModelName, info.GetEstimatePromptTokens())
	response.Usage = *usage
	response.Id = helper.GetResponseID(c)
	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	if writeErr := writeJSONResponse(c, resp.StatusCode, jsonResponse); writeErr != nil {
		return writeErr, nil
	}
	return nil, usage
}

// cfCompletionsHandler answers a legacy completions request from the native
// /ai/run/<model> envelope, which wraps the answer in result.response instead
// of the chat choices the other handlers read.
func cfCompletionsHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*types.NewAPIError, *dto.Usage) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	service.CloseResponseBodyGracefully(resp)

	var generation CfTextGenerationResponse
	if err := json.Unmarshal(responseBody, &generation); err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	if len(generation.Errors) > 0 {
		return types.NewError(fmt.Errorf("cloudflare run failed: %s", generation.Errors[0].Message), types.ErrorCodeBadResponseBody), nil
	}

	responseText := generation.Result.Response
	usage := service.ResponseText2Usage(c, responseText, info.UpstreamModelName, info.GetEstimatePromptTokens())
	finishReason := appconstant.FinishReasonStop
	completion := CfTextCompletionResponse{
		Id:      helper.GetResponseID(c),
		Object:  "text_completion",
		Created: common.GetTimestamp(),
		Model:   info.UpstreamModelName,
		Choices: []CfTextCompletionChoice{
			{Text: responseText, Index: 0, FinishReason: &finishReason},
		},
		Usage: usage,
	}
	jsonResponse, err := json.Marshal(completion)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	if writeErr := writeJSONResponse(c, resp.StatusCode, jsonResponse); writeErr != nil {
		return writeErr, nil
	}
	return nil, usage
}

// cfCompletionsStreamHandler forwards the run endpoint's event stream as the
// legacy completions stream the client asked for: every upstream frame carries
// the text added since the previous frame, and a stream the upstream finished
// is closed with the final usage frame followed by [DONE].
func cfCompletionsStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*types.NewAPIError, *dto.Usage) {
	id := helper.GetResponseID(c)
	created := common.GetTimestamp()
	var responseText string
	isFirst := true

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var chunk CfTextGenerationStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			logger.LogError(c, common.LogText("error_unmarshalling_stream_response: %s", err.Error()))
			sr.Error(err)
			return
		}
		responseText += chunk.Response
		if err := helper.ObjectData(c, CfTextCompletionResponse{
			Id:      id,
			Object:  "text_completion",
			Created: created,
			Model:   info.UpstreamModelName,
			Choices: []CfTextCompletionChoice{
				{Text: chunk.Response, Index: 0},
			},
		}); err != nil {
			logger.LogError(c, common.LogText("error_rendering_stream_response: %s", err.Error()))
			sr.Stop(err)
			return
		}
		if isFirst {
			isFirst = false
			info.FirstResponseTime = time.Now()
		}
	})

	usage := service.ResponseText2Usage(c, responseText, info.UpstreamModelName, info.GetEstimatePromptTokens())
	// Only a stream the upstream ended with [DONE] is a complete answer. A
	// timeout or an EOF that cut the answer short must not be reported as
	// finish_reason stop plus [DONE]: the client would take the partial text
	// for the whole answer.
	if info.StreamStatus != nil && info.StreamStatus.EndReason() == relaycommon.StreamEndReasonDone {
		finishReason := appconstant.FinishReasonStop
		if err := helper.ObjectData(c, CfTextCompletionResponse{
			Id:      id,
			Object:  "text_completion",
			Created: created,
			Model:   info.UpstreamModelName,
			Choices: []CfTextCompletionChoice{
				{Text: "", Index: 0, FinishReason: &finishReason},
			},
			Usage: usage,
		}); err != nil {
			logger.LogError(c, common.LogText("error_rendering_final_usage_response: %s", err.Error()))
		}
		// StreamScannerHandler published the status, so a refused [DONE] was
		// recorded by recordWriteFailure; the delivered answer stays a success.
		if err := helper.Done(c); err != nil {
			logger.LogError(c, common.LogText("error_writing_stream_done: %s", err.Error()))
		}
	}
	return nil, usage
}

func cfSTTHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*types.NewAPIError, *dto.Usage) {
	var cfResp CfAudioResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	service.CloseResponseBodyGracefully(resp)
	err = json.Unmarshal(responseBody, &cfResp)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}

	audioResp := &dto.AudioResponse{
		Text: cfResp.Result.Text,
	}

	jsonResponse, err := json.Marshal(audioResp)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	if writeErr := writeJSONResponse(c, resp.StatusCode, jsonResponse); writeErr != nil {
		return writeErr, nil
	}

	usage := service.ResponseText2Usage(c, cfResp.Result.Text, info.UpstreamModelName, info.GetEstimatePromptTokens())
	return nil, usage
}

// recordClientGoneStream records the departure of a client that refused the
// [DONE] of a stream this handler scanned itself. No status is published for
// such a lane while the stream runs, and a nil one is read as a clean end by
// the request policy and the health sample; building it here keeps the log,
// the policy and the sample reading the same departure instead.
func recordClientGoneStream(c *gin.Context, info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	if info.StreamStatus == nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
	}
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, c.Request.Context().Err())
	info.StreamStatus.SetCancelSource(relaycommon.StreamCancelSourceClientContext)
}
