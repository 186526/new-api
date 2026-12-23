package relay

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// realtimeUpgrader accepts the translation handshake. The "realtime" and
// "responses" subprotocols are the ones a realtime client negotiates.
var realtimeUpgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime", "responses"},
	CheckOrigin:  func(*http.Request) bool { return true },
}

// realtimeTranslationsPath is the upstream surface of a translation session:
// audio in, transcript events out, no assistant conversation.
const realtimeTranslationsPath = "/realtime/translations"

// realtimeTranslationsModelDefault is the model a translation session is
// priced with when the client names none.
const realtimeTranslationsModelDefault = "gpt-4o-transcribe"

// TranslateRealtime upgrades /v1/realtime/translations onto one upstream
// translation session and relays it like any other realtime session.
func TranslateRealtime(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	clientConn, err := realtimeUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	defer clientConn.Close()
	info.ClientWs = clientConn
	service.MarkDownstreamUpgraded(c)

	info.RelayMode = relayconstant.RelayModeRealtime
	info.RequestURLPath = realtimeTranslationsPath
	if strings.TrimSpace(info.UpstreamModelName) == "" {
		info.UpstreamModelName = realtimeTranslationsModelDefault
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewErrorWithStatusCode(
			errors.New("this channel cannot run a realtime translation session"),
			types.ErrorCodeInvalidApiType,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	adaptor.Init(info)
	upgraded, dialErr := adaptor.DoRequest(c, info, nil)
	if dialErr != nil {
		return types.NewError(dialErr, types.ErrorCodeDoRequestFailed)
	}
	if upgraded == nil || info.TargetWs == nil {
		return types.NewError(errors.New("the upstream did not open a translation session"), types.ErrorCodeDoRequestFailed)
	}
	defer info.TargetWs.Close()

	responseErr, usage := openai.OpenaiRealtimeTranslationHandler(c, info)
	if responseErr != nil {
		return responseErr
	}
	if usage == nil {
		return types.NewError(errors.New("the upstream reported no translation usage"), types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
	}
	service.PostWssConsumeQuota(c, info, info.UpstreamModelName, usage, nil)
	return nil
}

// decodeTranslationChunk returns how many bytes one input_audio_buffer.append
// payload carries.
func decodeTranslationChunk(encoded string) int {
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return 0
	}
	return len(decoded)
}
