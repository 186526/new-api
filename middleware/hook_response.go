package middleware

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/gin-gonic/gin"
)

// hookResponseWriter buffers a complete answer so the response hooks can
// rewrite it before the client sees a byte of it. A streamed answer is passed
// straight through.
type hookResponseWriter struct {
	gin.ResponseWriter
	request       *gin.Context
	responseChain []hookScope
	model         string
	group         string
	facts         hookFacts
	passthrough   bool
	flushed       bool
	writeErr      error
	buffer        bytes.Buffer
	status        int
}

func (writer *hookResponseWriter) WriteHeader(status int) {
	if writer.status == 0 {
		writer.status = status
	}
}

func (writer *hookResponseWriter) Write(data []byte) (int, error) {
	if writer.writeErr != nil {
		return 0, writer.writeErr
	}
	if !writer.passthrough && writer.buffer.Len()+len(data) <= hookResponseRewriteLimit {
		return writer.buffer.Write(data)
	}
	if err := writer.startPassthrough(); err != nil {
		return 0, err
	}
	return writer.writeBody(data)
}

func (writer *hookResponseWriter) WriteString(text string) (int, error) {
	return writer.Write([]byte(text))
}

func (writer *hookResponseWriter) startPassthrough() error {
	if writer.passthrough {
		return writer.writeErr
	}
	writer.passthrough = true
	writer.ResponseWriter.WriteHeader(writer.statusOrOK())
	_, writer.writeErr = writer.buffer.WriteTo(writer.ResponseWriter)
	return writer.writeErr
}

func (writer *hookResponseWriter) writeBody(data []byte) (int, error) {
	writer.flushed = false
	written, err := writer.ResponseWriter.Write(data)
	if err == nil && written != len(data) {
		err = io.ErrShortWrite
	}
	writer.writeErr = err
	return written, err
}

func (writer *hookResponseWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *hookResponseWriter) Flush() {
	_ = writer.FlushError()
}

// ResponseController calls FlushError directly. The relay calls it after
// Flush, so a second call must report the same result without sending again.
func (writer *hookResponseWriter) FlushError() error {
	if writer.writeErr != nil || writer.flushed {
		return writer.writeErr
	}
	// IOCopyBytesGracefully and the protocol bridge flush complete JSON
	// documents too. Run the response chain before the headers are committed.
	if writer.request != nil && writer.completeJSON() {
		writer.finish(writer.request.Request.Context(), writer.request)
	}
	if err := writer.startPassthrough(); err != nil {
		return err
	}
	writer.ResponseWriter.Flush()
	writer.flushed = true
	writer.writeErr = common.ResponseFlushError(writer.ResponseWriter)
	return writer.writeErr
}

func (writer *hookResponseWriter) completeJSON() bool {
	if writer.passthrough || !jsonObject(writer.buffer.Bytes()) {
		return false
	}
	header := writer.Header()
	return header.Get("Content-Length") == jsonNumber(writer.buffer.Len()) &&
		common.MediaTypeOf(header.Get("Content-Type")) != "text/event-stream"
}

func (writer *hookResponseWriter) statusOrOK() int {
	if writer.status == 0 {
		return http.StatusOK
	}
	return writer.status
}

// finish offers a complete buffered answer to the response chain and writes
// what the chain answered.
func (writer *hookResponseWriter) finish(ctx context.Context, c *gin.Context) {
	if writer.passthrough || writer.writeErr != nil {
		return
	}
	writer.passthrough = true
	status, body := writer.statusOrOK(), writer.buffer.Bytes()
	if len(body) > 0 && jsonObject(body) {
		outcome := applyResponseChain(ctx, c, writer.responseChain, writer.model, writer.group, writer.facts, status, body, writer.Header())
		if outcome.rejected != nil {
			writer.writeRejection(c, outcome.rejected)
			return
		}
		status, body = outcome.status, outcome.body
	}
	writer.Header().Set("Content-Length", jsonNumber(len(body)))
	writer.ResponseWriter.WriteHeader(status)
	if len(body) > 0 {
		writer.writeBody(body)
	}
	writer.buffer.Reset()
}

// responseOutcome is what the response chain answered.
type responseOutcome struct {
	status   int
	body     []byte
	rejected *hookRejection
}

// applyResponseChain offers the answer to each scope, the administrator's
// first. A rejection replaces the answer with the protocol's error body.
func applyResponseChain(ctx context.Context, c *gin.Context, chain []hookScope, modelName, group string, facts hookFacts, status int, body []byte, header http.Header) responseOutcome {
	for _, item := range chain {
		if item.scope.IsUser() && item.scope.Key == "" {
			continue
		}
		input := hookjs.ResponseHookInput{
			Headers:    cloneResponseHeaders(header),
			Body:       body,
			StatusCode: status,
			Info:       facts.fill(hookjs.HookInfo{Model: modelName, Group: group, Path: c.Request.URL.Path, Method: c.Request.Method}),
		}
		if item.user {
			input.ScopeLevel = hookjs.ScopeUser
		}
		result, called := hookjs.RunResponseScope(ctx, item.scope, input)
		if !called {
			continue
		}
		switch result.Action {
		case hookjs.ResponseActionReject:
			message := strings.TrimSpace(result.Message)
			if message == "" {
				message = "the gateway's response hook refused this answer"
			}
			setAdminInfo(c, hookjs.HookRejectAdminKey, map[string]any{"scope": item.scope.String(), "status": result.Status})
			return responseOutcome{rejected: &hookRejection{status: responseRejectStatus(result.Status), message: message}}
		case hookjs.ResponseActionRewrite:
			if len(result.Body) != 0 {
				body = result.Body
			}
			header = applyResponseHeaders(header, result.Headers, item.user)
		}
	}
	return responseOutcome{status: status, body: body}
}

// applyResponseHeaders replaces a response's headers, keeping a user to the
// X-* names it may add.
func applyResponseHeaders(header http.Header, values map[string][]string, userOnly bool) http.Header {
	for name, entries := range values {
		if userOnly && !strings.HasPrefix(strings.ToLower(name), "x-hook-") {
			continue
		}
		header.Del(name)
		for _, value := range entries {
			header.Add(name, value)
		}
	}
	return header
}

// responseRejectStatus keeps a rejection inside 4xx.
func responseRejectStatus(status int) int {
	if status < 400 || status > 499 {
		return http.StatusUnprocessableEntity
	}
	return status
}

// writeRejection answers the client with the error body of its protocol.
func (writer *hookResponseWriter) writeRejection(c *gin.Context, rejection *hookRejection) {
	body := hookjs.SyntheticErrorBody(SyntheticProtocolOf(c), rejection.status, rejection.message)
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Content-Length", jsonNumber(len(body)))
	writer.ResponseWriter.WriteHeader(rejection.status)
	writer.writeBody(body)
	writer.buffer.Reset()
}
