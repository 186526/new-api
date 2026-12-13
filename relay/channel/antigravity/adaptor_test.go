package antigravity

import (
	"io"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildRequestBodySplitsCascadeAndTrajectory(t *testing.T) {
	request := &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{
		{Role: "user", Parts: []dto.GeminiPart{{Text: "hello"}}},
	}}
	seed := requestSeed{channelID: 7, clientTokenID: 11, fingerprint: "hello"}
	body, err := buildRequestBody("claude-sonnet-5-5-high", "project-123", request, requestOptions{seed: seed})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		RequestID string `json:"requestId"`
		Request   struct {
			SessionID string            `json:"sessionId"`
			Labels    map[string]string `json:"labels"`
		} `json:"request"`
	}
	if err := common.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(envelope.RequestID, "/")
	if len(parts) != 5 || parts[0] != "agent" || parts[4] != "1" || len(parts[1]) != 36 || len(parts[2]) != 13 || len(parts[3]) != 36 {
		t.Fatalf("unexpected requestId: %q", envelope.RequestID)
	}
	if parts[1] == parts[3] {
		t.Errorf("cascade and trajectory share one UUID: %q", envelope.RequestID)
	}
	labels := envelope.Request.Labels
	if labels["cascade_id"] != parts[1] || labels["root_cascade_id"] != parts[1] {
		t.Errorf("cascade labels = %q/%q, want %q", labels["cascade_id"], labels["root_cascade_id"], parts[1])
	}
	if labels["trajectory_id"] != parts[3] {
		t.Errorf("trajectory_id = %q, want %q", labels["trajectory_id"], parts[3])
	}
	if labels["request_id"] != parts[3]+"-0" {
		t.Errorf("request_id = %q, want %q", labels["request_id"], parts[3]+"-0")
	}
	if labels["last_step_index"] != "0" {
		t.Errorf("last_step_index = %q, want 0", labels["last_step_index"])
	}
	if labels["used_claude"] != "true" || labels["used_non_gemini_model"] != "true" {
		t.Errorf("unexpected agent labels: %+v", labels)
	}
	if envelope.Request.SessionID != sessionID(parts[1]) {
		t.Errorf("sessionId = %q, want FNV1a64(cascade_id) = %q", envelope.Request.SessionID, sessionID(parts[1]))
	}
}

// A retry of one turn re-sends the same conversation: the cascade and the step
// number are the retry-stable parts of the identity, the trajectory is what
// changes between two transmissions. The encoder derives all of them from the
// inbound request, so no stored state participates.
func TestRetryReusesCascadeAndRenewsTrajectory(t *testing.T) {
	conversation := &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{
		{Role: "user", Parts: []dto.GeminiPart{{Text: "open the pod bay doors"}}},
		{Role: "model", Parts: []dto.GeminiPart{{Text: "I cannot do that"}}},
		{Role: "user", Parts: []dto.GeminiPart{{Text: "retry please"}}},
	}}
	seed := requestSeed{channelID: 7, clientTokenID: 11, fingerprint: conversationFingerprint(conversation)}
	first, err := buildRequestBody("gemini-4-neon-medium", "project", conversation, requestOptions{seed: seed})
	if err != nil {
		t.Fatal(err)
	}
	retry, err := buildRequestBody("gemini-4-neon-medium", "project", conversation, requestOptions{seed: seed})
	if err != nil {
		t.Fatal(err)
	}

	firstID := identityFromBody(t, first)
	retryID := identityFromBody(t, retry)
	if firstID.cascade != retryID.cascade {
		t.Errorf("retry cascade = %q, want the first transmission's %q", retryID.cascade, firstID.cascade)
	}
	if firstID.rootCascade != firstID.cascade {
		t.Errorf("root_cascade_id = %q, want the cascade %q", firstID.rootCascade, firstID.cascade)
	}
	if retryID.cascade != retryID.rootCascade {
		t.Errorf("retry root_cascade_id = %q, want the cascade %q", retryID.rootCascade, retryID.cascade)
	}
	if firstID.trajectory == retryID.trajectory {
		t.Errorf("retry reused the trajectory %q", firstID.trajectory)
	}
	if retryID.requestID != retryID.trajectory+"-0" {
		t.Errorf("retry request_id = %q, want %q", retryID.requestID, retryID.trajectory+"-0")
	}
	if firstID.stepIndex != "2" || retryID.stepIndex != "2" {
		t.Errorf("last_step_index = %q/%q, want 2 for three contents", firstID.stepIndex, retryID.stepIndex)
	}
	if retryID.sessionID != sessionID(retryID.cascade) || firstID.sessionID != retryID.sessionID {
		t.Errorf("sessionId = %q/%q, want FNV1a64(%q) = %q", firstID.sessionID, retryID.sessionID, firstID.cascade, sessionID(firstID.cascade))
	}
}

type bodyIdentity struct {
	cascade, rootCascade, trajectory, requestID, stepIndex, sessionID string
}

func identityFromBody(t *testing.T, body []byte) bodyIdentity {
	t.Helper()
	var envelope struct {
		Request struct {
			SessionID string            `json:"sessionId"`
			Labels    map[string]string `json:"labels"`
		} `json:"request"`
	}
	if err := common.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	labels := envelope.Request.Labels
	return bodyIdentity{
		cascade:     labels["cascade_id"],
		rootCascade: labels["root_cascade_id"],
		trajectory:  labels["trajectory_id"],
		requestID:   labels["request_id"],
		stepIndex:   labels["last_step_index"],
		sessionID:   envelope.Request.SessionID,
	}
}

// The cascade is a pure function of the inbound conversation: two turns of the
// same conversation derive the same value, and a different client API key
// derives a different one.
func TestCascadeDerivationIsStableAndScoped(t *testing.T) {
	turn := func(text string) *dto.GeminiChatRequest {
		return &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{
			{Role: "user", Parts: []dto.GeminiPart{{Text: "hello"}}},
			{Role: "model", Parts: []dto.GeminiPart{{Text: text}}},
			{Role: "user", Parts: []dto.GeminiPart{{Text: "again"}}},
		}}
	}
	seed := requestSeed{channelID: 7, clientTokenID: 11, fingerprint: conversationFingerprint(turn("first"))}
	first := newRequestIdentity("gemini-4-neon-high", turn("first"), seed)
	second := newRequestIdentity("gemini-4-neon-high", turn("second"), requestSeed{channelID: 7, clientTokenID: 11, fingerprint: conversationFingerprint(turn("second"))})

	if first.cascadeID != second.cascadeID {
		t.Errorf("cascade changed across turns: %q != %q", first.cascadeID, second.cascadeID)
	}
	if first.trajectoryID == second.trajectoryID {
		t.Errorf("trajectory reused across turns: %q", first.trajectoryID)
	}
	if first.stepCount != 2 || second.stepCount != 2 {
		t.Errorf("stepCount = %d/%d, want 2 (three contents minus one)", first.stepCount, second.stepCount)
	}
	otherKey := seed
	otherKey.clientTokenID = 12
	if otherKey.cascadeID() == seed.cascadeID() {
		t.Errorf("different client token ids share a cascade: %q", seed.cascadeID())
	}
	otherChannel := seed
	otherChannel.channelID = 8
	if otherChannel.cascadeID() == seed.cascadeID() {
		t.Errorf("different channel ids share a cascade: %q", seed.cascadeID())
	}
}

// A stream attempt holds the heartbeat back for its look-ahead, and the next
// attempt must not inherit that hold. The adaptor's own Init is what sets it,
// so the test drives a real Init and then the per-attempt reset the retry path
// calls (relay/common/relay_info.go:343).
func TestInitHoldsTheHeartbeatPerAttemptOnly(t *testing.T) {
	_, c, _, info, _ := newStreamResponse(t, io.NopCloser(strings.NewReader("data: [DONE]\n\n")))

	(&Adaptor{}).Init(info)
	require.True(t, info.IsStream)
	require.True(t, info.DisablePing, "the adaptor holds the heartbeat back for the look-ahead")

	info.InitChannelMeta(c)
	assert.False(t, info.DisablePing, "the next attempt starts with its own heartbeat")

	(&Adaptor{}).Init(info)
	require.True(t, info.DisablePing, "the next attempt holds it back for its own look-ahead")
	info.InitChannelMeta(c)
	assert.False(t, info.DisablePing, "and that hold stays with that attempt too")
}

func TestInboundStepCountFloorsAtZero(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contents []dto.GeminiChatContent
		want     int
	}{
		{"nil request", nil, 0},
		{"empty contents", []dto.GeminiChatContent{}, 0},
		{"single turn", []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hi"}}}}, 0},
		{"three turns", []dto.GeminiChatContent{{}, {}, {}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.contents == nil {
				if got := inboundStepCount(nil); got != tc.want {
					t.Fatalf("inboundStepCount(nil) = %d, want %d", got, tc.want)
				}
				return
			}
			request := &dto.GeminiChatRequest{Contents: tc.contents}
			if got := inboundStepCount(request); got != tc.want {
				t.Fatalf("inboundStepCount = %d, want %d", got, tc.want)
			}
		})
	}
}

const streamFixture = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}],"modelVersion":"gemini-4-argon-high"},"traceId":"t1"}

data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"lo"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}},"traceId":"t2"}

`

func TestUnwrapResponseBodyMergesFrames(t *testing.T) {
	merged, err := unwrapResponseBody([]byte(streamFixture))
	if err != nil {
		t.Fatalf("unwrapResponseBody returned error: %v", err)
	}

	var payload struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount int `json:"promptTokenCount"`
		} `json:"usageMetadata"`
		ModelVersion string `json:"modelVersion"`
	}
	if err := common.Unmarshal(merged, &payload); err != nil {
		t.Fatalf("merged body is not valid json: %v", err)
	}
	if len(payload.Candidates) != 1 {
		t.Fatalf("candidates = %d, want 1", len(payload.Candidates))
	}
	if got := payload.Candidates[0].Content.Parts; len(got) != 1 || got[0].Text != "Hello" {
		t.Errorf("parts = %+v, want a single text part \"Hello\"", got)
	}
	if got := payload.Candidates[0].FinishReason; got != "STOP" {
		t.Errorf("finishReason = %q, want STOP", got)
	}
	if got := payload.UsageMetadata.PromptTokenCount; got != 3 {
		t.Errorf("promptTokenCount = %d, want 3", got)
	}
	if got := payload.ModelVersion; got != "gemini-4-argon-high" {
		t.Errorf("modelVersion = %q, want gemini-4-argon-high", got)
	}
}

func TestUnwrapResponseBodyKeepsThoughtParts(t *testing.T) {
	body := `data: {"response":{"candidates":[{"content":{"parts":[{"text":"think","thought":true},{"text":"a"}]}}]}}

data: {"response":{"candidates":[{"content":{"parts":[{"text":"-more","thought":true},{"text":"b"}]},"finishReason":"STOP"}]}}

`
	merged, err := unwrapResponseBody([]byte(body))
	if err != nil {
		t.Fatalf("unwrapResponseBody returned error: %v", err)
	}
	var payload struct {
		Candidates []struct {
			Content struct {
				Parts []map[string]any `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := common.Unmarshal(merged, &payload); err != nil {
		t.Fatalf("merged body is not valid json: %v", err)
	}
	parts := payload.Candidates[0].Content.Parts
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want 2 (one thought part and one text part)", len(parts))
	}
	if thought, _ := parts[0]["thought"].(bool); !thought || parts[0]["text"] != "think-more" {
		t.Errorf("thought part = %+v, want merged thought text", parts[0])
	}
	if parts[1]["text"] != "ab" {
		t.Errorf("text part = %+v, want merged text \"ab\"", parts[1])
	}
}

func TestUnwrapResponseBodyReportsUpstreamError(t *testing.T) {
	_, err := unwrapResponseBody([]byte(`data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}`))
	if err == nil {
		t.Fatal("want an error for an upstream error frame")
	}
	if !strings.Contains(err.Error(), "quota exhausted") {
		t.Errorf("error = %v, want it to carry the upstream message", err)
	}
}

func TestUnwrapReaderRewritesEnvelope(t *testing.T) {
	body := io.NopCloser(strings.NewReader(streamFixture + "data: [DONE]\n\n"))
	reader := newUnwrapReader(body, nil)

	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading unwrapped stream failed: %v", err)
	}
	text := string(output)
	if strings.Contains(text, `"response"`) {
		t.Errorf("unwrapped stream still contains the response envelope:\n%s", text)
	}
	if !strings.Contains(text, `"parts":[{"text":"Hel"}]`) {
		t.Errorf("unwrapped stream is missing the first frame:\n%s", text)
	}
	if !strings.Contains(text, "data: [DONE]") {
		t.Errorf("unwrapped stream is missing the done marker:\n%s", text)
	}
	if err := reader.Close(); err != nil {
		t.Errorf("Close returned error: %v", err)
	}
}

// An evicted image can become the first text part of an image-only opening turn.
// Request preprocessing carries the opening text it read from the body the
// client sent, and the seed must use that value: deriving it from the rewritten
// request would move the conversation to a new cascade, which the upstream reads
// as a new session and loses its prompt cache over.
func TestCarriedFingerprintKeepsTheCascadeAcrossEviction(t *testing.T) {
	original := &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{
		{Role: "user", Parts: []dto.GeminiPart{{InlineData: &dto.GeminiInlineData{MimeType: "image/png", Data: "aW1hZ2U="}}}},
	}}
	evicted := &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{
		{Role: "user", Parts: []dto.GeminiPart{
			{Text: "（这里的图片已被压缩，请重新读取）"},
			{Text: "follow up"},
		}},
	}}
	carried := ""
	info := &relaycommon.RelayInfo{ConversationFingerprint: &carried}

	if got := carriedFingerprint(info, evicted); got != "" {
		t.Fatalf("carried fingerprint = %q, want the empty opening text of the client's body", got)
	}
	if got := carriedFingerprint(&relaycommon.RelayInfo{}, evicted); got != "（这里的图片已被压缩，请重新读取）" {
		t.Fatalf("without a carried value the rewritten body reads %q, which is why it must be carried", got)
	}

	seed := requestSeed{channelID: 7, clientTokenID: 11, fingerprint: conversationFingerprint(original)}
	if got := (requestSeed{channelID: 7, clientTokenID: 11, fingerprint: carriedFingerprint(info, evicted)}).cascadeID(); got != seed.cascadeID() {
		t.Fatalf("cascade after eviction = %q, want the conversation's %q", got, seed.cascadeID())
	}
}
