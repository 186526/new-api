package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/redaction"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const responsesWSEventTypeResponseCreate = "response.create"

// ResponsesWSFrameMessage is the websocket message one response.create frame
// answers with. A terminal message carries the frame's terminal event; an empty
// Body leaves the relay's own event in place.
type ResponsesWSFrameMessage struct {
	Kind int
	Body []byte
}

// newResponsesWSCompletedFrame wraps the body a request Hook answered with in
// the response.completed event the upstream would have sent for this frame,
// and answers the terminal message the socket writes for it.
func newResponsesWSCompletedFrame(requestID string, body []byte) ([]byte, ResponsesWSFrameMessage, error) {
	var answer map[string]any
	if err := common.Unmarshal(body, &answer); err != nil {
		return nil, ResponsesWSFrameMessage{}, fmt.Errorf("request Hook answered with an unreadable Responses body: %w", err)
	}
	if object, _ := answer["object"].(string); object != "response" {
		return nil, ResponsesWSFrameMessage{}, errors.New("request Hook answered with a body that is not a Responses object")
	}
	// The answer replaces the frame's terminal event, keyword arguments and a
	// sequence number included, because the request Hook's response has none.
	if _, ok := answer["id"].(string); !ok {
		answer["id"] = "resp_hook_" + requestID
	}
	terminal := ResponsesWSFrameMessage{Kind: websocket.TextMessage, Body: body}
	frame, err := common.Marshal(map[string]any{"type": "response.completed", "response": answer})
	if err != nil {
		return nil, ResponsesWSFrameMessage{}, err
	}
	return frame, terminal, nil
}

// ResponsesWSRequestRunner executes the existing authentication and rate-limit
// middleware around one complete request, without a second HTTP connection.
type ResponsesWSRequestRunner func(*http.Request, string, func(*gin.Context) *types.NewAPIError) (ResponsesWSFrameMessage, *types.NewAPIError)

type responsesWSMessage struct {
	kind int
	body []byte
	err  error
}

// responsesWSControl is a client control event (response.cancel) whose
// envelope the read loop already parsed.
type responsesWSControl struct {
	body              []byte
	eventID, streamID string
}

// Only the request worker reads or changes billing state. Socket readers pass
// bounded messages to it; cancellation never performs an independent refund.
type responsesWSCallState struct {
	inbox    chan responsesWSMessage
	controls chan responsesWSControl
	done     chan struct{}
	terminal *responsesWSMessage
	// A nonzero closeCode ends the connection after this request.
	closeCode   int
	closeReason string
}

type responsesWSSession struct {
	ctx            context.Context
	cancel         context.CancelFunc
	client         *websocket.Conn
	runner         ResponsesWSRequestRunner
	request        *http.Request
	requestID      string
	nextEventIndex int
	workers        sync.WaitGroup
	closeOnce      sync.Once

	clientWriteMu sync.Mutex
	targetWriteMu sync.Mutex
	connectionMu  sync.Mutex
	target        *websocket.Conn
	unregister    func()
	stateMu       sync.Mutex
	current       *responsesWSCallState

	// clientWriteBudget is guarded by clientWriteMu.
	clientWriteBudget helper.StreamWriteBudget

	// These fields belong to the serial request worker and describe the actual
	// established connection. Per-request token/user data is never stored here.
	lastResponseID  string
	lockedModel     string
	lockedChannelID int
	lockedGroup     string
	lockedKey       string
	lockedKeyIndex  int
	lockedContext   map[appconstant.ContextKey]any
	lockedRoute     dto.AdvancedCustomRoute
}

func ResponsesWebSocketHelper(c *gin.Context, client *websocket.Conn, runner ResponsesWSRequestRunner) *types.NewAPIError {
	ctx, cancel := context.WithCancel(c.Request.Context())
	s := &responsesWSSession{ctx: ctx, cancel: cancel, client: client, runner: runner,
		request: c.Request.Clone(ctx), requestID: c.GetString(common.RequestIdKey)}
	if s.requestID == "" {
		s.requestID = common.NewRequestId()
	}
	maxMB := appconstant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	client.SetReadLimit(int64(maxMB) << 20)
	defer func() {
		// Unless an earlier shutdown ended the read, the client closed or left.
		// Gorilla already answered a client close frame, so this tells the upstream.
		s.shutdown(websocket.CloseNormalClosure, "")
		s.workers.Wait()
	}()

	for {
		_, message, err := client.ReadMessage()
		if err != nil {
			return nil
		}
		envelope, streamID, err := parseResponsesWSEnvelope(message)
		eventType := envelope.Type
		if err != nil {
			s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(err))
			continue
		}
		if eventType != responsesWSEventTypeResponseCreate {
			// Controls are owned by the active request too. In particular a cancel
			// arriving during authentication must not precede its upstream create.
			state := s.getCurrent()
			if eventType != "response.cancel" || state == nil {
				s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(fmt.Errorf("unsupported websocket event %q", eventType)))
				continue
			}
			select {
			case state.controls <- responsesWSControl{body: message, eventID: envelope.EventID, streamID: streamID}:
			case <-state.done:
			case <-s.ctx.Done():
				return nil
			default:
				s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(errors.New("a response control event is already pending")))
			}
			continue
		}
		state := &responsesWSCallState{inbox: make(chan responsesWSMessage), controls: make(chan responsesWSControl, 1), done: make(chan struct{})}
		if !s.tryReserveCurrent(state) {
			s.sendError(envelope.EventID, streamID, types.NewErrorWithStatusCode(errors.New("another response.create is already in progress on this websocket connection"), types.ErrorCodeInvalidRequest, http.StatusConflict, types.ErrOptionWithSkipRetry()))
			continue
		}
		requestID := fmt.Sprintf("%s-ws-%d", s.requestID, s.nextEventIndex)
		s.nextEventIndex++
		s.workers.Go(func() { s.runRequest(state, message, envelope, streamID, requestID) })
	}
}

func (s *responsesWSSession) runRequest(state *responsesWSCallState, message []byte, envelope responsesWSCreateEvent, streamID string, requestID string) {
	var apiErr *types.NewAPIError
	var terminal ResponsesWSFrameMessage
	var upstreamURLs []string
	defer func() {
		if recovered := recover(); recovered != nil {
			apiErr = types.NewError(fmt.Errorf("responses websocket request panic: %v", recovered), types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			state.closeCode = websocket.CloseInternalServerErr
		}
		// Finish the middleware count before publishing the terminal event. Hold
		// admission while writing it so an immediate next create cannot race
		// the current request's release. A failing request also shuts down
		// before that release, so a concurrent upstream close cannot report it
		// as a normal closure; shutdown itself takes neither lock.
		//
		// A terminal message the request path recorded runs the same way a
		// request Hook's synthetic answer does: the path already wrote it and
		// answered the frame with success, so it replaces the upstream event.
		outgoing := state.terminal
		if terminal.Body != nil {
			outgoing = &responsesWSMessage{kind: terminal.Kind, body: terminal.Body}
			apiErr = nil
		}
		if apiErr != nil {
			if body, err := buildResponsesWSErrorPayload(envelope.EventID, streamID, apiErr, upstreamURLs...); err == nil {
				outgoing = &responsesWSMessage{kind: websocket.TextMessage, body: body}
			}
		}
		s.clientWriteMu.Lock()
		s.stateMu.Lock()
		if outgoing != nil {
			if err := s.client.SetWriteDeadline(s.clientWriteBudget.Deadline(time.Now(), len(outgoing.body))); err != nil {
				state.closeCode = websocket.CloseInternalServerErr
			} else if err := s.client.WriteMessage(outgoing.kind, outgoing.body); err != nil {
				state.closeCode = websocket.CloseInternalServerErr
			}
		}
		if state.closeCode != 0 {
			s.shutdown(state.closeCode, state.closeReason)
		}
		s.current = nil
		close(state.done)
		s.stateMu.Unlock()
		s.clientWriteMu.Unlock()
	}()
	request := s.request.Clone(s.ctx)
	request.Body = io.NopCloser(bytes.NewReader(message))
	frameBytes := message
	request.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(frameBytes)), nil }
	request.ContentLength = int64(len(message))
	request.Header.Set("Content-Type", "application/json")
	terminal, apiErr = s.runner(request, requestID, func(c *gin.Context) *types.NewAPIError {
		protected := redaction.IsProtectedRequest(c.Request.Context())
		if _, stored := c.Get(common.KeyBodyStorage); protected || stored {
			var err error
			storage, readErr := common.GetBodyStorage(c)
			if readErr != nil {
				return newResponsesWSInvalidRequestError(errors.New("could not read websocket request"))
			}
			message, err = storage.Bytes()
			if err != nil {
				return newResponsesWSInvalidRequestError(errors.New("could not read websocket request"))
			}
			envelope, streamID, err = parseResponsesWSEnvelope(message)
			if err != nil {
				return newResponsesWSInvalidRequestError(errors.New("invalid websocket event"))
			}
		}
		create, err := normalizeResponsesWSCreateEvent(message, envelope, streamID)
		if err != nil {
			if protected {
				err = errors.New("invalid protected response.create request")
			}
			return newResponsesWSInvalidRequestError(err)
		}
		if protected {
			if len(create.Generate) != 0 && string(create.Generate) != "true" && string(create.Generate) != "false" {
				return newResponsesWSInvalidRequestError(errors.New("generate must be a boolean on a protected websocket request"))
			}
			if err := middleware.CheckProtectedControlIdentifiers(c, create.StreamID, create.Request.PreviousResponseID); err != nil {
				return newResponsesWSInvalidRequestError(errors.New("response.create identifiers cannot be sent under the request protection policy"))
			}
		}
		member, body, err := middleware.ResolveVirtualBody(c, create.Request.Model, create.Body, s.lockedModel)
		if err != nil {
			return newResponsesWSInvalidRequestError(err)
		}
		if member != create.Request.Model {
			create.Request = dto.OpenAIResponsesRequest{}
			if err := common.Unmarshal(body, &create.Request); err != nil {
				return newResponsesWSInvalidRequestError(err)
			}
			create.Body = body
		}
		if err := middleware.InstallGatewayBody(c, create.Body); err != nil {
			return newResponsesWSInvalidRequestError(err)
		}
		callErr := s.runCall(c, state, create)
		upstreamURLs = common.UpstreamAddresses(c)
		return callErr
	})
	if apiErr != nil && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden) {
		state.closeCode = websocket.ClosePolicyViolation
	}
}
