package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/constant"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStoredResponseIdentity(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	for _, test := range []struct {
		name                 string
		channel              int
		store                string
		persisted, truncated bool
		wrap                 bool
	}{
		{"openai", constant.ChannelTypeOpenAI, "", true, false, true},
		{"azure", constant.ChannelTypeAzure, "true", true, false, true},
		{"disabled", constant.ChannelTypeOpenAI, "false", true, false, false},
		{"other", constant.ChannelTypeSGLang, "", true, false, false},
		{"server disabled", constant.ChannelTypeOpenAI, "", false, false, false},
		{"truncated", constant.ChannelTypeOpenAI, "", true, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{
				RelayFormat: types.RelayFormatOpenAIResponses, IsStream: true, DisablePing: true,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 5, ChannelType: test.channel, UpstreamModelName: "gpt-test"},
				Request:     &dto.OpenAIResponsesRequest{Store: []byte(test.store)},
			}
			body := openAIEvent(`{"type":"response.created","response":{"id":"resp_x","status":"in_progress"}}`) +
				openAIEvent(`{"type":"response.output_text.delta","response_id":"resp_x","item_id":"msg_1","delta":"hi"}`) +
				openAIEvent(`{"type":"response.completed","response":{"id":"resp_x","status":"completed","output":[]}}`)
			if !test.persisted {
				body = strings.Replace(body, `"status":"in_progress"`, `"status":"in_progress","store":false`, 1)
			}
			if test.truncated {
				body, _, _ = strings.Cut(body, `data: {"type":"response.completed"`)
			}
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
			_, err := OaiResponsesStreamHandler(ctx, info, resp)
			require.Nil(t, err)
			answer := recorder.Body.String()
			require.Contains(t, answer, `"item_id":"msg_1"`)
			if test.truncated {
				require.Contains(t, answer, "response.failed")
			}
			if test.wrap {
				require.Equal(t, 3, strings.Count(answer, "response-5-resp_x"), answer)
			} else {
				require.NotContains(t, answer, "response-5-")
			}
		})
	}
}
