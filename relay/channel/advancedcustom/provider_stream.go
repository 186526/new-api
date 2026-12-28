package advancedcustom

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"strings"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pluginkit"
	"github.com/186526/new-api/relay/helper"
	"github.com/gin-gonic/gin"
)

// Convert only while the existing protocol handler reads upstream. Its own
// cancellation and idle timeout close the original response body directly.
type providerStream struct {
	io.Closer
	ctx     context.Context
	attempt *providerAttempt
	scanner *bufio.Scanner
	limit   int
	failure error
	pending bytes.Buffer
	done    bool
}

func (attempt *providerAttempt) stream(ctx *gin.Context, body io.ReadCloser) io.ReadCloser {
	limit := helper.DefaultMaxScannerBufferSize
	if constant.StreamScannerMaxBufferMB > 0 {
		limit = constant.StreamScannerMaxBufferMB << 20
	}
	scanner := helper.NewStreamScanner(body)
	return &providerStream{Closer: body, ctx: ctx.Request.Context(), attempt: attempt, scanner: scanner, limit: limit, failure: providerFailure(ctx)}
}

func (stream *providerStream) Read(target []byte) (int, error) {
	if len(target) == 0 {
		return 0, nil
	}
	for stream.pending.Len() == 0 {
		if stream.done {
			return 0, io.EOF
		}
		event, err := stream.next()
		if err != nil {
			return 0, err
		}
		if event == nil && !stream.done {
			target[0] = '\n'
			return 1, nil
		}
		if err := stream.convert(event); err != nil {
			stream.pending.Reset()
			stream.done = true
			return 0, err
		}
	}
	return stream.pending.Read(target)
}

func (stream *providerStream) next() (*pluginkit.StreamEvent, error) {
	event := &pluginkit.StreamEvent{}
	var data strings.Builder
	hasData := false
	for stream.scanner.Scan() {
		line := stream.scanner.Text()
		if line == "" {
			if !hasData {
				return nil, nil
			}
			event.Data = data.String()
			return event, nil
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event.Event = value
		case "data":
			if hasData {
				data.WriteByte('\n')
			}
			if data.Len()+len(value) > stream.limit {
				return nil, stream.failure
			}
			data.WriteString(value)
			hasData = true
		}
	}
	if err := stream.scanner.Err(); err != nil {
		return nil, err
	}
	if hasData {
		event.Data = data.String()
		return event, nil
	}
	stream.done = true
	return nil, nil
}

func (stream *providerStream) convert(event *pluginkit.StreamEvent) error {
	ctx, cancel := context.WithTimeout(stream.ctx, providerTimeout)
	defer cancel()
	attempt := stream.attempt
	result, state, upstreamErr, err := attempt.plugin.CallConvertStreamEvent(ctx, attempt.hook, event, stream.done)
	if err != nil || upstreamErr != nil || ctx.Err() != nil || result.HasBody || len(result.Chunks) > 0 || len(result.Send) > 0 || result.Close {
		return stream.failure
	}
	attempt.hook.State = state
	for _, converted := range result.Events {
		if strings.ContainsAny(converted.Data, "\r\n") || stream.pending.Len()+len(converted.Event)+len(converted.Data) > stream.limit {
			return stream.failure
		}
		if converted.Event != "" {
			stream.pending.WriteString("event: ")
			stream.pending.WriteString(converted.Event)
			stream.pending.WriteByte('\n')
		}
		stream.pending.WriteString("data: ")
		stream.pending.WriteString(converted.Data)
		stream.pending.WriteString("\n\n")
	}
	if !attempt.recordTools(result.Tools) {
		return stream.failure
	}
	return nil
}
