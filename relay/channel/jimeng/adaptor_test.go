package jimeng

import (
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// DoRequest is the only place that can sign a jimeng call: the signature
// covers the request body, which SetupRequestHeader never sees. SetupRequestHeader
// therefore only sets what it can and must not fail the call, because a caller
// that asks the adaptor for its headers and then signs the body itself would
// otherwise turn a valid request into an error before the body is read.
func TestSetupRequestHeaderDoesNotFailTheCall(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	header := http.Header{}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

	err := (&Adaptor{}).SetupRequestHeader(c, &header, info)

	require.NoError(t, err, "SetupRequestHeader must leave the signature to DoRequest")
	assert.Empty(t, header.Get("Authorization"),
		"the signature is computed over the body, so this method cannot produce it")
}
