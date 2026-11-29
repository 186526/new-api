package aws

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An API key in "<api-key>|<region>" form is relayed by the AWS SDK with a
// bearer token, exactly like the AK/SK form is relayed with SigV4. The adaptor
// used to answer this key shape with a hand-built Converse URL and a
// "Bearer <api-key>|<region>" header, which paired an Anthropic Messages body
// with the Converse protocol.
func TestAwsAPIKeyModeRelaysThroughSDKOnTheModelEndpoint(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			info := newMantleTestInfo()
			info.ChannelOtherSettings.AwsApiType = ""
			info.ChannelOtherSettings.AwsKeyType = dto.AwsKeyTypeApiKey
			info.IsStream = stream
			info.ApiKey = "test-api-key|us-east-1"
			info.UpstreamModelName = "claude-3-5-sonnet-20240620"
			c := newAwsTestContext(httptest.NewRecorder(), context.Background())
			a := &Adaptor{}
			a.Init(info)

			requestURL, err := a.GetRequestURL(info)
			require.NoError(t, err)
			assert.Empty(t, requestURL, "InvokeModel builds its endpoint inside the SDK")

			response, err := a.DoRequest(c, info, strings.NewReader(`{"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
			require.NoError(t, err)
			assert.Nil(t, response)
			require.NotNil(t, a.AwsClient)

			var seen *http.Request
			capture := func(options *bedrockruntime.Options) {
				options.Retryer = aws.NopRetryer{}
				options.HTTPClient = awsHTTPClientFunc(func(request *http.Request) (*http.Response, error) {
					seen = request
					return nil, errors.New("captured")
				})
			}
			action := "invoke"
			if stream {
				action = "invoke-with-response-stream"
				input, ok := a.AwsReq.(*bedrockruntime.InvokeModelWithResponseStreamInput)
				require.True(t, ok)
				_, _ = a.AwsClient.InvokeModelWithResponseStream(context.Background(), input, capture)
			} else {
				input, ok := a.AwsReq.(*bedrockruntime.InvokeModelInput)
				require.True(t, ok)
				_, _ = a.AwsClient.InvokeModel(context.Background(), input, capture)
			}

			require.NotNil(t, seen)
			assert.Equal(t, "bedrock-runtime.us-east-1.amazonaws.com", seen.URL.Host)
			assert.Equal(t, "/model/us."+awsTestModel+"/"+action, seen.URL.Path)
			assert.NotContains(t, seen.URL.Path, "converse")
			assert.Equal(t, "Bearer test-api-key", seen.Header.Get("Authorization"))
		})
	}
}

// The legacy hand-built endpoint never reached the wire, so its reversed
// Sprintf arguments were never observable as a request. Pin the removal itself:
// the adaptor answers every key type with the SDK path and no endpoint string.
func TestAwsInvokeModelHasNoHandBuiltEndpoint(t *testing.T) {
	for _, keyType := range []dto.AwsKeyType{dto.AwsKeyTypeApiKey, dto.AwsKeyTypeAKSK, ""} {
		t.Run(string(keyType), func(t *testing.T) {
			info := newMantleTestInfo()
			info.ChannelOtherSettings.AwsApiType = ""
			info.ChannelOtherSettings.AwsKeyType = keyType
			info.ApiKey = "test-api-key|us-east-1"

			endpoint, err := (&Adaptor{}).GetRequestURL(info)
			require.NoError(t, err)
			assert.Empty(t, endpoint)
		})
	}
}
