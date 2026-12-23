package relay

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gin-gonic/gin"
)

func backgroundTestContext(t *testing.T, body string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	storage, err := common.CreateBodyStorage([]byte(body))
	require.NoError(t, err)
	c.Set(common.KeyBodyStorage, storage)
	return c
}

func TestBackgroundRequestedReadsOnlyATrueFlag(t *testing.T) {
	assert.True(t, backgroundRequested(backgroundTestContext(t, `{"model":"m","background":true}`)))
	assert.True(t, backgroundRequested(backgroundTestContext(t, `{"model":"m","background" : true }`)))
	assert.False(t, backgroundRequested(backgroundTestContext(t, `{"model":"m","background":false}`)))
	assert.False(t, backgroundRequested(backgroundTestContext(t, `{"model":"m"}`)))
	assert.False(t, backgroundRequested(backgroundTestContext(t, `{"metadata":{"background":true}}`)))
}
