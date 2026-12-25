package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewResponsesWSCompletedFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)
	terminalBody := []byte(`{"object":"response","status":"completed","output":[]}`)
	frame, terminal, err := newResponsesWSCompletedFrame("req-1", terminalBody)
	require.NoError(t, err)
	var event struct {
		Type     string         `json:"type"`
		Response map[string]any `json:"response"`
	}
	require.NoError(t, common.Unmarshal(frame, &event))
	assert.Equal(t, "response.completed", event.Type)
	assert.Equal(t, "resp_hook_req-1", event.Response["id"])

	// The message the socket writes after the frame carries the answer
	// itself, not the envelope, and the answer is not changed.
	assert.Equal(t, websocket.TextMessage, terminal.Kind)
	assert.Equal(t, terminalBody, terminal.Body)

	_, _, err = newResponsesWSCompletedFrame("req-1", []byte(`{"object":"chat.completion"}`))
	assert.Error(t, err)
	_, _, err = newResponsesWSCompletedFrame("req-1", []byte(`{`))
	assert.Error(t, err)
}
