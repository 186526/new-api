package types

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

type OpenAIError struct {
	Message  string          `json:"message"`
	Type     string          `json:"type"`
	Param    string          `json:"param"`
	Code     any             `json:"code"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

type ClaudeError struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

type ErrorType string

const (
	ErrorTypeNewAPIError     ErrorType = "new_api_error"
	ErrorTypeOpenAIError     ErrorType = "openai_error"
	ErrorTypeClaudeError     ErrorType = "claude_error"
	ErrorTypeMidjourneyError ErrorType = "midjourney_error"
	ErrorTypeGeminiError     ErrorType = "gemini_error"
	ErrorTypeRerankError     ErrorType = "rerank_error"
	ErrorTypeUpstreamError   ErrorType = "upstream_error"
)

// Claude error types. Anthropic defines exactly these five, and a client of the
// Messages API reads error.type to decide whether to retry and how to explain
// the failure. new-api's own ErrorType values and its error codes are not among
// them, so a failure is classified here before it is written as a Claude error.
const (
	ClaudeErrorTypeInvalidRequest = "invalid_request_error"
	ClaudeErrorTypeNotFound       = "not_found_error"
	ClaudeErrorTypeRateLimit      = "rate_limit_error"
	ClaudeErrorTypeOverloaded     = "overloaded_error"
	ClaudeErrorTypeAPI            = "api_error"
)

type ErrorCode string

const (
	ErrorCodeInvalidRequest         ErrorCode = "invalid_request"
	ErrorCodeSensitiveWordsDetected ErrorCode = "sensitive_words_detected"
	ErrorCodeViolationFeeGrokCSAM   ErrorCode = "violation_fee.grok.csam"

	// new api error
	ErrorCodeCountTokenFailed   ErrorCode = "count_token_failed"
	ErrorCodeModelPriceError    ErrorCode = "model_price_error"
	ErrorCodeInvalidApiType     ErrorCode = "invalid_api_type"
	ErrorCodeJsonMarshalFailed  ErrorCode = "json_marshal_failed"
	ErrorCodeDoRequestFailed    ErrorCode = "do_request_failed"
	ErrorCodeGetChannelFailed   ErrorCode = "get_channel_failed"
	ErrorCodeGenRelayInfoFailed ErrorCode = "gen_relay_info_failed"

	// channel error
	ErrorCodeChannelNoAvailableKey        ErrorCode = "channel:no_available_key"
	ErrorCodeChannelParamOverrideInvalid  ErrorCode = "channel:param_override_invalid"
	ErrorCodeChannelHeaderOverrideInvalid ErrorCode = "channel:header_override_invalid"
	ErrorCodeChannelModelMappedError      ErrorCode = "channel:model_mapped_error"
	ErrorCodeChannelAwsClientError        ErrorCode = "channel:aws_client_error"
	ErrorCodeChannelInvalidKey            ErrorCode = "channel:invalid_key"
	ErrorCodeChannelResponseTimeExceeded  ErrorCode = "channel:response_time_exceeded"

	// client request error
	ErrorCodeReadRequestBodyFailed ErrorCode = "read_request_body_failed"
	ErrorCodeConvertRequestFailed  ErrorCode = "convert_request_failed"
	ErrorCodeAccessDenied          ErrorCode = "access_denied"

	// request error
	ErrorCodeBadRequestBody ErrorCode = "bad_request_body"

	// response error
	ErrorCodeReadResponseBodyFailed ErrorCode = "read_response_body_failed"
	ErrorCodeBadResponseStatusCode  ErrorCode = "bad_response_status_code"
	ErrorCodeBadResponse            ErrorCode = "bad_response"
	ErrorCodeBadResponseBody        ErrorCode = "bad_response_body"
	ErrorCodeEmptyResponse          ErrorCode = "empty_response"
	ErrorCodeAwsInvokeError         ErrorCode = "aws_invoke_error"
	ErrorCodeModelNotFound          ErrorCode = "model_not_found"
	ErrorCodePromptBlocked          ErrorCode = "prompt_blocked"

	// sql error
	ErrorCodeQueryDataError  ErrorCode = "query_data_error"
	ErrorCodeUpdateDataError ErrorCode = "update_data_error"

	// quota error
	ErrorCodeInsufficientUserQuota      ErrorCode = "insufficient_user_quota"
	ErrorCodePreConsumeTokenQuotaFailed ErrorCode = "pre_consume_token_quota_failed"
)

// errorCodeUnknown labels an upstream error object that named no code. It is
// bookkeeping for GetErrorCode and never reaches a client: the error body
// carries the code the upstream sent, or none. See describeEmptyError.
const errorCodeUnknown ErrorCode = "unknown_error"

// namesAnErrorType reports whether a message is only the name of one of the
// ErrorType values. A proxy that wraps an error frame it cannot read reports the
// enum name it wraps as, so such a message describes nothing to a client and is
// read the same way as an empty one.
func namesAnErrorType(message string) bool {
	switch ErrorType(strings.TrimSpace(message)) {
	case ErrorTypeNewAPIError, ErrorTypeOpenAIError, ErrorTypeClaudeError,
		ErrorTypeMidjourneyError, ErrorTypeGeminiError, ErrorTypeRerankError,
		ErrorTypeUpstreamError:
		return true
	}
	return false
}

type NewAPIError struct {
	Err            error
	RelayError     any
	skipRetry      bool
	recordErrorLog *bool
	errorType      ErrorType
	errorCode      ErrorCode
	StatusCode     int
	Metadata       json.RawMessage
}

// Unwrap enables errors.Is / errors.As to work with NewAPIError by exposing the underlying error.
func (e *NewAPIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *NewAPIError) GetErrorCode() ErrorCode {
	if e == nil {
		return ""
	}
	return e.errorCode
}

func (e *NewAPIError) GetErrorType() ErrorType {
	if e == nil {
		return ""
	}
	return e.errorType
}

func (e *NewAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		// fallback message when underlying error is missing
		return string(e.errorCode)
	}
	return e.Err.Error()
}

func (e *NewAPIError) ErrorWithStatusCode() string {
	if e == nil {
		return ""
	}
	msg := e.Error()
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

// MaskSensitiveError masks the upstream addresses of the channel that produced
// the error in the error text; see kitutil.MaskSensitiveInfo.
func (e *NewAPIError) MaskSensitiveError(upstreamURLs ...string) string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return string(e.errorCode)
	}
	errStr := e.Err.Error()
	if e.errorCode == ErrorCodeCountTokenFailed {
		return errStr
	}
	return kitutil.MaskSensitiveInfo(errStr, upstreamURLs...)
}

func (e *NewAPIError) MaskSensitiveErrorWithStatusCode(upstreamURLs ...string) string {
	if e == nil {
		return ""
	}
	msg := e.MaskSensitiveError(upstreamURLs...)
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

func (e *NewAPIError) SetMessage(message string) {
	e.Err = errors.New(message)
}

// describeEmptyError writes the message of a relay error that holds no message
// of its own: the upstream error object named none of the fields the relay
// reads, or the error was raised without text. The ErrorType constants name
// new-api's own error kinds and are never written here; the status code and
// the error code describe the failure to the client instead.
func (e *NewAPIError) describeEmptyError() string {
	message := "the request failed"
	if e.StatusCode >= http.StatusBadRequest && e.StatusCode <= 599 {
		if statusText := http.StatusText(e.StatusCode); statusText != "" {
			message = fmt.Sprintf("the request failed with status %d (%s)", e.StatusCode, statusText)
		} else {
			message = fmt.Sprintf("the request failed with status %d", e.StatusCode)
		}
	}
	if e.errorCode != "" && e.errorCode != errorCodeUnknown && e.errorCode != ErrorCodeBadResponseStatusCode {
		message = fmt.Sprintf("%s: %s", message, e.errorCode)
	}
	return message
}

// ToOpenAIError masks the upstream addresses in the message; pass those of the
// channel that produced the error, or none when no channel did.
func (e *NewAPIError) ToOpenAIError(upstreamURLs ...string) OpenAIError {
	var result OpenAIError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = openAIError
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = OpenAIError{
				Message: e.Error(),
				Type:    claudeError.Type,
				Param:   "",
				Code:    e.errorCode,
			}
		}
	default:
		result = OpenAIError{
			Message: e.Error(),
			Type:    string(e.errorType),
			Param:   "",
			Code:    e.errorCode,
		}
	}
	if e.errorCode != ErrorCodeCountTokenFailed {
		result.Message = kitutil.MaskSensitiveInfo(result.Message, upstreamURLs...)
	}
	if result.Message == "" {
		result.Message = e.describeEmptyError()
	}
	return result
}

// ToClaudeError masks the upstream addresses like ToOpenAIError, and writes
// error.type as one of the five types Anthropic defines for a failure new-api
// raised itself. See ClaudeErrorTypeOf.
func (e *NewAPIError) ToClaudeError(upstreamURLs ...string) ClaudeError {
	var result ClaudeError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = ClaudeError{
				Message: e.Error(),
				Type:    claudeErrorTypeOf(openAIError.Code, e.StatusCode),
			}
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = claudeError
		}
	default:
		// Every other type is new-api's own label for the failure, and none of
		// them is a type a Claude client reads: an empty errorType on an error
		// built by hand is classified too, so no code path publishes the unset
		// value or the internal name.
		result = ClaudeError{
			Message: e.Error(),
			Type:    ClaudeErrorTypeOf(e.StatusCode, e.errorCode),
		}
	}
	if e.errorCode != ErrorCodeCountTokenFailed {
		result.Message = kitutil.MaskSensitiveInfo(result.Message, upstreamURLs...)
	}
	if result.Message == "" {
		result.Message = e.describeEmptyError()
	}
	return result
}

// claudeErrorTypeOf names the Claude error type of an OpenAI error's code. The
// code is what a client of that format reads as the type, so a code the relay
// never received leaves the type empty rather than spelling out the unset
// value.
//
// The one code the relay writes itself is bad_response_status_code: it stands
// in for an object whose own code was missing, and it names nothing a client
// can act on. Such a failure is classified from its status instead, so a
// refusal of the request the client sent reads invalid_request_error and a
// failure of the gateway or the upstream reads api_error.
func claudeErrorTypeOf(code any, statusCode int) string {
	var value string
	switch typed := code.(type) {
	case string:
		value = typed
	case nil:
		return ""
	default:
		value = fmt.Sprintf("%v", typed)
	}
	if ErrorCode(value) == ErrorCodeBadResponseStatusCode {
		return ClaudeErrorTypeOf(statusCode, ErrorCodeBadResponseStatusCode)
	}
	return value
}

// ClaudeErrorTypeOf classifies a failure the relay raises itself as one of the
// five types Anthropic defines, writing the type its Messages API answers with.
// A client reads error.type to decide whether to retry and how to explain the
// failure, so new-api's own labels (new_api_error, the error codes) are never
// written there.
//
// The status the failure is answered with decides, and the code refines it
// where the status alone would be too coarse:
//
//   - a model the gateway does not serve, by status 404 or by the
//     model_not_found code, is not_found_error;
//   - status 429, or an exhausted balance, is rate_limit_error. Anthropic
//     answers a spend cap that way, and a client reads it as "wait or top up"
//     rather than as a request to rewrite;
//   - status 529, or a code ending in _overloaded, is overloaded_error;
//   - every other 4xx is invalid_request_error: the request the client sent is
//     what failed, and sending it again unchanged cannot help;
//   - everything else is api_error: the gateway or the upstream failed.
//
// An error whose status is unset is a failure the relay raised before it knew
// how to answer, which is api_error.
func ClaudeErrorTypeOf(statusCode int, code ErrorCode) string {
	switch {
	case statusCode == http.StatusNotFound || code == ErrorCodeModelNotFound:
		return ClaudeErrorTypeNotFound
	case statusCode == http.StatusTooManyRequests ||
		code == ErrorCodeInsufficientUserQuota || code == ErrorCodePreConsumeTokenQuotaFailed:
		return ClaudeErrorTypeRateLimit
	case statusCode == 529 || strings.HasSuffix(string(code), "_overloaded"):
		return ClaudeErrorTypeOverloaded
	case statusCode >= http.StatusBadRequest && statusCode <= 499:
		return ClaudeErrorTypeInvalidRequest
	default:
		return ClaudeErrorTypeAPI
	}
}

type NewAPIErrorOptions func(*NewAPIError)

func NewError(err error, errorCode ErrorCode, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	e := &NewAPIError{
		Err:        err,
		RelayError: nil,
		errorType:  ErrorTypeNewAPIError,
		StatusCode: http.StatusInternalServerError,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func NewOpenAIError(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		if newErr.RelayError == nil {
			openaiError := OpenAIError{
				Message: newErr.Error(),
				Type:    string(errorCode),
				Code:    errorCode,
			}
			newErr.RelayError = openaiError
		}
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	openaiError := OpenAIError{
		Message: err.Error(),
		Type:    string(errorCode),
		Code:    errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func InitOpenAIError(errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	openaiError := OpenAIError{
		Type: string(errorCode),
		Code: errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func NewErrorWithStatusCode(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	e := &NewAPIError{
		Err: err,
		RelayError: OpenAIError{
			Message: err.Error(),
			Type:    string(errorCode),
		},
		errorType:  ErrorTypeNewAPIError,
		StatusCode: statusCode,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}

	return e
}

// WithOpenAIError keeps the error object the upstream sent. An object that
// names no readable message is described by its status code, and one that names
// no code as well carries the local code of that description, because an empty
// frame leaves a calling proxy nothing to report but the internal type it wraps
// the frame as. A type is only what the upstream wrote: a made-up pair tells the
// client the upstream said something it never said. The object stored in
// RelayError is the one this function accepted, so ToOpenAIError and
// ToClaudeError publish exactly it.
//
// The message is settled before the metadata is read, and the metadata never
// becomes part of it: the metadata an OpenRouter reply carries beside its error
// is kept on the error and published to a TypeSafe caller as the document the
// upstream sent, while the sentence stays the one a client reads. Gluing it on
// would turn an internal type name into a readable sentence and hide it from
// the check above, and ToClaudeError publishes Error() as its message, so the
// metadata would reach the client through that format too.
func WithOpenAIError(openAIError OpenAIError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	code, ok := openAIError.Code.(string)
	if !ok {
		if openAIError.Code != nil {
			code = fmt.Sprintf("%v", openAIError.Code)
		} else {
			code = string(errorCodeUnknown)
		}
	}
	e := &NewAPIError{
		RelayError: openAIError,
		errorType:  ErrorTypeOpenAIError,
		StatusCode: statusCode,
		errorCode:  ErrorCode(code),
	}
	if openAIError.Message == "" || namesAnErrorType(openAIError.Message) {
		// The object describes no failure a client could read: it named no
		// message, or the only message it carries is the name of an internal
		// error type, which is what a proxy wraps such a frame as. The
		// description of the status code becomes its message. A code the
		// upstream wrote is kept and named in that description; only an object
		// that named none carries the local code of the description, because a
		// frame with no code reads `"code":null`.
		if openAIError.Code == nil || openAIError.Code == "" {
			openAIError.Code = ErrorCodeBadResponseStatusCode
			e.errorCode = ErrorCodeBadResponseStatusCode
		} else {
			e.errorCode = ErrorCode(fmt.Sprint(openAIError.Code))
		}
		openAIError.Message = e.describeEmptyError()
	} else if openAIError.Code == nil {
		// A sentence with no code beside it leaves the frame reading
		// `"code":null`, so the local code of the failure is written there. The
		// sentence the upstream wrote is kept as it is.
		if e.errorCode == errorCodeUnknown {
			e.errorCode = ErrorCodeBadResponseStatusCode
		}
		openAIError.Code = e.errorCode
	}
	if len(openAIError.Metadata) > 0 {
		e.Metadata = openAIError.Metadata
	}
	e.RelayError = openAIError
	e.Err = errors.New(openAIError.Message)
	for _, op := range ops {
		op(e)
	}
	return e
}

// WithClaudeError keeps the error object the upstream sent, under the same rule
// as WithOpenAIError: an object with no message is described by its status
// code, and a type the upstream did not write is left empty.
func WithClaudeError(claudeError ClaudeError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	if claudeError.Message == "" {
		claudeError.Message = (&NewAPIError{StatusCode: statusCode}).describeEmptyError()
	}
	e := &NewAPIError{
		RelayError: claudeError,
		errorType:  ErrorTypeClaudeError,
		StatusCode: statusCode,
		Err:        errors.New(claudeError.Message),
		errorCode:  ErrorCode(claudeError.Type),
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func IsChannelError(err *NewAPIError) bool {
	if err == nil {
		return false
	}
	return strings.HasPrefix(string(err.errorCode), "channel:")
}

func IsSkipRetryError(err *NewAPIError) bool {
	if err == nil {
		return false
	}

	return err.skipRetry
}

func ErrOptionWithSkipRetry() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.skipRetry = true
	}
}

func ErrOptionWithNoRecordErrorLog() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.recordErrorLog = kitutil.GetPointer(false)
	}
}

func ErrOptionWithStatusCode(statusCode int) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.StatusCode = statusCode
	}
}

func ErrOptionWithHideErrMsg(replaceStr string) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		if kitutil.Debug.Load() {
			fmt.Printf("ErrOptionWithHideErrMsg: %s, origin error: %s", replaceStr, e.Err)
		}
		e.Err = errors.New(replaceStr)
	}
}

func IsRecordErrorLog(e *NewAPIError) bool {
	if e == nil {
		return false
	}
	if e.recordErrorLog == nil {
		// default to true if not set
		return true
	}
	return *e.recordErrorLog
}
