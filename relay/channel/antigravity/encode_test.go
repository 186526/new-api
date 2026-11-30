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
	regexp.MustCompile(`("requestId":"agent/)[\da-f-]+/\d+/[\da-f-]+(/1")`),
	regexp.MustCompile(`("(?:cascade_id|root_cascade_id|trajectory_id|request_id)":")[\da-f-]{36}(-0)?"`),
	regexp.MustCompile(`("sessionId":")-?\d+"`),
}

func normalizeCaptureIdentity(body []byte) []byte {
	const zeroUUID = "00000000-0000-0000-0000-000000000000"
	body = captureVolatileFields[0].ReplaceAll(body, []byte("${1}"+zeroUUID+"/1700000000000/"+zeroUUID+"${2}"))
	body = captureVolatileFields[1].ReplaceAll(body, []byte("${1}"+zeroUUID+"${2}\""))
	return captureVolatileFields[2].ReplaceAll(body, []byte("${1}0\""))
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
