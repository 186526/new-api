package aws

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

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
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/pkg/errors"

	"github.com/gin-gonic/gin"
)

const converseAwsApiType = dto.AwsApiTypeConverse

type Adaptor struct {
	AwsClient  *bedrockruntime.Client
	AwsModelId string
	AwsReq     any
	IsNova     bool
}

func (a *Adaptor) ConvertGeminiRequest(*gin.Context, *relaycommon.RelayInfo, *dto.GeminiChatRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1beta/models")
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	claudeAdaptor := claude.Adaptor{}
	if _, err := claudeAdaptor.ConvertClaudeRequest(c, info, request); err != nil {
		return nil, err
	}
	for i, message := range request.Messages {
		updated := false
		if !message.IsStringContent() {
			content, err := message.ParseContent()
			if err != nil {
				return nil, errors.Wrap(err, "failed to parse message content")
			}
			for i2, mediaMessage := range content {
				if mediaMessage.Source != nil {
					if mediaMessage.Source.Type == "url" {
						// 使用统一的文件服务获取图片数据
						source := types.NewURLFileSource(mediaMessage.Source.Url)
						base64Data, mimeType, err := service.GetBase64Data(c, source, "formatting image for Claude")
						if err != nil {
							return nil, fmt.Errorf("get file base64 from url failed: %s", err.Error())
						}
						mediaMessage.Source.MediaType = mimeType
						mediaMessage.Source.Data = base64Data
						mediaMessage.Source.Url = ""
						mediaMessage.Source.Type = "base64"
						content[i2] = mediaMessage
						updated = true
					}
				}
			}
			if updated {
				message.SetContent(content)
			}
		}
		if updated {
			request.Messages[i] = message
		}
	}
	if info.ChannelOtherSettings.AwsApiType == converseAwsApiType {
		converted, diagnostics, err := ConvertClaudeRequestToConverse(request)
		if err != nil {
			return nil, err
		}
		info.RecordConversionDiagnostics(c.Request.Context(), diagnostics)
		return converted, nil
	}
	return request, nil
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/audio")
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/images")
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info.ChannelOtherSettings.AwsApiType == dto.AwsApiTypeMantle {
		return mantleRequestURL(info)
	}
	// InvokeModel goes through the AWS SDK, which builds the endpoint from the
	// region in the key. Both key shapes work there: "<api-key>|<region>" with a
	// bearer token and "<ak>|<sk>|<region>" with SigV4.
	return "", nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	claude.CommonClaudeHeadersOperation(c, req, info)
	return nil
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	// 检查是否为Nova模型
	if isNovaModel(request.Model) {
		novaReq := convertToNovaRequest(request)
		a.IsNova = true
		return novaReq, nil
	}

	// 原有的Claude模型处理逻辑
	result, err := service.ConvertRequest(c, info, types.RelayFormatClaude, request)
	if err != nil {
		return nil, errors.Wrap(err, "failed to convert openai request to claude request")
	}
	claudeReq, ok := result.Value.(*dto.ClaudeRequest)
	if !ok {
		return nil, fmt.Errorf("expected Anthropic Messages request, got %T", result.Value)
	}
	info.UpstreamModelName = claudeReq.Model
	return claudeReq, err
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/rerank")
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/embeddings")
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	return nil, channel.UnsupportedEndpoint(ChannelName, "/v1/responses")
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	switch info.ChannelOtherSettings.AwsApiType {
	case converseAwsApiType:
		return doAwsConverseRequest(c, info, a, requestBody)
	case dto.AwsApiTypeMantle:
		req, err := a.newMantleRequest(c, info, requestBody)
		if err != nil {
			return nil, err
		}
		resp, err := channel.DoRequest(c, req, info)
		if err != nil {
			return nil, newAwsInvokeError(c.Request.Context(), err, "Mantle Messages")
		}
		return resp, nil
	case "", dto.AwsApiTypeInvokeModel:
		// Unconfigured channels retain the existing InvokeModel behavior.
	default:
		return nil, errors.New("invalid AWS API type")
	}
	return doAwsClientRequest(c, info, a, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	if info.ChannelOtherSettings.AwsApiType == converseAwsApiType {
		return handleAwsConverseResponse(c, info, a)
	}
	if info.ChannelOtherSettings.AwsApiType == dto.AwsApiTypeMantle {
		claudeAdaptor := claude.Adaptor{}
		usage, err = claudeAdaptor.DoResponse(c, resp, info)
	} else {
		if a.IsNova {
			err, usage = handleNovaRequest(c, info, a)
		} else {
			if info.IsStream {
				err, usage = awsStreamHandler(c, info, a)
			} else {
				err, usage = awsHandler(c, info, a)
			}
		}
	}
	return
}

func (a *Adaptor) GetModelList() (models []string) {
	for n := range awsModelIDMap {
		models = append(models, n)
	}

	return
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}

func doAwsConverseRequest(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor, requestBody io.Reader) (any, error) {
	awsCli, err := newAwsClient(c, info)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeChannelAwsClientError)
	}
	a.AwsClient = awsCli

	modelID := converseModelID(info.UpstreamModelName, awsCli.Options().Region)
	converted := &ConverseRequest{}
	if err := common.DecodeJson(requestBody, converted); err != nil {
		return nil, types.NewError(errors.Wrap(err, "decode Converse request"), types.ErrorCodeBadRequestBody)
	}
	logical, err := common.Marshal(converted)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed)
	}
	if refusal := service.GuardGatewayBudgetPayload(c, info, logical); refusal != nil {
		return nil, refusal
	}
	service.ObserveGatewayPayload(c, info, logical, true)

	if info.IsStream {
		input, err := BuildConverseStreamInput(converted, modelID)
		if err != nil {
			return nil, types.NewError(errors.Wrap(err, "build Converse stream input"), types.ErrorCodeConvertRequestFailed)
		}
		a.AwsReq = input
		return nil, nil
	}
	input, err := BuildConverseInput(converted, modelID)
	if err != nil {
		return nil, types.NewError(errors.Wrap(err, "build Converse input"), types.ErrorCodeConvertRequestFailed)
	}
	a.AwsReq = input
	return nil, nil
}

func converseModelID(requestModel, region string) string {
	modelID := getAwsModelID(requestModel)
	regionPrefix := getAwsRegionPrefix(region)
	if awsModelCanCrossRegion(modelID, regionPrefix) {
		return awsModelCrossRegion(modelID, regionPrefix)
	}
	return modelID
}

func handleAwsConverseResponse(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor) (any, *types.NewAPIError) {
	info.FinalRequestRelayFormat = types.RelayFormatClaude
	requestContext := c.Request.Context()
	ctx, cancel := newAwsInvokeContext(requestContext)
	defer cancel()

	if info.IsStream {
		return handleConverseStreamResponse(c, info, a, ctx)
	}
	input, ok := a.AwsReq.(*bedrockruntime.ConverseInput)
	if !ok {
		return nil, types.NewError(fmt.Errorf("unexpected Converse input %T", a.AwsReq), types.ErrorCodeInvalidRequest)
	}
	response, err := a.AwsClient.Converse(ctx, input)
	if err != nil {
		return nil, NewConverseErrorFromAWSError(err)
	}
	converted, err := ConvertConverseResponseToClaude(response, info.UpstreamModelName)
	if err != nil {
		return nil, types.NewError(errors.Wrap(err, "convert Converse response"), types.ErrorCodeBadResponseBody)
	}
	if response.Usage != nil {
		service.ObserveGatewayCacheRead(c, response.Usage.CacheReadInputTokens)
	}
	body, err := common.Marshal(converted)
	if err != nil {
		return nil, types.NewError(errors.Wrap(err, "marshal Converse response"), types.ErrorCodeJsonMarshalFailed)
	}
	upstreamhealth.ObservePayload(c, body)
	claudeInfo := newAwsClaudeResponseInfo(c, info)
	if handlerErr := claude.HandleClaudeResponseData(c, info, claudeInfo, nil, body); handlerErr != nil {
		return nil, handlerErr
	}
	info.ObserveResponseModel(converted.Model)
	return claudeInfo.Usage, nil
}

func handleConverseStreamResponse(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor, ctx context.Context) (any, *types.NewAPIError) {
	input, ok := a.AwsReq.(*bedrockruntime.ConverseStreamInput)
	if !ok {
		return nil, types.NewError(fmt.Errorf("unexpected Converse stream input %T", a.AwsReq), types.ErrorCodeInvalidRequest)
	}
	streamContext := c.Copy()
	streamContext.Writer = &converseStreamWriter{ResponseWriter: c.Writer}
	response, err := a.AwsClient.ConverseStream(ctx, input)
	if err != nil {
		return nil, NewConverseErrorFromAWSError(err)
	}
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireProtocolTerminal()
	common.SetContextKey(streamContext, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	info.FinalRequestRelayFormat = types.RelayFormatClaude
	claudeInfo := newAwsClaudeResponseInfo(streamContext, info)
	observeOutput := upstreamhealth.StreamObserver(c)
	firstFrame := true
	_, bridgeErr := bridgeConverseStream(response.GetStream(), claudeInfo.ResponseId, info.UpstreamModelName, func(count *int32) { service.ObserveGatewayCacheRead(c, count) }, func(event string, payload any) error {
		data, err := common.Marshal(payload)
		if err != nil {
			return err
		}
		if firstFrame {
			info.SetFirstResponseTime()
			firstFrame = false
		}
		if observeOutput != nil {
			observeOutput(string(data))
		}
		info.StreamStatus.ObserveFrame(string(data))
		handlerErr := claude.HandleStreamResponseData(streamContext, info, claudeInfo, string(data), nil)
		if handlerErr != nil {
			return handlerErr
		}
		return nil
	})
	if bridgeErr != nil {
		if requestContextErr := c.Request.Context().Err(); requestContextErr != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, requestContextErr)
			info.StreamStatus.SetCancelSource(relaycommon.StreamCancelSourceClientContext)
			return claudeInfo.Usage, nil
		}
		if ctx.Err() != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, ctx.Err())
			info.StreamStatus.SetCancelSource(relaycommon.StreamCancelSourceServerTimeout)
			return claude.FinishFailedStream(streamContext, info, claudeInfo, NewConverseErrorFromAWSError(ctx.Err()))
		}
		var apiErr *types.NewAPIError
		if errors.As(bridgeErr, &apiErr) {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, apiErr)
			return claude.FinishFailedStream(streamContext, info, claudeInfo, apiErr)
		}
		info.StreamStatus.MarkHandlingFailed()
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, bridgeErr)
		return claude.FinishFailedStream(streamContext, info, claudeInfo, NewConverseErrorFromAWSError(bridgeErr))
	}
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	if finalErr := claude.HandleStreamFinalResponse(streamContext, info, claudeInfo); finalErr != nil {
		return nil, finalErr
	}
	info.SetUpstreamReasoningContent(claudeInfo.ReasoningContent.String())
	return claudeInfo.Usage, nil
}

type converseStreamWriter struct {
	gin.ResponseWriter
}

func (w *converseStreamWriter) Flush() {
	w.ResponseWriter.Flush()
}

func newAwsClaudeResponseInfo(c *gin.Context, info *relaycommon.RelayInfo) *claude.ClaudeResponseInfo {
	return &claude.ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
}
