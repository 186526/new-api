package relay

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/systemone"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

// SystemOneHelper relays a TypeSafe decision request. The upstream answers with
// probabilities, labels or scores instead of chat text, and reports its own
// input/output token counts, so billing settles on those numbers.
//
// The request is checked against the schema the upstream publishes before it is
// forwarded, and an upstream refusal reaches the client with the status and the
// document the upstream wrote. A request the schema rejects answers 422 with the
// field locations, which is what a generated client reads to fix the call.
func SystemOneHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	info.InitChannelMeta(c)
	// The contract prefix is this gateway's own namespace; the upstream answers
	// only its own path, so the request is forwarded under that one.
	info.RequestURLPath = relaycommon.SystemOneUpstreamRequestPath(info.RequestURLPath)

	switch info.ChannelType {
	case constant.ChannelTypeOpenAI,
		constant.ChannelTypeNewAPI,
		constant.ChannelTypeAdvancedCustom:
	default:
		// Allow retry onto another channel that may support this endpoint.
		return types.NewError(
			errors.New("this channel does not serve /v1/systemone"),
			types.ErrorCodeInvalidRequest,
			types.ErrOptionWithStatusCode(http.StatusBadRequest),
			types.ErrOptionWithSkipRetry(),
		)
	}

	request, ok := info.Request.(*dto.SystemOneRequest)
	if !ok {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected *dto.SystemOneRequest, got %T", info.Request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	rawBody := request.RawBody
	longContext := HeadersEnabled(c.GetHeader(SystemOneLongContextHeader))
	imagesEnabled := HeadersEnabled(c.GetHeader(SystemOneImagesHeader))
	if problems := ValidateSystemOneBody(rawBody, longContext, imagesEnabled); len(problems) > 0 {
		return systemOneValidationRefusal(problems)
	}

	jsonData, err := buildSystemOneRequestBody(rawBody, info.OriginModelName, info.UpstreamModelName)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}

	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return newAPIErrorFromParamOverride(err)
		}
	}

	logger.LogDebug(c, "requestBody: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer closer.Close()

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	resp, err := adaptor.DoRequest(c, info, body)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")
	httpResp, ok := resp.(*http.Response)
	if !ok || httpResp == nil {
		return types.NewOpenAIError(errors.New("invalid http response"), types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return systemOneFailure(c, httpResp, statusCodeMappingStr)
	}

	responseBody, err := readSystemOneSuccessBody(httpResp)
	if err != nil {
		// The upstream accepted the work and answered; a body that stops
		// arriving because the client hung up is that client's cancellation,
		// which billing must charge rather than refund. The marker is set here
		// because the read happens after the request had already succeeded.
		// Only a canceled context counts, exactly as on the request side: a
		// deadline is not a disconnect.
		if errors.Is(c.Request.Context().Err(), context.Canceled) {
			info.ClientCanceledUpstream = true
		}
		return types.NewErrorWithStatusCode(err, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}

	usage := systemOneUsage(responseBody)
	responseBody = rewriteSystemOneResponse(responseBody, info.OriginModelName)

	if contentType := httpResp.Header.Get("Content-Type"); contentType != "" {
		c.Writer.Header().Set("Content-Type", contentType)
	} else {
		c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	c.Writer.WriteHeader(httpResp.StatusCode)
	if _, err := c.Writer.Write(responseBody); err != nil {
		// The upstream produced a decision and reported its usage, so the work
		// is charged even though the bytes did not reach a client that
		// disconnected. Settling here leaves the later refund path nothing to
		// undo: a settled session never refunds.
		//
		// The lost bytes are this client connection's failure, not the
		// channel's, and the status and the Content-Type were committed before
		// the write: the relay reports a nil result so the health sample stays
		// a success, no channel failure is recorded for a healthy upstream, and
		// no error frame is appended to the application/json body. The write
		// failure itself is logged here, which is the only place that sees it.
		// The rule that a non-streaming write failure is returned rather than
		// swallowed applies to the handlers that deliver before they settle;
		// this one settles first, so returning the error could only add the
		// side effects above, never change what was charged.
		logger.LogWarn(c.Request.Context(), "systemone: writing the decision failed: %v", err)
		service.PostTextConsumeQuota(c, info, usage, nil)
		return nil
	}

	service.PostTextConsumeQuota(c, info, usage, nil)
	return nil
}

func readSystemOneSuccessBody(response *http.Response) ([]byte, error) {
	payload, err := readSystemOneUpstreamBody(response)
	if err != nil {
		return nil, err
	}
	if trimmed := bytes.TrimSpace(payload); len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, errors.New("System One upstream response is not a JSON object")
	}
	return payload, nil
}

// errSystemOneResponseTooLarge is the answer to a body, encoded or decoded,
// that is over the 32 MiB ceiling of the contract.
var errSystemOneResponseTooLarge = errors.New("System One upstream response exceeds 32 MiB")

// cappedReader bounds what a decoder may pull from the upstream. The ceiling
// applies to the arriving body as well as to the answer it decodes to, because
// a stream can spend all of it on bytes that carry no answer — skippable
// frames, or a frame whose blocks decode to very little — and a decoder reads
// every one of them before it can report a body larger than the ceiling.
type cappedReader struct {
	reader    io.Reader
	remaining int64
}

func (r *cappedReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, errSystemOneResponseTooLarge
	}
	// The budget is one byte over the ceiling, so a body of exactly the ceiling
	// never spends it and still ends on the upstream's own EOF, while a larger
	// one runs out here. The read that spends the last byte can return it
	// together with io.EOF, so a zeroed budget is too large whatever error
	// carries that byte: the budget, not how the upstream signalled its end,
	// separates a body of the ceiling from a larger one.
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.reader.Read(p)
	r.remaining -= int64(n)
	if r.remaining <= 0 && (err == nil || err == io.EOF) {
		return n, errSystemOneResponseTooLarge
	}
	return n, err
}

func readSystemOneUpstreamBody(response *http.Response) ([]byte, error) {
	const maxResponseBytes = systemone.MaxRequestBodyBytes
	codings := systemone.ContentCodings(response.Header.Values("Content-Encoding"))
	if len(codings) > 1 {
		return nil, errors.New("unsupported System One upstream response encoding")
	}
	coding := ""
	if len(codings) == 1 {
		coding = systemone.CanonicalCoding(codings[0])
	}
	var body io.Reader = &cappedReader{reader: response.Body, remaining: maxResponseBytes + 1}
	switch coding {
	case "":
	case "identity":
	case "gzip":
		decoded, err := gzip.NewReader(body)
		if err != nil {
			return nil, err
		}
		defer decoded.Close()
		body = decoded
	case "zstd":
		// The upstream compresses large answers with zstd, the same coding its
		// clients use. The window is bounded by the response ceiling: a decoder
		// otherwise reserves whatever the frame declares, while no answer of at
		// most 32 MiB can gain from a wider window. Concurrency one decodes the
		// frame in the calling goroutine, so one response holds one decoder
		// goroutine instead of the reader plus two block decoders the default
		// starts, and the answer is small enough that the parallelism never paid
		// for them.
		decoded, err := zstd.NewReader(
			body,
			zstd.WithDecoderMaxWindow(systemone.MaxRequestBodyBytes),
			zstd.WithDecoderConcurrency(1),
		)
		if err != nil {
			return nil, err
		}
		defer decoded.Close()
		body = decoded
	default:
		return nil, errors.New("unsupported System One upstream response encoding")
	}
	payload, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(payload) > maxResponseBytes {
		return nil, errSystemOneResponseTooLarge
	}
	return payload, nil
}

// systemOneFailure answers a non-2xx upstream. A status the caller can act on
// keeps its own value and document; anything else leaves the retry loop to
// decide, so a transient upstream fault still retries.
func systemOneFailure(c *gin.Context, httpResp *http.Response, statusCodeMappingStr string) *types.NewAPIError {
	body, err := readSystemOneUpstreamBody(httpResp)
	if err != nil {
		body = nil
	}

	if apiError := systemOneUpstreamError(httpResp.StatusCode, body, httpResp.Header.Get("Retry-After")); apiError != nil {
		if retryAfter := httpResp.Header.Get("Retry-After"); retryAfter != "" {
			c.Writer.Header().Set("Retry-After", retryAfter)
		}
		// The channel answered; whether it is at fault is the disable check's
		// business. An upstream that rejects this body is not, so the retry loop
		// must not count it against the channel. The status is the one the
		// contract names, and the channel's status rewrite does not apply: a
		// client reads 400/415/422 exactly as it would from the upstream, and
		// a rewrite would report a request mistake under another name.
		return apiError
	}

	// The generic handler reads to EOF; expose only the bounded, decoded bytes.
	decoded := &http.Response{StatusCode: httpResp.StatusCode, Body: io.NopCloser(bytes.NewReader(body))}
	apiError := service.RelayErrorHandler(c.Request.Context(), decoded, false)
	service.ResetStatusCode(apiError, statusCodeMappingStr)
	return apiError
}

// systemOneValidationRefusal is the error a rejected body answers with. It is
// never sent to another channel, because every channel answers the same way, and
// the document it carries is the one the client reads: the array of rejected
// fields, written verbatim by the error writer.
func systemOneValidationRefusal(problems []systemone.ValidationError) *types.NewAPIError {
	document, err := common.Marshal(systemone.ValidationDocument(problems))
	if err != nil {
		return types.NewErrorWithStatusCode(
			errors.New(systemOneValidationSummary(problems)),
			types.ErrorCodeInvalidRequest,
			http.StatusUnprocessableEntity,
			types.ErrOptionWithSkipRetry(),
		)
	}
	apiError := types.NewErrorWithStatusCode(
		errors.New(systemOneValidationSummary(problems)),
		types.ErrorCodeInvalidRequest,
		http.StatusUnprocessableEntity,
		types.ErrOptionWithSkipRetry(),
	)
	apiError.Metadata = document
	return apiError
}

// systemOneValidationSummary is the one-line message the error log records for a
// rejected body. The client reads the array, so this is only for the log.
func systemOneValidationSummary(problems []systemone.ValidationError) string {
	if len(problems) == 0 {
		return "request rejected"
	}
	var fields []string
	for _, problem := range problems {
		fields = append(fields, systemOneFieldPath(problem.Loc))
	}
	return "request rejected: " + strings.Join(fields, ", ")
}

func systemOneFieldPath(loc []any) string {
	parts := make([]string, 0, len(loc))
	for _, item := range loc {
		parts = append(parts, fmt.Sprint(item))
	}
	return strings.Join(parts, ".")
}

// rewriteSystemOneResponse reports the model name the client asked for, drops
// the upstream account block, and leaves only the two usage counters the
// contract declares. Bodies that are not a JSON object pass through unchanged.
func rewriteSystemOneResponse(responseBody []byte, modelName string) []byte {
	var response map[string]any
	if err := common.Unmarshal(responseBody, &response); err != nil {
		return responseBody
	}
	if modelName != "" {
		response["model"] = modelName
	}
	delete(response, "opencode")
	if usage, ok := response["usage"].(map[string]any); ok {
		delete(usage, "opencode")
		// The Usage schema declares input_tokens and output_tokens and nothing
		// else; a strict client rejects the document when another key is there.
		for key := range usage {
			if key != "input_tokens" && key != "output_tokens" {
				delete(usage, key)
			}
		}
	}
	rewritten, err := common.Marshal(response)
	if err != nil {
		return responseBody
	}
	return rewritten
}

// buildSystemOneRequestBody returns RawBody unchanged unless the model was
// mapped, in which case only the "model" field is rewritten so unknown fields
// are preserved.
func buildSystemOneRequestBody(rawBody []byte, originModel, upstreamModel string) ([]byte, error) {
	if len(rawBody) == 0 {
		return nil, errors.New("empty systemone request body")
	}
	if upstreamModel == "" || upstreamModel == originModel {
		return rawBody, nil
	}
	var body map[string]any
	if err := common.Unmarshal(rawBody, &body); err != nil {
		return nil, err
	}
	body["model"] = upstreamModel
	return common.Marshal(body)
}

// systemOneUsage reads the token counts the upstream reports for a decision.
// It returns nil when the response carries no usage, which makes the settlement
// fall back to the prompt estimate.
func systemOneUsage(responseBody []byte) *dto.Usage {
	var response struct {
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := common.Unmarshal(responseBody, &response); err != nil {
		return nil
	}
	if response.Usage.InputTokens == 0 && response.Usage.OutputTokens == 0 {
		return nil
	}
	return &dto.Usage{
		PromptTokens:     response.Usage.InputTokens,
		CompletionTokens: response.Usage.OutputTokens,
		TotalTokens:      response.Usage.InputTokens + response.Usage.OutputTokens,
	}
}
