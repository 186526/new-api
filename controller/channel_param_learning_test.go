package controller

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relay"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestChannelParamLearningReadAndClear(t *testing.T) {
	setupEndpointSupportTest(t)
	channel := endpointSupportTestChannel(t, constant.ChannelTypeOpenAI, common.ChannelStatusEnabled, "chat,chat-two")
	for _, modelName := range []string{"chat", "chat-two"} {
		relay.LearnUpstreamParamRefusalFor(channel.Id, modelName, 400, []byte("unknown parameter 'temperature'"))
	}
	engine := gin.New()
	engine.GET("/:id", GetChannelParamLearning)
	engine.DELETE("/:id", ClearChannelParamLearning)
	send := func(method, modelName string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(method, "/"+strconv.Itoa(channel.Id)+"?model="+modelName, nil))
		return recorder
	}
	var rows []struct {
		Model     string
		Parameter string
		TTL       int `json:"ttl_seconds"`
	}
	require.False(t, decodeEndpointSupportBody(t, send(http.MethodDelete, ""), nil))
	require.True(t, decodeEndpointSupportBody(t, send(http.MethodGet, "chat"), &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "temperature", rows[0].Parameter)
	require.Equal(t, "chat", rows[0].Model)
	require.InDelta(t, 600, rows[0].TTL, 2)
	var count int
	require.True(t, decodeEndpointSupportBody(t, send(http.MethodDelete, "chat"), &count))
	require.Equal(t, 1, count)
	require.True(t, decodeEndpointSupportBody(t, send(http.MethodGet, "chat"), &rows))
	require.Empty(t, rows)
	require.True(t, decodeEndpointSupportBody(t, send(http.MethodGet, "chat-two"), &rows))
	require.Len(t, rows, 1)
	require.True(t, decodeEndpointSupportBody(t, send(http.MethodDelete, "chat-two"), &count))
}
