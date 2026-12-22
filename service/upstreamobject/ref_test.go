package upstreamobject

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWrapIDPrefixesOnce(t *testing.T) {
	assert.Equal(t, "file-7-file-abc", WrapID("file", "file-abc", 7))
	assert.Equal(t, "batch-3-batch_9", WrapID("batch", "batch_9", 3))
	assert.Equal(t, "", WrapID("file", "", 3))
}

func TestResolveReturnsTheChannelAndUnprefixedPath(t *testing.T) {
	channelID, path, resolved := Resolve("/v1/files/file-12-file-abc/content")
	assert.True(t, resolved)
	assert.Equal(t, 12, channelID)
	assert.Equal(t, "/v1/files/file-abc/content", path)

	_, path, resolved = Resolve("/v1/files/file-abc/content")
	assert.False(t, resolved)
	assert.Equal(t, "/v1/files/file-abc/content", path)
}

func TestRewriteWrapsObjectIDs(t *testing.T) {
	t.Setenv("REDIS_CONN_STRING", "")
	body := []byte(`{"object":"batch","id":"batch_1","input_file_id":"file_in","output_file_id":"file_out","error_file_id":null}`)
	out := Rewrite(body, 5)
	assert.JSONEq(t, `{"object":"batch","id":"batch-5-batch_1","input_file_id":"file-5-file_in","output_file_id":"file-5-file_out","error_file_id":null}`, string(out))

	listing := Rewrite([]byte(`{"object":"list","data":[{"object":"file","id":"file_a"},{"object":"file","id":"file_b"}]}`), 2)
	assert.JSONEq(t, `{"object":"list","data":[{"object":"file","id":"file-2-file_a"},{"object":"file","id":"file-2-file_b"}]}`, string(listing))
}

func TestRewriteLeavesUnrelatedJSONAlone(t *testing.T) {
	body := []byte(`{"id":"resp_1","choices":[]}`)
	assert.Equal(t, string(body), string(Rewrite(body, 1)))
}
