package upstreamobject

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolveReadsAResponsePrefix(t *testing.T) {
	channelID, path, resolved := Resolve("/v1/responses/response-9-resp_123")
	assert.True(t, resolved)
	assert.Equal(t, 9, channelID)
	assert.Equal(t, "/v1/responses/resp_123", path)
}

func TestRewriteResponsesWrapsTheResponseID(t *testing.T) {
	t.Setenv("REDIS_CONN_STRING", "")
	body := []byte(`{"object":"response","id":"resp_123","status":"completed","output":[]}`)
	assert.JSONEq(t,
		`{"object":"response","id":"response-4-resp_123","status":"completed","output":[]}`,
		string(RewriteResponses(body, 4)),
	)
}

func TestRewriteResponsesLeavesOtherBodiesAlone(t *testing.T) {
	file := []byte(`{"object":"file","id":"file_a"}`)
	assert.Equal(t, string(file), string(RewriteResponses(file, 4)))
	unmarked := []byte(`{"id":"resp_123"}`)
	assert.Equal(t, string(unmarked), string(RewriteResponses(unmarked, 4)))
}
