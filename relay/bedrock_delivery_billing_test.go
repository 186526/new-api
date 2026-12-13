package relay

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay/channel/aws"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream/eventstreamapi"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// awsInvocationStreamClient answers every request with the given Bedrock events
// encoded as one invocation stream.
func awsInvocationStreamClient(events []string) *bedrockruntime.Client {
	return bedrockruntime.New(bedrockruntime.Options{
		Region:       "us-east-1",
		BaseEndpoint: awsStringPointer("https://bedrock.test"),
		Credentials:  sdkaws.NewCredentialsCache(credentials.NewStaticCredentialsProvider("access-key", "secret-key", "")),
		Retryer:      sdkaws.NopRetryer{},
		HTTPClient: awsRoundTripper(func(request *http.Request) (*http.Response, error) {
			var body bytes.Buffer
			for _, event := range events {
				payload, err := common.Marshal(struct {
					Bytes []byte `json:"bytes"`
				}{Bytes: []byte(event)})
				if err != nil {
					return nil, err
				}
				if err := eventstream.NewEncoder().Encode(&body, eventstream.Message{
					Headers: eventstream.Headers{
						{Name: eventstreamapi.MessageTypeHeader, Value: eventstream.StringValue(eventstreamapi.EventMessageType)},
						{Name: eventstreamapi.EventTypeHeader, Value: eventstream.StringValue("chunk")},
						{Name: eventstreamapi.ContentTypeHeader, Value: eventstream.StringValue("application/json")},
					},
					Payload: payload,
				}); err != nil {
					return nil, err
				}
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header: http.Header{
					"Content-Type":                []string{"application/vnd.amazon.eventstream"},
					"X-Amzn-Bedrock-Content-Type": []string{"application/json"},
				},
				Body:    io.NopCloser(bytes.NewReader(body.Bytes())),
				Request: request,
			}, nil
		}),
	})
}

type awsRoundTripper func(*http.Request) (*http.Response, error)

func (f awsRoundTripper) Do(request *http.Request) (*http.Response, error) { return f(request) }

func awsStringPointer(value string) *string { return &value }

const awsBillingTestModel = "anthropic.claude-3-5-sonnet-20240620-v1:0"

// bedrocksDeliveryEvents is a healthy Bedrock Claude stream: the events before
// the typed terminal, then message_stop, then optionally an error event the
// upstream sent after it.
func bedrockDeliveryEvents(extra ...string) []string {
	events := []string{
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the whole answer"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
	}
	return append(events, extra...)
}

// runBedrockBilling drives the Bedrock adaptor the way the controller does —
// DoRequest then DoResponse — and then applies the controller's refund policy
// to whatever the handler returned.
func runBedrockBilling(t *testing.T, events []string) (*relaycommon.RelayInfo, *recordingBillingSettler, *dto.Usage, *types.NewAPIError) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	previousTimeout := common.RelayTimeout
	common.RelayTimeout = 0
	t.Cleanup(func() { common.RelayTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(context.Background())

	settler := &recordingBillingSettler{quota: 120}
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		RelayFormat: types.RelayFormatClaude,
		Billing:     settler,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: awsBillingTestModel,
			ApiKey:            "access-key|secret-key|us-east-1",
		},
	}
	info.SetEstimatePromptTokens(10)

	adaptor := &aws.Adaptor{AwsClient: awsInvocationStreamClient(events)}
	input := &bedrockruntime.InvokeModelWithResponseStreamInput{
		ModelId:     awsStringPointer(awsBillingTestModel),
		Body:        []byte(`{}`),
		Accept:      awsStringPointer("application/json"),
		ContentType: awsStringPointer("application/json"),
	}
	adaptor.AwsReq = input

	usageAny, apiErr := adaptor.DoResponse(c, &http.Response{StatusCode: http.StatusOK, Header: http.Header{}}, info)
	usage, _ := usageAny.(*dto.Usage)
	RefundFailedRequestBilling(c, info, apiErr)
	return info, settler, usage, apiErr
}

// TestAwsErrorEventAfterDeliveryIsNotRefunded pins the Bedrock lane's
// delivered-terminal decision at the level the money moves. The upstream sent
// message_stop, the client read it, and only then did an error event arrive.
// The refund policy has no delivered-terminal escape of its own (only a client
// cancellation is settled instead of refunded), so a non-nil error here refunds
// an answer the client already received. The Claude scanner lane answers this
// shape with Done; this lane must reach the same decision.
func TestAwsErrorEventAfterDeliveryIsNotRefunded(t *testing.T) {
	info, settler, usage, apiErr := runBedrockBilling(t, bedrockDeliveryEvents(
		`{"type":"error","error":{"type":"overloaded_error","message":"the upstream was busy"}}`,
	))

	require.Nil(t, apiErr, "a delivered answer must not be returned as a failure")
	assert.True(t, info.StreamStatus.DeliveredTerminal())
	assert.True(t, info.StreamStatus.Complete(), "the client received the answer")
	assert.False(t, settler.refunded, "a delivered answer is not refunded")
	assert.Positive(t, usage.TotalTokens, "the controller settles the usage the handler reported")
	assert.Equal(t, perfmetrics.OutcomeSuccess,
		perfmetrics.ClassifyRelayOutcome(context.Background(), info, apiErr),
		"the health sample of a delivered answer is a success")
}

// TestAwsErrorEventBeforeDeliveryIsRefunded is the counter-case of the same
// error event: it arrived after the stop_reason frame but before message_stop,
// so the typed terminal never reached the client and the request is refunded.
func TestAwsErrorEventBeforeDeliveryIsRefunded(t *testing.T) {
	events := []string{
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"error","error":{"type":"overloaded_error","message":"the upstream was busy"}}`,
	}
	info, settler, _, apiErr := runBedrockBilling(t, events)

	require.NotNil(t, apiErr, "an error before the terminal frame is the request's result")
	assert.False(t, info.StreamStatus.DeliveredTerminal())
	assert.True(t, settler.refunded, "a stream cut short is refunded")
}

// TestAwsHealthyStreamIsNotRefunded keeps the ordinary case pinned: a stream
// that ends on its typed terminal is charged like any delivered answer.
func TestAwsHealthyStreamIsNotRefunded(t *testing.T) {
	info, settler, usage, apiErr := runBedrockBilling(t, bedrockDeliveryEvents())

	require.Nil(t, apiErr)
	assert.True(t, info.StreamStatus.Complete())
	assert.False(t, settler.refunded)
	assert.Positive(t, usage.TotalTokens)
}
