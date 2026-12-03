package dto

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

func decodeGeneralError(t *testing.T, body string) GeneralErrorResponse {
	t.Helper()
	var response GeneralErrorResponse
	require.NoError(t, kitutil.Unmarshal([]byte(body), &response))
	return response
}

func TestGeneralErrorResponseToMessage(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{
			name: "mistral validation detail inside message",
			body: `{"object":"error","message":{"detail":[{"loc":["body","temperature"],"msg":"Input should be less than or equal to 1.5","input":3}]},"type":"invalid_request_error"}`,
			want: "temperature: Input should be less than or equal to 1.5",
		},
		{
			name: "top level validation detail array",
			body: `{"detail":[{"loc":["body","messages",0,"content"],"msg":"Field required"}]}`,
			want: "messages.0.content: Field required",
		},
		{
			name: "message string",
			body: `{"message":"model is overloaded"}`,
			want: "model is overloaded",
		},
		{
			name: "error object wins over message",
			body: `{"error":{"message":"upstream rejected","type":"invalid_request_error"},"message":"fallback"}`,
			want: "upstream rejected",
		},
		{
			name: "several detail items are joined",
			body: `{"detail":[{"loc":["body","temperature"],"msg":"Input should be less than or equal to 1.5"},{"loc":["body","top_p"],"msg":"Input should be less than or equal to 1"}]}`,
			want: "temperature: Input should be less than or equal to 1.5; top_p: Input should be less than or equal to 1",
		},
		{
			name: "message object without a known member",
			body: `{"message":{"code":"unknown"}}`,
			want: "",
		},
		{
			name: "message null",
			body: `{"message":null}`,
			want: "",
		},
		{
			name: "error string",
			body: `{"error":"bad gateway"}`,
			want: "bad gateway",
		},
		{
			name: "plain msg fallback",
			body: `{"msg":"quota exhausted"}`,
			want: "quota exhausted",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, decodeGeneralError(t, test.body).ToMessage())
		})
	}
}

func TestGeneralErrorResponseTryToOpenAIErrorStillReadsStringMessage(t *testing.T) {
	response := decodeGeneralError(t, `{"error":{"message":"upstream rejected","type":"invalid_request_error"}}`)
	openAIError := response.TryToOpenAIError()
	require.NotNil(t, openAIError)
	assert.Equal(t, "upstream rejected", openAIError.Message)

	assert.Nil(t, decodeGeneralError(t, `{"error":"bad gateway"}`).TryToOpenAIError())
}
