package antigravity

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/google/uuid"
)

func TestAGYMediumCaptureBytes(t *testing.T) {
	// The checked-in sample uses synthetic content; an original body file
	// can be supplied for a full replay without adding it to the repository.
	path := os.Getenv("AGY_CAPTURE_BODY_FILE")
	if path == "" {
		path = "testdata/agy-1.5.19-neon-medium.json"
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var input struct {
		Model   string                `json:"model"`
		Project string                `json:"project"`
		Request dto.GeminiChatRequest `json:"request"`
	}
	if err := json.Unmarshal(want, &input); err != nil {
		t.Fatal(err)
	}
	got, err := buildRequestBody(input.Model, input.Project, &input.Request, requestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rawBytes := len(want)
	want = normalizeCaptureIdentity(want)
	got = normalizeCaptureIdentity(got)
	for index := 0; index < min(len(want), len(got)); index++ {
		if got[index] != want[index] {
			t.Fatalf("first differing byte: %d (got %d bytes, want %d bytes)", index, len(got), len(want))
		}
	}
	if len(got) != len(want) {
		t.Fatalf("first differing byte: %d (got %d bytes, want %d bytes)", min(len(got), len(want)), len(got), len(want))
	}
	t.Logf("raw capture: %d bytes; normalized capture: %d bytes; normalized relay: %d bytes; equal", rawBytes, len(want), len(got))
}

var captureVolatileFields = []*regexp.Regexp{
	regexp.MustCompile(`("requestId":"agent/)[\da-f-]+/\d+/[\da-f-]+(/\d+")`),
	regexp.MustCompile(`("(?:cascade_id|root_cascade_id|trajectory_id|request_id)":")[\da-f-]{36}(-0)?"`),
	regexp.MustCompile(`("sessionId":")-?\d+"`),
	regexp.MustCompile(`("last_step_index":")-?\d+"`),
}

func normalizeCaptureIdentity(body []byte) []byte {
	const zeroUUID = "00000000-0000-0000-0000-000000000000"
	body = captureVolatileFields[0].ReplaceAll(body, []byte("${1}"+zeroUUID+"/1700000000000/"+zeroUUID+"${2}"))
	body = captureVolatileFields[1].ReplaceAll(body, []byte("${1}"+zeroUUID+"${2}\""))
	body = captureVolatileFields[2].ReplaceAll(body, []byte("${1}0\""))
	return captureVolatileFields[3].ReplaceAll(body, []byte("${1}0\""))
}

// The sessionId is the cascade UUID's FNV-1a 64-bit hash read as a signed
// int64. Both pairs were verified digit by digit against agy captures.
func TestSessionIDHashesTheCascade(t *testing.T) {
	for _, tc := range []struct{ cascadeID, want string }{
		{"101d3c98-8188-4dbe-aaf9-29f8f576a185", "5797481502427949145"},
		{"bcf221ed-1b92-4814-b8a2-6ec99c7e9ec1", "-3944554982761744137"},
	} {
		if got := sessionID(tc.cascadeID); got != tc.want {
			t.Errorf("sessionID(%s) = %s, want %s", tc.cascadeID, got, tc.want)
		}
	}
}

// A cascade is derived only from the channel, the client key and the opening
// message, so the same inbound request derives the same cascade twice and a
// different key derives a different one. None of it needs stored state.
func TestCascadeUUIDv5Derivation(t *testing.T) {
	seed := requestSeed{channelID: 3, clientTokenID: 41, fingerprint: "open the pod bay doors"}
	if seed.name() != "antigravity/cascade/v1|3|41|open the pod bay doors" {
		t.Fatalf("seed name = %q", seed.name())
	}
	first := seed.cascadeID()
	if first != seed.cascadeID() {
		t.Fatalf("cascade is not deterministic: %q != %q", first, seed.cascadeID())
	}
	if _, err := uuid.Parse(first); err != nil {
		t.Fatalf("cascade %q is not a UUID: %v", first, err)
	}
	otherKey := requestSeed{channelID: 3, clientTokenID: 42, fingerprint: seed.fingerprint}
	if otherKey.cascadeID() == first {
		t.Errorf("different api_key_id derived the same cascade: %q", first)
	}
	otherChannel := requestSeed{channelID: 4, clientTokenID: 41, fingerprint: seed.fingerprint}
	if otherChannel.cascadeID() == first {
		t.Errorf("different channel_id derived the same cascade: %q", first)
	}
	otherFingerprint := requestSeed{channelID: 3, clientTokenID: 41, fingerprint: "different conversation"}
	if otherFingerprint.cascadeID() == first {
		t.Errorf("different opening message derived the same cascade: %q", first)
	}
	if seed.trajectoryID("one") == first {
		t.Errorf("trajectory and cascade share a derivation space: %q", first)
	}
	if seed.trajectoryID("one") == seed.trajectoryID("two") {
		t.Errorf("distinct nonces derived the same trajectory")
	}
}

func TestWireOptionsAndNumericTypes(t *testing.T) {
	var request dto.GeminiChatRequest
	input := `{"contents":[{"role":"user","parts":[{"text":"<>,&"}]}],"safetySettings":[{"category":"HARM_CATEGORY_HATE_SPEECH","threshold":"BLOCK_NONE"}],"generationConfig":{"temperature":0.7,"topP":0,"seed":7,"responseSchema":{"type":"ARRAY","minItems":1}}}`
	if err := json.Unmarshal([]byte(input), &request); err != nil {
		t.Fatal(err)
	}
	options := requestOptions{settings: dto.ChannelSettings{AntigravityForwardSafetySettings: true, AntigravityEnableCreditTypes: true}}
	body, err := buildRequestBody("gemini-4-neon-xhigh", "project", &request, options)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"text":"<>,&"`, `"thinkingLevel":"XHIGH"`, `"temperature":0.7`, `"topP":0`, `"seed":7`, `"minItems":"1"`, `"safetySettings":[{"category":"HARM_CATEGORY_HATE_SPEECH", "threshold":"BLOCK_NONE"}]`, `"enabledCreditTypes":["GOOGLE_ONE_AI"]`} {
		if !bytes.Contains(body, []byte(want)) {
			t.Errorf("want %s in %s", want, body)
		}
	}
	body, err = buildRequestBody("gemini-4-neon-low", "project", &request, requestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(`"thinkingLevel":"LOW"`)) || bytes.Contains(body, []byte(`"safetySettings"`)) || bytes.Contains(body, []byte(`"enabledCreditTypes"`)) {
		t.Errorf("unexpected default wire options: %s", body)
	}
	tooMany := uint(math.MaxInt32 + 1)
	request.GenerationConfig.MaxOutputTokens = &tooMany
	if _, err := buildRequestBody("gemini-4-neon-medium", "project", &request, options); err == nil || !strings.Contains(err.Error(), "maxOutputTokens") {
		t.Fatalf("want maxOutputTokens overflow error, got %v", err)
	}
}

func TestWireLeavesOrdinaryThoughtSignaturesToProtoJSON(t *testing.T) {
	var request dto.GeminiChatRequest
	if err := json.Unmarshal([]byte(`{"contents":[{"role":"model","parts":[{"text":"hello","thoughtSignature":"-_8"}]}]}`), &request); err != nil {
		t.Fatal(err)
	}
	body, err := buildRequestBody("gemini-4-neon-medium", "project", &request, requestOptions{configuredThoughtSignature: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(`"thoughtSignature":"+/8="`)) {
		t.Fatalf("ordinary signature was not encoded as protobuf bytes: %s", body)
	}
}
