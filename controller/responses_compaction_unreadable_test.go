package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUnreadableCompactionBlobIsAnsweredWithA400 pins the whole chain a real
// client hits: a /v1/responses body whose compaction blob this gateway cannot
// open is answered 400 with the client-input code, and the upstream is never
// contacted. The compaction item is the entire history of a remotely compacted
// conversation, so a 200 with the summary silently missing would hand the model
// an empty context and read as "the model got dumber" with nothing to debug.
//
// The same blob under the secret that sealed it is relayed normally, so the
// refusal is caused by the key rather than by anything else in the body.
func TestUnreadableCompactionBlobIsAnsweredWithA400(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()

	t.Setenv("CRYPTO_SECRET", "the-secret-that-sealed-the-blob")
	blob := dto.EncodeCompactionContent("上一轮压缩出来的摘要")
	require.NotContains(t, blob, "上一轮压缩出来的摘要",
		"the summary must be encrypted, not merely signed")

	var hits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_ok","object":"response","output":[]}`)
	}))
	defer upstream.Close()

	engine := gin.New()
	engine.POST("/v1/responses", func(c *gin.Context) {
		selectDistributorChannel(c, upstream.URL, 0)
		Relay(c, types.RelayFormatOpenAIResponses)
	})
	gateway := httptest.NewServer(engine)
	defer gateway.Close()

	// The blob is a prefix, a colon and standard base64, so quoting it is
	// adding the JSON string delimiters and nothing else.
	body := `{"model":"mistral-large-latest","input":[{"type":"compaction","id":"cmp_1","encrypted_content":"` +
		blob + `"}]}`

	t.Run("relayed under the secret that sealed it", func(t *testing.T) {
		statusCode, payload := postResponses(t, gateway.URL, body)
		require.Equal(t, http.StatusOK, statusCode, "the readable blob must be relayed: %s", payload)
		assert.EqualValues(t, 1, hits.Load(), "a readable history reaches the upstream once")
	})

	t.Run("refused under a different secret", func(t *testing.T) {
		// A replica whose CRYPTO_SECRET differs from the one that sealed the
		// blob cannot open it.
		t.Setenv("CRYPTO_SECRET", "the-secret-this-replica-reads-with")
		hits.Store(0)

		statusCode, payload := postResponses(t, gateway.URL, body)
		require.Equal(t, http.StatusBadRequest, statusCode,
			"an unreadable history is a client-input error, not a gateway failure: %s", payload)
		// The Responses endpoint writes the OpenAI envelope, whose type is the
		// gateway's own label; the client-input class is carried by the code.
		var envelope struct {
			Error struct {
				Message string `json:"message"`
				Code    string `json:"code"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(payload, &envelope))
		assert.Equal(t, "invalid_request", envelope.Error.Code,
			"a 500 here would be blamed on the channel instead of the request; body: %s", payload)
		assert.Contains(t, envelope.Error.Message, "compaction",
			"the message must name the compaction item so an operator can find it")

		assert.Zero(t, hits.Load(), "an unreadable history must not be sent upstream at all")
	})
}

func postResponses(t *testing.T, gatewayURL, body string) (int, []byte) {
	t.Helper()
	response, err := http.Post(gatewayURL+"/v1/responses", "application/json", strings.NewReader(body))
	require.NoError(t, err)
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return response.StatusCode, payload
}
