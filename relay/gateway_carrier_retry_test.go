package relay

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func carrierTestContext(t *testing.T, body string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	storage, err := common.CreateBodyStorage([]byte(body))
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRawBodyStorage, storage)
	return c
}

func storedBody(t *testing.T, c *gin.Context) string {
	t.Helper()
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	body, err := storage.Bytes()
	require.NoError(t, err)
	return string(body)
}

func TestStripCarrierFromRequestRemovesClaudeCarrierBlocks(t *testing.T) {
	carrier := dto.GatewayEnvelopePrefix + "carrier"
	body := fmt.Sprintf(`{"model":"claude","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"native","signature":"real"},{"type":"redacted_thinking","data":%q}]},{"role":"user","content":"next"}]}`, carrier)
	c := carrierTestContext(t, body)

	require.True(t, StripCarrierFromRequest(c))
	assert.NotContains(t, storedBody(t, c), dto.GatewayEnvelopePrefix)
	assert.Contains(t, storedBody(t, c), `"signature":"real"`)
}

func TestStripCarrierFromRequestRemovesChatAndResponsesCarriers(t *testing.T) {
	carrier := dto.GatewayEnvelopePrefix + "carrier"
	chat := fmt.Sprintf(`{"model":"gpt","messages":[{"role":"assistant","reasoning_details":[{"type":"reasoning.encrypted","data":%q}]}]}`, carrier)
	responses := fmt.Sprintf(`{"model":"gpt","input":[{"type":"reasoning","encrypted_content":%q}, {"type":"message","role":"user","content":"hi"}]}`, carrier)

	chatContext := carrierTestContext(t, chat)
	require.True(t, StripCarrierFromRequest(chatContext))
	assert.NotContains(t, storedBody(t, chatContext), dto.GatewayEnvelopePrefix)

	responsesContext := carrierTestContext(t, responses)
	require.True(t, StripCarrierFromRequest(responsesContext))
	assert.NotContains(t, storedBody(t, responsesContext), dto.GatewayEnvelopePrefix)
}

func TestStripCarrierFromRequestRemovesGeminiCarrier(t *testing.T) {
	body := `{"contents":[{"role":"model","parts":[{"text":"answer","thoughtSignature":"newapi:v2:opaque"},{"text":"other","thoughtSignature":"native"}]}]}`
	ctx := carrierTestContext(t, body)
	require.True(t, StripCarrierFromRequest(ctx))
	require.NotContains(t, storedBody(t, ctx), dto.GatewayEnvelopePrefix)
	require.Contains(t, storedBody(t, ctx), "native")
}

func TestStripCarrierFromRequestLeavesClientValuesAlone(t *testing.T) {
	body := `{"model":"claude","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"native","signature":"client-signature"}]}]}`
	c := carrierTestContext(t, body)
	assert.False(t, StripCarrierFromRequest(c))
	assert.Equal(t, body, storedBody(t, c))
}

func TestIsCarrierRefusalMarksOnlyACarrierRequest(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"messages":[{"content":[{"type":"redacted_thinking","data":"newapi:v2:abc"}]}]}`))
	storage, err := common.CreateBodyStorage([]byte(`{"messages":[{"content":[{"type":"redacted_thinking","data":"newapi:v2:abc"}]}]}`))
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	c.Set(common.KeyBodyStorage, storage)

	apiErr := &types.NewAPIError{RelayError: types.OpenAIError{Message: "thinking block was bound to a different conversation"}}
	assert.True(t, IsCarrierRefusal(c, apiErr))
	assert.Contains(t, storedBody(t, c), dto.GatewayEnvelopePrefix)

	plain := carrierTestContext(t, `{"model":"claude","messages":[]}`)
	assert.False(t, IsCarrierRefusal(plain, apiErr))
}
