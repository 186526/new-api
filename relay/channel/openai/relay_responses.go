package openai

import (
	"fmt"
	"io"
	"net/http"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/upstreamobject"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := responsesResponse.GetOpenAIError(); dto.NamesAnUpstreamError(oaiError) {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	info.ObserveResponseModel(responsesResponse.Model)
	responseBody = rewriteSGLangResponsesCreatedAt(info, responseBody, "created_at", responsesResponse.CreatedAt)

	usage := writeResponsesJSON(c, info, resp, &responsesResponse, responseBody)
	AccumulateResponsesBilling(info, responsesResponse.Output, nil, responseBody)
	return usage, nil
}

func OaiResponsesBufferedStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	response, billing, apiErr := readBufferedResponsesStream(c, info, resp)
	if apiErr != nil {
		return nil, apiErr
	}
	body, err := common.Marshal(response)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	resp.Header.Set("Content-Type", "application/json")
	usage := writeResponsesJSON(c, info, resp, response, body)
	billing.Accumulate(info)
	return usage, nil
}

func writeResponsesJSON(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, responsesResponse *dto.OpenAIResponsesResponse, responseBody []byte) *dto.Usage {
	// A stored response is read back by GET or DELETE /v1/responses/{id}, so the
	// id this answer publishes names the channel that keeps the state. The
	// wrapper records the mapping for the same channel routing.
	if channelID := common.GetContextKeyInt(c, constant.ContextKeyChannelId); channelID > 0 {
		responseBody = upstreamobject.RewriteResponses(responseBody, channelID)
	}
	service.IOCopyBytesGracefully(c, resp, responseBody)

	// compute usage
	usage := &dto.Usage{}
	service.ApplyResponsesUsage(usage, responsesResponse.Usage)

	return usage
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	accumulator := service.NewResponsesUsageAccumulator(info)
	identity := storedStreamIdentity(c, info)

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
			sr.Error(err)
			return
		}
		if streamResponse.Response != nil {
			data = string(rewriteSGLangResponsesCreatedAt(info, []byte(data), "response.created_at", streamResponse.Response.CreatedAt))
		}
		accumulator.Observe(&streamResponse, common.StringToByteSlice(data))
		data = identity.rewrite(data, streamResponse)
		if err := helper.ResponseChunkData(c, streamResponse, data); err != nil {
			sr.Stop(err)
			return
		}
		if streamResponse.IsTerminal() || streamResponse.IsFailure() {
			sr.Done()
		}
	}, helper.WithProtocolTerminalRequired())

	// A stream that stops before its terminal frame reached the client was cut
	// short: the client holds a body that ends mid-answer and would otherwise be
	// settled as a delivered answer with no word of what happened. The lane
	// closes it the way the Gemini Responses lane does, with response.failed
	// written into the still-open stream, and settles what the upstream produced.
	// A result the upstream did announce — completed, failed, incomplete or
	// cancelled — is what the stream has, and a client that left reads no frame.
	usage := accumulator.Finish()
	status := info.StreamStatus
	if status != nil && responsesStreamTruncated(c, status) {
		if failure := service.EmptyStreamRefusal(c, info); failure != nil {
			return nil, failure
		}
		writeResponsesTruncationFrame(c, status, identity.id)
	}
	return usage, nil
}

// responsesTruncatedStreamMessage names a Responses stream that stopped before
// its terminal event reached the client.
const responsesTruncatedStreamMessage = "responses stream ended without its terminal event"

// writeResponsesTruncationFrame tells the client the answer stopped early. The
// frame is the protocol's own failure terminal; the status keeps the failure
// the lane closed the stream with, whether or not the frame can still be
// delivered, the way the controller records a failure it writes into an open
// stream.
func writeResponsesTruncationFrame(c *gin.Context, status *relaycommon.StreamStatus, id string) {
	status.MarkFailed(string(types.ErrorCodeBadResponseBody), "server_error", http.StatusInternalServerError)
	payload, err := common.Marshal(gin.H{
		"type": "response.failed",
		"response": gin.H{
			"status": "failed",
			"error": gin.H{
				"type":    "server_error",
				"code":    string(types.ErrorCodeBadResponseBody),
				"message": responsesTruncatedStreamMessage,
			},
		},
	})
	if err != nil {
		logger.LogError(c, common.LogText("failed to marshal the truncation frame: %s", err.Error()))
		return
	}
	if id != "" {
		if updated, err := sjson.SetBytes(payload, "response.id", id); err == nil {
			payload = updated
		}
	}
	if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.failed"}, string(payload)); err != nil {
		logger.LogError(c, common.LogText("error writing the truncation frame: %s", err.Error()))
	}
}

// responsesStreamTruncated reports whether the stream stopped with neither a
// result the upstream announced nor the frame ending the answer at the client.
// The outcome covers the frames the upstream itself ends on, an error frame
// included; the flush covers the frame that carried the answer, which a failed
// write leaves unrecorded. A client that left reads nothing, and a stream whose
// writes are already failing has no way to carry another frame, so neither is
// closed with one.
func responsesStreamTruncated(c *gin.Context, status *relaycommon.StreamStatus) bool {
	// The client's context is the one fact that says it left: the scanner
	// records client_gone from that same context being done, so the end reason
	// adds nothing here.
	if c.Request.Context().Err() != nil {
		return false
	}
	if status.Observation().CancelSource == relaycommon.StreamCancelSourceWriteError {
		return false
	}
	switch relaycommon.ResponseOutcome(status.ResponseOutcome()) {
	case relaycommon.ResponseOutcomeFailed, relaycommon.ResponseOutcomeIncomplete, relaycommon.ResponseOutcomeCancelled:
		// The upstream announced how the answer ended, so the client was told.
		return false
	}
	return !status.Observation().DownstreamTerminalFlushed
}

func rewriteSGLangResponsesCreatedAt(info *relaycommon.RelayInfo, payload []byte, path string, createdAt dto.IntValue) []byte {
	if info.GetChannelType() != constant.ChannelTypeSGLang {
		return payload
	}
	if !gjson.GetBytes(payload, path).Exists() {
		return payload
	}
	patched, err := sjson.SetBytes(payload, path, int(createdAt))
	if err != nil {
		return payload
	}
	return patched
}
