package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relay/channel"
	"github.com/186526/new-api/relay/channel/claude"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/upstreamhealth"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"

	"github.com/186526/new-api/setting/model_setting"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	bedrockruntimeTypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/aws/smithy-go/auth/bearer"
)

// getAwsErrorStatusCode extracts HTTP status code from AWS SDK error
func getAwsErrorStatusCode(err error) int {
	// Check for HTTP response error which contains status code
	var httpErr interface{ HTTPStatusCode() int }
	if errors.As(err, &httpErr) {
		return httpErr.HTTPStatusCode()
	}
	// Default to 500 if we can't determine the status code
	return http.StatusInternalServerError
}

func newAwsInvokeContext(parent context.Context) (context.Context, context.CancelFunc) {
	if common.RelayTimeout <= 0 {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, time.Duration(common.RelayTimeout)*time.Second)
}

func newAwsInvokeError(requestContext context.Context, err error, operation string) *types.NewAPIError {
	options := make([]types.NewAPIErrorOptions, 0, 1)
	if requestContext.Err() != nil {
		options = append(options, types.ErrOptionWithSkipRetry())
	}
	return types.NewOpenAIError(
		errors.Wrap(err, operation),
		types.ErrorCodeAwsInvokeError,
		getAwsErrorStatusCode(err),
		options...,
	)
}

func newAwsClient(c *gin.Context, info *relaycommon.RelayInfo) (*bedrockruntime.Client, error) {
	httpClient, err := service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}

	awsSecret := strings.Split(info.ApiKey, "|")
	var client *bedrockruntime.Client
	switch len(awsSecret) {
	case 2:
		apiKey := awsSecret[0]
		region := awsSecret[1]
		client = bedrockruntime.New(bedrockruntime.Options{
			Region:                  region,
			BearerAuthTokenProvider: bearer.StaticTokenProvider{Token: bearer.Token{Value: apiKey}},
			HTTPClient:              httpClient,
		})
	case 3:
		ak := awsSecret[0]
		sk := awsSecret[1]
		region := awsSecret[2]
		client = bedrockruntime.New(bedrockruntime.Options{
			Region:      region,
			Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(ak, sk, "")),
			HTTPClient:  httpClient,
		})
	default:
		return nil, errors.New("invalid aws secret key")
	}

	return client, nil
}

func doAwsClientRequest(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor, requestBody io.Reader) (any, error) {
	awsCli, err := newAwsClient(c, info)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeChannelAwsClientError)
	}
	a.AwsClient = awsCli

	// 获取对应的AWS模型ID
	awsModelId := getAwsModelID(info.UpstreamModelName)

	awsRegionPrefix := getAwsRegionPrefix(awsCli.Options().Region)
	canCrossRegion := awsModelCanCrossRegion(awsModelId, awsRegionPrefix)
	if canCrossRegion {
		awsModelId = awsModelCrossRegion(awsModelId, awsRegionPrefix)
	}

	// init empty request.header
	requestHeader := http.Header{}
	a.SetupRequestHeader(c, &requestHeader, info)
	headerOverride, err := channel.ResolveHeaderOverride(info, c)
	if err != nil {
		return nil, err
	}
	for key, value := range headerOverride {
		requestHeader.Set(key, value)
	}

	if isNovaModel(awsModelId) {
		var novaReq *NovaRequest
		err = common.DecodeJson(requestBody, &novaReq)
		if err != nil {
			return nil, types.NewError(errors.Wrap(err, "decode nova request fail"), types.ErrorCodeBadRequestBody)
		}

		// 使用InvokeModel API，但使用Nova格式的请求体
		awsReq := &bedrockruntime.InvokeModelInput{
			ModelId:     aws.String(awsModelId),
			Accept:      aws.String("application/json"),
			ContentType: aws.String("application/json"),
		}

		reqBody, err := common.Marshal(novaReq)
		if err != nil {
			return nil, types.NewError(errors.Wrap(err, "marshal nova request"), types.ErrorCodeBadResponseBody)
		}
		if refusal := service.GuardGatewayBudgetPayload(c, info, reqBody); refusal != nil {
			return nil, refusal
		}
		service.ObserveGatewayPayload(c, info, reqBody, true)
		awsReq.Body = reqBody
		a.AwsReq = awsReq
		return nil, nil
	} else {
		awsClaudeReq, err := formatRequest(requestBody, requestHeader)
		if err != nil {
			return nil, types.NewError(errors.Wrap(err, "format aws request fail"), types.ErrorCodeBadRequestBody)
		}

		if info.IsStream {
			awsReq := &bedrockruntime.InvokeModelWithResponseStreamInput{
				ModelId:     aws.String(awsModelId),
				Accept:      aws.String("application/json"),
				ContentType: aws.String("application/json"),
			}
			awsReq.Body, err = buildAwsRequestBody(c, info, awsClaudeReq)
			if err != nil {
				return nil, types.NewError(errors.Wrap(err, "marshal aws request fail"), types.ErrorCodeBadRequestBody)
			}
			if refusal := service.GuardGatewayBudgetPayload(c, info, awsReq.Body); refusal != nil {
				return nil, refusal
			}
			service.ObserveGatewayPayload(c, info, awsReq.Body, true)
			a.AwsReq = awsReq
			return nil, nil
		} else {
			awsReq := &bedrockruntime.InvokeModelInput{
				ModelId:     aws.String(awsModelId),
				Accept:      aws.String("application/json"),
				ContentType: aws.String("application/json"),
			}
			awsReq.Body, err = buildAwsRequestBody(c, info, awsClaudeReq)
			if err != nil {
				return nil, types.NewError(errors.Wrap(err, "marshal aws request fail"), types.ErrorCodeBadRequestBody)
			}
			if refusal := service.GuardGatewayBudgetPayload(c, info, awsReq.Body); refusal != nil {
				return nil, refusal
			}
			service.ObserveGatewayPayload(c, info, awsReq.Body, true)
			a.AwsReq = awsReq
			return nil, nil
		}
	}
}

// buildAwsRequestBody prepares the payload for AWS requests, applying passthrough rules when enabled.
func buildAwsRequestBody(c *gin.Context, info *relaycommon.RelayInfo, awsClaudeReq any) ([]byte, error) {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, errors.Wrap(err, "get request body for pass-through fail")
		}
		body, err := storage.Bytes()
		if err != nil {
			return nil, errors.Wrap(err, "get request body bytes fail")
		}
		// Nested values keep the client's bytes and key order.
		var data map[string]json.RawMessage
		if err := common.Unmarshal(body, &data); err != nil {
			return nil, errors.Wrap(err, "pass-through unmarshal request body fail")
		}
		delete(data, "model")
		delete(data, "stream")
		return common.Marshal(data)
	}
	return common.Marshal(awsClaudeReq)
}

func getAwsRegionPrefix(awsRegionId string) string {
	parts := strings.Split(awsRegionId, "-")
	regionPrefix := ""
	if len(parts) > 0 {
		regionPrefix = parts[0]
	}
	return regionPrefix
}

func awsModelCanCrossRegion(awsModelId, awsRegionPrefix string) bool {
	regionSet, exists := awsModelCanCrossRegionMap[awsModelId]
	return exists && regionSet[awsRegionPrefix]
}

func awsModelCrossRegion(awsModelId, awsRegionPrefix string) string {
	modelPrefix, find := awsRegionCrossModelPrefixMap[awsRegionPrefix]
	if !find {
		return awsModelId
	}
	return modelPrefix + "." + awsModelId
}

func getAwsModelID(requestModel string) string {
	if awsModelIDName, ok := awsModelIDMap[requestModel]; ok {
		return awsModelIDName
	}
	return requestModel
}

func awsHandler(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor) (*types.NewAPIError, *dto.Usage) {

	requestContext := c.Request.Context()
	ctx, cancel := newAwsInvokeContext(requestContext)
	defer cancel()

	input := a.AwsReq.(*bedrockruntime.InvokeModelInput)
	awsResp, err := a.AwsClient.InvokeModel(ctx, input)
	if err != nil {
		return newAwsInvokeError(requestContext, err, "InvokeModel"), nil
	}
	info.AutoReasoning.ObserveOutboundJSON(input.Body)
	info.ImageCompression.ObserveOutboundJSON(input.Body, types.RelayFormatClaude)

	claudeInfo := &claude.ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}

	// 复制上游 Content-Type 到客户端响应头
	if awsResp.ContentType != nil && *awsResp.ContentType != "" {
		c.Writer.Header().Set("Content-Type", *awsResp.ContentType)
	}

	service.ObserveGatewayFrame(c, awsResp.Body)
	upstreamhealth.ObservePayload(c, awsResp.Body)
	handlerErr := claude.HandleClaudeResponseData(c, info, claudeInfo, nil, awsResp.Body)
	if handlerErr != nil {
		return handlerErr, nil
	}
	return nil, claudeInfo.Usage
}

func awsStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor) (*types.NewAPIError, *dto.Usage) {
	requestContext := c.Request.Context()
	ctx, cancel := newAwsInvokeContext(requestContext)
	defer cancel()

	input := a.AwsReq.(*bedrockruntime.InvokeModelWithResponseStreamInput)
	awsResp, err := a.AwsClient.InvokeModelWithResponseStream(ctx, input)
	if err != nil {
		return newAwsInvokeError(requestContext, err, "InvokeModelWithResponseStream"), nil
	}
	info.AutoReasoning.ObserveOutboundJSON(input.Body)
	info.ImageCompression.ObserveOutboundJSON(input.Body, types.RelayFormatClaude)
	// This lane reads the invocation stream itself instead of handing it to
	// helper.StreamScannerHandler, so no caller creates the status the events
	// are recorded in. HandleStreamResponseData needs it to tell a failure the
	// client already read the answer past from one that cut the answer short.
	if info.StreamStatus == nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
	}
	// The stream is read here rather than by the scanner helpers, so this
	// function is also the only place that can say how it ended. Without the
	// end reason the status is never a normal end, and a healthy stream would
	// reach the consume log and the request policy as a failure.
	//
	// Bedrock Claude events always end with the typed message_stop, so a stream
	// that saw none was cut short. The end reason alone cannot say that: a
	// closed stream and a truncated one both record eof. The requirement is the
	// strict one because this lane also writes the chat [DONE] marker for an
	// OpenAI client: seeing only that marker says nothing about message_stop,
	// which is the event the Claude protocol and the Bedrock stream end on.
	info.StreamStatus.RequireProtocolTerminal()
	// Publish the status before the first frame so the write helpers can record
	// a failed downstream write and a flushed terminal on it.
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	// A return from inside the loop is a stop this handler decided on: the
	// error it carries is the result, so the handling failure is recorded where
	// the decision is made, not here. This only keeps a path that returns
	// without either from looking like a stream the upstream finished.
	observeOutput := upstreamhealth.StreamObserver(c)
	stream := awsResp.GetStream()
	defer stream.Close()
	defer func() {
		if info.StreamStatus.EndReason() == relaycommon.StreamEndReasonNone {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, nil)
		}
	}()

	claudeInfo := &claude.ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}

	events := stream.Events()
streamLoop:
	for {
		select {
		case <-ctx.Done():
			break streamLoop
		case event, ok := <-events:
			if !ok {
				break streamLoop
			}
			if ctx.Err() != nil {
				break streamLoop
			}

			switch v := event.(type) {
			case *bedrockruntimeTypes.ResponseStreamMemberChunk:
				info.SetFirstResponseTime()
				// Observe the frame the same way helper.StreamScannerHandler
				// does for the lanes it reads, so a lane that reads its own
				// stream still records the bytes it received, the last event
				// and the terminal and usage the upstream reported.
				info.StreamStatus.ObserveReceivedBytes(int64(len(v.Value.Bytes)))
				service.ObserveGatewayFrame(c, v.Value.Bytes)
				if observeOutput != nil {
					observeOutput(string(v.Value.Bytes))
				}
				info.StreamStatus.ObserveFrame(string(v.Value.Bytes))
				// An invocation stream answers no HTTP status of its own, so an
				// error event it carries is raised the way it always was.
				respErr := claude.HandleStreamResponseData(c, info, claudeInfo, string(v.Value.Bytes), nil)
				if respErr != nil {
					// An error after the client already read the frame that
					// ends the answer changes nothing it received. Both the
					// upstream's error event and a refusal the relay
					// translates are answered that way: the failure is
					// recorded, and the stream ends as the delivery it already
					// was, so the controller does not refund a delivered
					// answer. ClaudeStreamHandler decides the same shape in its
					// callback, where the DeliveredTerminal() check runs before
					// its refusal branch.
					if info.StreamStatus.DeliveredTerminal() {
						info.StreamStatus.MarkHandlingFailed()
						break streamLoop
					}
					// A translated refusal is the relay's own answer, not a
					// fault of this handler: the controller writes it as the
					// one error event after the events before it. Every other
					// error ends a stream this handler could not carry on.
					if !types.IsSkipRetryError(respErr) {
						info.StreamStatus.MarkHandlingFailed()
					}
					usage, failure := claude.FinishFailedStream(c, info, claudeInfo, respErr)
					return failure, usage
				}
			case *bedrockruntimeTypes.UnknownUnionMember:
				fmt.Println(common.LogText("unknown tag: %v", v.Tag))
				info.StreamStatus.MarkHandlingFailed()
				usage, failure := claude.FinishFailedStream(c, info, claudeInfo, types.NewError(errors.New("unknown response type"), types.ErrorCodeBadResponseBody))
				return failure, usage
			default:
				fmt.Println(common.LogText("union is nil or unknown type"))
				info.StreamStatus.MarkHandlingFailed()
				usage, failure := claude.FinishFailedStream(c, info, claudeInfo, types.NewError(errors.New("nil or unknown response type"), types.ErrorCodeBadResponseBody))
				return failure, usage
			}
		}
	}

	recordAwsStreamEnd(ctx, requestContext, stream, info.StreamStatus)
	if reason := info.StreamStatus.EndReason(); (reason == relaycommon.StreamEndReasonScannerErr || reason == relaycommon.StreamEndReasonTimeout) && !info.StreamStatus.DeliveredTerminal() {
		failure := newAwsInvokeError(requestContext, info.StreamStatus.EndError(), "InvokeModelWithResponseStream")
		usage, apiErr := claude.FinishFailedStream(c, info, claudeInfo, failure)
		return apiErr, usage
	}
	// HandleStreamFinalResponse decides a closing frame this handler could not
	// write: a client that left on a frame which only ends the answer settles at
	// the usage the upstream produced, while a frame that carried answer content
	// fails the request, because that content reached no one. The decision needs
	// the frame, which only the writer of it knows, so the error is returned
	// unchanged; repeating the client-left guard here would score every refused
	// frame as delivered and charge an answer the client never read.
	if finalErr := claude.HandleStreamFinalResponse(c, info, claudeInfo); finalErr != nil {
		return finalErr, nil
	}
	return nil, claudeInfo.Usage
}

// recordAwsStreamEnd records the reason the invocation stream ended, the way
// helper.StreamScannerHandler records it for the lanes it reads. A closed event
// channel is a complete upstream answer unless the stream reports a read
// failure; a canceled context is the client leaving, or the relay's own
// deadline expiring, which decides whether the request settles as cancelled or
// as a timeout.
func recordAwsStreamEnd(ctx context.Context, requestContext context.Context, stream *bedrockruntime.InvokeModelWithResponseStreamEventStream, status *relaycommon.StreamStatus) {
	if requestContext.Err() != nil {
		status.SetEndReason(relaycommon.StreamEndReasonClientGone, requestContext.Err())
		status.SetCancelSource(relaycommon.StreamCancelSourceClientContext)
		return
	}
	if ctx.Err() != nil {
		status.SetEndReason(relaycommon.StreamEndReasonTimeout, ctx.Err())
		status.SetCancelSource(relaycommon.StreamCancelSourceServerTimeout)
		return
	}
	if streamErr := stream.Err(); streamErr != nil {
		status.MarkHandlingFailed()
		status.SetEndReason(relaycommon.StreamEndReasonScannerErr, streamErr)
		return
	}
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
}

// Nova模型处理函数
func handleNovaRequest(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor) (*types.NewAPIError, *dto.Usage) {

	requestContext := c.Request.Context()
	ctx, cancel := newAwsInvokeContext(requestContext)
	defer cancel()

	input := a.AwsReq.(*bedrockruntime.InvokeModelInput)
	awsResp, err := a.AwsClient.InvokeModel(ctx, input)
	if err != nil {
		return newAwsInvokeError(requestContext, err, "InvokeModel"), nil
	}
	info.AutoReasoning.ObserveOutboundJSON(input.Body)
	info.ImageCompression.ObserveOutboundJSON(input.Body, "")

	// 解析Nova响应
	var novaResp struct {
		Output struct {
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		} `json:"output"`
		Usage struct {
			InputTokens  int `json:"inputTokens"`
			OutputTokens int `json:"outputTokens"`
			TotalTokens  int `json:"totalTokens"`
		} `json:"usage"`
	}

	if err := json.Unmarshal(awsResp.Body, &novaResp); err != nil {
		return types.NewError(errors.Wrap(err, "unmarshal nova response"), types.ErrorCodeBadResponseBody), nil
	}

	// 构造OpenAI格式响应
	response := dto.OpenAITextResponse{
		Id:      helper.GetResponseID(c),
		Object:  "chat.completion",
		Created: common.GetTimestamp(),
		Model:   info.UpstreamModelName,
		Choices: []dto.OpenAITextResponseChoice{{
			Index: 0,
			Message: dto.Message{
				Role:    "assistant",
				Content: novaResp.Output.Message.Content[0].Text,
			},
			FinishReason: "stop",
		}},
		Usage: dto.Usage{
			PromptTokens:     novaResp.Usage.InputTokens,
			CompletionTokens: novaResp.Usage.OutputTokens,
			TotalTokens:      novaResp.Usage.TotalTokens,
		},
	}

	c.JSON(http.StatusOK, response)
	return nil, &response.Usage
}
