package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/service/upstreamobject"
	"github.com/stretchr/testify/assert"
)

func TestRewriteUpstreamAnswerWrapsACreatedResponse(t *testing.T) {
	t.Setenv("REDIS_CONN_STRING", "")
	body := []byte(`{"object":"response","id":"resp_abc","output":[]}`)

	assert.JSONEq(t,
		`{"object":"response","id":"response-3-resp_abc","output":[]}`,
		string(rewriteUpstreamAnswer("/v1/responses", body, 3)),
	)

	channelID, path, resolved := upstreamobject.Resolve("/v1/responses/response-3-resp_abc")
	assert.True(t, resolved)
	assert.Equal(t, 3, channelID)
	assert.Equal(t, "/v1/responses/resp_abc", path)
}

func TestRewriteUpstreamAnswerKeepsTheFileAndBatchSurfaces(t *testing.T) {
	t.Setenv("REDIS_CONN_STRING", "")
	body := []byte(`{"object":"file","id":"file_a"}`)

	assert.JSONEq(t,
		`{"object":"file","id":"file-2-file_a"}`,
		string(rewriteUpstreamAnswer("/v1/files", body, 2)),
	)
}

func TestCopyUpstreamAnswerDropsAnEncodingHeaderItUndid(t *testing.T) {
	t.Setenv("REDIS_CONN_STRING", "")
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	upstream := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}, "Content-Encoding": []string{"gzip"}},
		Body:       io.NopCloser(strings.NewReader(`{"object":"response","id":"resp_1"}`)),
	}
	answer := copyUpstreamAnswer(c, upstream, 3)
	assert.JSONEq(t, `{"object":"response","id":"response-3-resp_1"}`, string(answer))
	assert.Empty(t, recorder.Header().Get("Content-Encoding"))
	assert.Equal(t, recorder.Body.String(), string(answer))
}
