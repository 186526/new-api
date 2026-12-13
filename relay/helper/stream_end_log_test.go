package helper

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"io"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

// TestStreamScannerHandlerEndLineUsesTheSharedPredicate pins the backend
// "stream ended" line to the predicate the consume log, the request policy and
// the performance metrics read. Shapes the other three call a failure must not
// be logged at INFO here, or one request leaves two contradictory records.
func TestStreamScannerHandlerEndLineUsesTheSharedPredicate(t *testing.T) {
	cases := []struct {
		name           string
		body           string
		handler        func(data string, sr *StreamResult)
		strict         bool
		expectTerminal bool
		wantErr        bool
	}{
		{
			name:    "a delivered protocol terminal",
			body:    "event: response.completed\ndata: {\"type\":\"response.completed\"}\n",
			handler: func(_ string, _ *StreamResult) {},
		},
		{
			name:    "an upstream error event",
			body:    "data: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\"}}\n",
			handler: func(_ string, _ *StreamResult) {},
			wantErr: true,
		},
		{
			// A typed protocol that promised a terminal frame and never saw one
			// was cut short, whichever reason the read ended on.
			name:    "a strict stream cut short before its terminal",
			body:    "data: {\"type\":\"response.created\"}\ndata: {\"type\":\"response.output_text.delta\"}\n",
			strict:  true,
			handler: func(_ string, _ *StreamResult) {},
			wantErr: true,
		},
		{
			// A handler stop on a write failure.
			name:    "a handler stop on a write failure",
			body:    "data: {\"type\":\"message_start\"}\n",
			handler: func(_ string, sr *StreamResult) { sr.Stop(errors.New("write failed")) },
			wantErr: true,
		},
		{
			// The loose chat lane: the upstream is expected to end the stream,
			// and a bare EOF without [DONE] or finish_reason is the cut the
			// consume log calls an error. The scanner's own line has to agree.
			name:           "a loose stream cut short without [DONE]",
			body:           "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n",
			handler:        func(_ string, _ *StreamResult) {},
			expectTerminal: true,
			wantErr:        true,
		},
		{
			name:           "a loose stream that ended on [DONE]",
			body:           "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n",
			handler:        func(_ string, _ *StreamResult) {},
			expectTerminal: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var infoWriter, errorWriter bytes.Buffer
			previousInfo, previousError := gin.DefaultWriter, gin.DefaultErrorWriter
			gin.DefaultWriter, gin.DefaultErrorWriter = &infoWriter, &errorWriter
			t.Cleanup(func() {
				gin.DefaultWriter, gin.DefaultErrorWriter = previousInfo, previousError
			})

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
			info.DisablePing = true

			options := []StreamScannerOption{}
			if tc.strict {
				options = append(options, WithProtocolTerminalRequired())
			}
			if tc.expectTerminal {
				options = append(options, WithTerminalExpected())
			}
			StreamScannerHandler(c, &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))}, info, func(data string, sr *StreamResult) {
				if strings.Contains(data, "response.completed") {
					info.StreamStatus.MarkCompleted()
					info.StreamStatus.MarkDownstreamTerminalFlushed()
				}
				if strings.Contains(data, "overloaded_error") {
					info.StreamStatus.MarkProtocolFailure("", "overloaded_error", 529)
				}
				tc.handler(data, sr)
			}, options...)

			// The verdict the other three readers take.
			wantIncomplete := info.StreamStatus.IncompleteEnd()
			assert.Equal(t, tc.wantErr, wantIncomplete, "the case's expected verdict")
			if wantIncomplete {
				assert.Contains(t, errorWriter.String(), "stream ended:",
					"a stream the consume log calls an error must not be logged at INFO")
				assert.NotContains(t, infoWriter.String(), "stream ended:")
			} else {
				assert.Contains(t, infoWriter.String(), "stream ended:")
				assert.NotContains(t, errorWriter.String(), "stream ended:")
			}
		})
	}
}
