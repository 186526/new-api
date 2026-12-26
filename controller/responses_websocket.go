package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

type responsesWSRequestContextKey struct{}

type responsesWSRequestState struct {
	requestID string
	handle    func(*gin.Context) *types.NewAPIError
	apiError  *types.NewAPIError
	terminal  *relay.ResponsesWSFrameMessage
}

// Each response.create runs the ordinary request middleware to completion,
// without routing another HTTP request or retaining a pooled Gin context. The
// request Hook and the request limit run per frame, so both read the model the
// frame finally asks for. The runner answers the client itself, so the Hook
// must not wrap the writer.
var responsesWSRequestEngine = sync.OnceValue(func() *gin.Engine {
	engine := gin.New()
	engine.ForwardedByClientIP = false
	_ = engine.SetTrustedProxies(nil)
	engine.POST("/v1/responses", func(c *gin.Context) {
		state := c.Request.Context().Value(responsesWSRequestContextKey{}).(*responsesWSRequestState)
		c.Set(common.RequestIdKey, state.requestID)
		middleware.MarkResponsesWSFrame(c)
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		c.Next()
	}, middleware.BodyStorageCleanup(), middleware.TokenAuth(), func(c *gin.Context) {
		c.Set("gateway_hook_skip_response_buffer", true)
		c.Next()
	}, middleware.GatewayHook(), middleware.ModelRequestRateLimit(), func(c *gin.Context) {
		state := c.Request.Context().Value(responsesWSRequestContextKey{}).(*responsesWSRequestState)
		state.apiError = state.handle(c)
		if state.apiError != nil {
			status := state.apiError.StatusCode
			if status < http.StatusBadRequest {
				status = http.StatusInternalServerError
			}
			c.Status(status)
		}
	})
	return engine
})

type responsesWSResponseWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *responsesWSResponseWriter) Header() http.Header {
	return w.header
}

func (w *responsesWSResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

// Unwrap answers the proxy ResponseWriter's wrapper: the relay writers and
// abort helpers reach the inner ResponseWriter, and so the frame writer.
func (w *responsesWSResponseWriter) Unwrap() http.ResponseWriter {
	return w
}

func (w *responsesWSResponseWriter) Write(data []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(data)
}

// NewResponsesWSCompletedFrame wraps the body a request Hook answered with in
// the response.completed event a response.create frame ends with, and answers
// the message that frame is written with.
func NewResponsesWSCompletedFrame(requestID string, body []byte) ([]byte, relay.ResponsesWSFrameMessage, error) {
	var answer map[string]any
	if err := common.Unmarshal(body, &answer); err != nil {
		return nil, relay.ResponsesWSFrameMessage{}, fmt.Errorf("request Hook answered with an unreadable Responses body: %w", err)
	}
	if object, _ := answer["object"].(string); object != "response" {
		return nil, relay.ResponsesWSFrameMessage{}, errors.New("request Hook answered with a body that is not a Responses object")
	}
	// The answer replaces the frame's terminal event, keyword arguments and a
	// sequence number included, because the request Hook's response has none.
	if _, ok := answer["id"].(string); !ok {
		answer["id"] = "resp_hook_" + requestID
	}
	terminal := relay.ResponsesWSFrameMessage{Kind: websocket.TextMessage, Body: body}
	frame, err := common.Marshal(map[string]any{"type": "response.completed", "response": answer})
	if err != nil {
		return nil, relay.ResponsesWSFrameMessage{}, err
	}
	return frame, terminal, nil
}

// Session accounting must be able to read a frame without marking it rewritten.
func makeFrameReplayable(request *http.Request) error {
	if request.GetBody != nil || request.Body == nil {
		return nil
	}
	maxMB := constant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	limit := int64(maxMB) << 20
	data, err := io.ReadAll(io.LimitReader(request.Body, limit+1))
	_ = request.Body.Close()
	if err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return common.ErrRequestBodyTooLarge
	}
	request.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
	request.ContentLength = int64(len(data))
	request.Body, err = request.GetBody()
	return err
}

func newResponsesWSRequestRunner(c *gin.Context) relay.ResponsesWSRequestRunner {
	// Capture credentials before channel selection or header overrides. Resolve
	// the peer once with the public router's trusted-proxy configuration.
	headers := c.Request.Header.Clone()
	for _, name := range []string{"Connection", "Upgrade", "Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Extensions", "Sec-WebSocket-Protocol", "Content-Length", "Content-Encoding"} {
		headers.Del(name)
	}
	remoteAddr := net.JoinHostPort(c.ClientIP(), "0")
	return func(request *http.Request, requestID string, handle func(*gin.Context) *types.NewAPIError) (relay.ResponsesWSFrameMessage, *types.NewAPIError) {
		state := &responsesWSRequestState{requestID: requestID, handle: handle}
		var synthetic *hookjs.SyntheticRespond
		state.handle = func(c *gin.Context) *types.NewAPIError {
			apiErr := handle(c)
			if answer, ok := c.Get(hookjs.ContextKeySyntheticRespond); ok {
				if respond, ok := answer.(hookjs.SyntheticRespond); ok {
					synthetic = &respond
				}
			}
			return apiErr
		}
		ctx := context.WithValue(request.Context(), responsesWSRequestContextKey{}, state)
		ctx = context.WithValue(ctx, common.RequestIdKey, requestID)
		request = request.Clone(ctx)
		if err := makeFrameReplayable(request); err != nil {
			return relay.ResponsesWSFrameMessage{}, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		request.Method = http.MethodPost
		request.URL.Path = "/v1/responses"
		request.URL.RawPath = ""
		request.Header = headers.Clone()
		request.Header.Set("Content-Type", "application/json")
		request.RemoteAddr = remoteAddr
		response := &responsesWSResponseWriter{header: make(http.Header)}
		responsesWSRequestEngine().ServeHTTP(response, request)
		if synthetic != nil {
			// The Hook answered this frame, so the body replaces whatever the
			// request handler wrote: a synthetic answer is a successful
			// completion.
			apiErr := respondResponsesWSFrame(state, *synthetic, requestID)
			if apiErr != nil {
				return relay.ResponsesWSFrameMessage{}, apiErr
			}
			return *state.terminal, nil
		}
		if state.apiError != nil {
			return relay.ResponsesWSFrameMessage{}, state.apiError
		}
		if response.status < http.StatusBadRequest {
			return relay.ResponsesWSFrameMessage{}, nil
		}
		var body struct {
			Error *types.OpenAIError `json:"error"`
		}
		if common.Unmarshal(response.body.Bytes(), &body) == nil && body.Error != nil {
			return relay.ResponsesWSFrameMessage{}, types.WithOpenAIError(*body.Error, response.status, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		// A rejection without an OpenAI error body keeps its HTTP status text.
		return relay.ResponsesWSFrameMessage{}, types.NewErrorWithStatusCode(errors.New(http.StatusText(response.status)), types.ErrorCodeInvalidRequest, response.status, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
}

// respondResponsesWSFrame answers one frame with the body a request Hook
// wrote. A Responses body is forwarded as the completed event the upstream
// would have sent; other protocols are not carried over a Responses socket, so
// the frame fails rather than sending a body the client cannot read.
func respondResponsesWSFrame(state *responsesWSRequestState, answer hookjs.SyntheticRespond, requestID string) *types.NewAPIError {
	if answer.Protocol != hookjs.SyntheticOpenAIResponses {
		return types.NewErrorWithStatusCode(errors.New("the request Hook answered in a protocol this websocket cannot carry"), types.ErrorCodeInvalidRequest, http.StatusBadGateway, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	_, terminal, err := NewResponsesWSCompletedFrame(requestID, answer.Body)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	state.terminal = &terminal
	return nil
}

func ResponsesWebSocket(c *gin.Context) {
	requestID := c.GetString(common.RequestIdKey)
	runner := newResponsesWSRequestRunner(c)
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	service.MarkDownstreamUpgraded(c)

	if apiError := relay.ResponsesWebSocketHelper(c, ws, runner); apiError != nil {
		logger.LogError(c, common.LogText("responses websocket relay error: %s", common.LocalLogPreview(apiError.Error())))
		apiError.SetMessage(common.MessageWithRequestId(apiError.Error(), requestID))
		helper.WssError(c, ws, apiError.ToOpenAIError(common.UpstreamAddresses(c)...))
	}
}
