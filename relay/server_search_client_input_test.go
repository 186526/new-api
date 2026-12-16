package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The two members installClaudeSearchTool reads out of the client's request are
// answered through newConvertRequestFailedError, the classifier every other
// handler step uses, so a failure that is the client's own reads 400
// invalid_request_error instead of the generic 500 it used to.
//
// Neither site is reachable through POST /v1/messages today, and the tests below
// are written to say so rather than to imply otherwise: the interception gate
// itself decodes the same tools member first (shouldUseClaudeServerSearch ->
// claudeHostedWebSearch -> ClaudeRequest.GetTools), so a body whose tools member
// cannot be decoded is never recognised as a hosted search request and never
// reaches this function at all. These rows therefore drive installClaudeSearchTool
// directly, which is the contract the classification has to keep.
func TestClaudeServerSearchMarksItsClientMemberAsClientInput(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tools   any
		message string
	}{
		{
			// The tools member is the client's bytes, so a decode failure here is
			// marked at the source and answered as the client's own request.
			name:    "tools that are not the array the protocol defines",
			tools:   json.RawMessage(`{"name":"lookup"}`),
			message: "invalid Claude tools",
		},
		{
			name:    "tools that are not JSON the protocol defines",
			tools:   json.RawMessage(`"lookup"`),
			message: "invalid Claude tools",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := &dto.ClaudeRequest{
				Model:    "claude-test",
				Messages: []dto.ClaudeMessage{{Role: "user", Content: "What is the weather?"}},
				Tools:    tc.tools,
			}
			c, info := claudeSearchInstallContext(t, request)

			apiErr := installClaudeSearchTool(c, info, request, &dto.ClaudeWebSearchTool{Type: "web_search_20250305", Name: "web_search"})

			require.NotNil(t, apiErr, "a tools member this step cannot read must be refused")
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			assert.Equal(t, clientInputErrorType, string(apiErr.GetErrorCode()))
			assert.Equal(t, clientInputErrorType, apiErr.ToOpenAIError().Type,
				"an OpenAI client reads a request error, not an internal one")
			assert.Equal(t, clientInputErrorType, apiErr.ToClaudeError().Type,
				"a Claude client must read a type Anthropic defines")
			assert.Contains(t, apiErr.Error(), tc.message)
			assert.True(t, types.IsSkipRetryError(apiErr),
				"the same body fails the same way on every channel")
			assert.Equal(t, "stop", service.DecideRelayRetry(c, apiErr, 3).Action)
		})
	}
}

// The contrast that keeps the classification honest: a tool_choice this step
// cannot carry is a value the host handed it, not one a JSON body decoded, so it
// keeps the internal convert_request_failed it had before and is not labelled
// client input. A client's own malformed tool_choice never reaches this site: a
// JSON body decodes into a map that always marshals, and the shapes a decoder can
// reject are refused with 400 by the bridged lane's toolconv reader
// (TestClaudeInboundToResponsesMarksClientBodyErrors).
func TestClaudeServerSearchDoesNotBlameTheClientForItsOwnFailure(t *testing.T) {
	request := &dto.ClaudeRequest{
		Model:      "claude-test",
		Messages:   []dto.ClaudeMessage{{Role: "user", Content: "What is the weather?"}},
		Tools:      json.RawMessage(`[{"type":"web_search_20250305","name":"web_search"}]`),
		ToolChoice: func() {},
	}
	c, info := claudeSearchInstallContext(t, request)

	apiErr := installClaudeSearchTool(c, info, request, &dto.ClaudeWebSearchTool{Type: "web_search_20250305", Name: "web_search"})

	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode,
		"a value this step cannot marshal is its own failure, not the client's request")
	assert.Equal(t, types.ErrorCodeConvertRequestFailed, apiErr.GetErrorCode())
	assert.NotEqual(t, clientInputErrorType, apiErr.ToOpenAIError().Type)
	assert.Contains(t, apiErr.Error(), "unsupported type: func()")
}

// The second contrast an upstream failure supplies: a readable request whose
// upstream answers 500 keeps the status the upstream wrote, so the classification
// above is not blanket-applied to every failure of the search path.
func TestClaudeServerSearchKeepsAnUpstreamFailureRetryable(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(int) string { return claudeSearchFinalAnswer })
	var hits int
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"api_error","message":"fixture upstream failure"}}`)
	}))
	t.Cleanup(failing.Close)
	// The first round is what the upstream refuses, so the failing server stands
	// in for the channel address the fixture would otherwise use.
	fixture.chatURL = failing.URL

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, hostedClaudeSearchTool))

	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode,
		"an upstream failure keeps the status the upstream answered with")
	assert.NotEqual(t, clientInputErrorType, apiErr.ToOpenAIError().Type,
		"the upstream's failure is not the client's request")
	assert.False(t, types.IsSkipRetryError(apiErr),
		"an upstream failure stays retryable, so the classification is not blanket-applied")
	assert.Equal(t, 1, hits)
	assert.Zero(t, client.Body.Len(), "a failed round writes no answer body")
}

// claudeSearchInstallContext is the context and relay info installClaudeSearchTool
// answers with, built the way ClaudeHelper builds them for a Messages request on
// a channel that serves the search through the middle layer.
func claudeSearchInstallContext(t *testing.T, request *dto.ClaudeRequest) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeZhipu_v4)
	return c, relaycommon.GenRelayInfoClaude(c, request)
}
