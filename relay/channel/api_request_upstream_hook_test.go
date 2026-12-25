package channel

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	common2 "github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readHookBody is what DoApiRequest uses to hand a body to the upstream_request
// Hook. Every JSON body the standard adaptors build is held whole by one of
// these readers, so a Hook sees the bytes whichever one the adaptor built.
func TestReadHookBodyHoldsTheBodiesAdaptorsBuild(t *testing.T) {
	payload := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	storage, err := common2.CreateBodyStorage(payload)
	require.NoError(t, err)
	defer storage.Close()

	for _, reader := range []struct {
		name  string
		build func() io.Reader
	}{
		{"bytes.Reader", func() io.Reader { return bytes.NewReader(payload) }},
		{"bytes.Buffer", func() io.Reader { return bytes.NewBuffer(payload) }},
		{"replayable body", func() io.Reader { return common2.NewReplayableBodyReader(storage) }},
	} {
		t.Run(reader.name, func(t *testing.T) {
			raw, err := readHookBody(reader.build())
			require.NoError(t, err)
			assert.Equal(t, payload, raw)
		})
	}

	raw, err := readHookBody(struct{ io.Reader }{strings.NewReader("streamed")})
	require.NoError(t, err)
	assert.Nil(t, raw, "a streamed body without a known size is sent as built")
}

// upstreamBodyAdaptor records what reached the upstream and what the request
// offered the upstream_request Hook, without standing a Hook up.
type upstreamBodyAdaptor struct {
	Adaptor
	BaseURL string
}

func (a *upstreamBodyAdaptor) GetRequestURL(*relaycommon.RelayInfo) (string, error) {
	return a.BaseURL + "/v1/chat/completions", nil
}

func (a *upstreamBodyAdaptor) SetupRequestHeader(*gin.Context, *http.Header, *relaycommon.RelayInfo) error {
	return nil
}

func TestDoApiRequestSendsTheBytesItReadOnce(t *testing.T) {
	received := make(chan string, 1)
	length := make(chan int64, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		received <- string(raw)
		length <- r.ContentLength
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()

	payload := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	c, storage := newChatContextWithStorage(t, []byte(payload))
	adaptor := &upstreamBodyAdaptor{BaseURL: server.URL}
	resp, err := DoApiRequest(adaptor, c, streamChatInfo(), common2.NewReplayableBodyReader(storage))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, http.StatusOK, c.Writer.Status())
	assert.Equal(t, payload, <-received)
	assert.EqualValues(t, len(payload), resp.Request.ContentLength)
}
