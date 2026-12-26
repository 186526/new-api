package mistral

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func TestConvertOpenAIRequestAttributesRequestToVibeAllowance(t *testing.T) {
	metadata := requestMetadata(t, convertedWithSelectedKey(t, vibeRelayInfo("mstrl_vibe_key")))
	if got := metadata["call_source"]; got != "vibe_code" {
		t.Errorf("call_source = %v, want %q", got, "vibe_code")
	}
	if got := metadata["call_type"]; got != "main_call" {
		t.Errorf("call_type = %v, want %q", got, "main_call")
	}
}

func TestConvertOpenAIRequestKeepsClientMetadata(t *testing.T) {
	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, vibeRelayInfo("mstrl_vibe_key"), &dto.GeneralOpenAIRequest{
		Model:    "deepseek-v4.1-flash",
		Messages: []dto.Message{{Role: "user", Content: "hello"}},
		Metadata: json.RawMessage(`{"call_source":"api","trace":"abc"}`),
	})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v", err)
	}
	metadata := requestMetadata(t, converted)
	if _, found := metadata["call_source"]; found {
		t.Error("API request retained a ledger tag")
	}
	if got := metadata["trace"]; got != "abc" {
		t.Errorf("trace = %v, want %q", got, "abc")
	}
}

// A metadata that is not a JSON object is a client error and must answer 400
// with SkipRetry, as it did before the sanitizer existed: a bare type error
// would fall through to the 500 default and let a client drag the relay into its
// 5xx retry path. A null metadata is not an object either but is legal, and is
// dropped.
func TestConvertOpenAIRequestRejectsMalformedMetadata(t *testing.T) {
	for name, metadata := range map[string]string{
		"array":   `[1]`,
		"string":  `"not an object"`,
		"number":  `42`,
		"boolean": `true`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := (&Adaptor{}).ConvertOpenAIRequest(nil, vibeRelayInfo("mstrl_vibe_key"), &dto.GeneralOpenAIRequest{
				Model:    "deepseek-v4.1-flash",
				Messages: []dto.Message{{Role: "user", Content: "hello"}},
				Metadata: json.RawMessage(metadata),
			})
			if err == nil {
				t.Fatalf("ConvertOpenAIRequest() accepted metadata that is not an object: %s", metadata)
			}
			var apiErr *types.NewAPIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error = %v (%T), want the API error the relay answers with", err, err)
			}
			if apiErr.StatusCode != http.StatusBadRequest {
				t.Errorf("StatusCode = %d, want %d for metadata %s", apiErr.StatusCode, http.StatusBadRequest, metadata)
			}
			if !types.IsSkipRetryError(apiErr) {
				t.Errorf("SkipRetry = false, want true for metadata %s", metadata)
			}
		})
	}
}

func TestThirdPartyRequestDoesNotAcquireVibeIdentity(t *testing.T) {
	for _, ledger := range []string{"auto", "api"} {
		ctx := clientBodyForTest(t, `{"messages":[{"role":"user","content":"ping"}],"metadata":{"trace":"kept","call_source":"vibe_code","call_type":"main_call"}}`)
		ctx.Request.Header.Set("User-Agent", "third-party/1.0")
		info := vibeRelayInfo("mstrl_plan_key")
		info.ChannelSetting.MistralBillingLedger = ledger
		wire, err := (&Adaptor{}).ConvertOpenAIRequest(ctx, info, &dto.GeneralOpenAIRequest{Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if metadata := requestMetadata(t, wire); len(metadata) != 1 || metadata["trace"] != "kept" {
			t.Errorf("ledger %q metadata = %v", ledger, metadata)
		}
	}
}

func TestConvertOpenAIRequestDropsANullMetadata(t *testing.T) {
	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, vibeRelayInfo("mstrl_vibe_key"), &dto.GeneralOpenAIRequest{
		Model:    "deepseek-v4.1-flash",
		Messages: []dto.Message{{Role: "user", Content: "hello"}},
		Metadata: json.RawMessage(`null`),
	})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v, want a null metadata to be dropped", err)
	}
	if _, exists := bodyMembers(t, converted)["metadata"]; exists {
		t.Error("null metadata created a Vibe identity without a client")
	}
}

// The key's shape does not decide attribution, so a key that does not carry the
// plan prefix is tagged when its channel draws from the Vibe allowance.
func TestConvertOpenAIRequestAttributesRequestsWhateverTheKeyShape(t *testing.T) {
	converted, err := (&Adaptor{}).ConvertOpenAIRequest(profileContextForTest(t, ""), vibeRelayInfo("plainMistralKey"), &dto.GeneralOpenAIRequest{
		Model:    "mistral-large-latest",
		Messages: []dto.Message{{Role: "user", Content: "hello"}},
		Metadata: json.RawMessage(`{"trace":"abc"}`),
	})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v", err)
	}
	metadata := requestMetadata(t, converted)
	if metadata["call_source"] != mistralVibeCallSource || metadata["call_type"] != mistralVibeCallType {
		t.Errorf("metadata = %v, want both Vibe tags", metadata)
	}
	if metadata["trace"] != "abc" {
		t.Errorf("metadata[trace] = %q, want the client's own member kept", metadata["trace"])
	}
}

// A channel pinned to the API ledger cleans the client's metadata without
// tagging it, whatever shape the key has.
func TestConvertOpenAIRequestCleansTheMetadataWithoutTaggingOnTheAPILedger(t *testing.T) {
	body := `{"model":"mistral-large-latest","messages":[{"role":"user","content":"hello"}],"metadata":{"trace":7,"empty":""}}`
	info := vibeRelayInfo("mstrl_studio_key")
	info.ChannelSetting.MistralBillingLedger = "api"

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(clientBodyForTest(t, body), info, &dto.GeneralOpenAIRequest{
		Model:    "mistral-large-latest",
		Metadata: json.RawMessage(`{"trace":7,"empty":""}`),
	})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v", err)
	}
	metadata := requestMetadata(t, converted)
	if len(metadata) != 1 || metadata["trace"] != "7" {
		t.Errorf("metadata = %v, want only the cleaned trace and no tag", metadata)
	}
}

func vibeRelayInfo(apiKey string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: apiKey}}
}

func TestConvertOpenAIRequestSkipsAttributionWhenTheChannelDisablesIt(t *testing.T) {
	off := false
	info := vibeRelayInfo("mstrl_vibe_key")
	info.ChannelSetting.MistralVibeAttribution = &off

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, &dto.GeneralOpenAIRequest{
		Model:    "deepseek-v4.1-flash",
		Messages: []dto.Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v", err)
	}
	members := bodyMembers(t, converted)
	if metadata, ok := members["metadata"]; ok {
		t.Errorf("metadata = %s, want none for a channel that keeps the API allowance", metadata)
	}
}

// Mistral answers 422 to the whole request as soon as one metadata value is not
// a non-empty string, so a body the client fills with numbers, booleans and
// objects must reach the upstream as strings.
func TestConvertOpenAIRequestCleansADirtyBodyMetadata(t *testing.T) {
	body := `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hello"}],"metadata":{"trace":42,"streaming":true,"empty":"","gone":null}}`

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(profileContextForTest(t, body), vibeRelayInfo("mstrl_vibe_key"), &dto.GeneralOpenAIRequest{
		Model:    "deepseek-v4.1-flash",
		Messages: []dto.Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v", err)
	}

	metadata := requestMetadata(t, converted)
	for key, want := range map[string]string{
		"trace":       "42",
		"streaming":   "true",
		"call_source": "vibe_code",
		"call_type":   "main_call",
	} {
		if got := metadata[key]; got != want {
			t.Errorf("metadata[%q] = %v, want %q", key, got, want)
		}
	}
	if _, ok := metadata["empty"]; ok {
		t.Errorf("metadata = %v, want the empty string member dropped", metadata)
	}
	if _, ok := metadata["gone"]; ok {
		t.Errorf("metadata = %v, want the null member dropped", metadata)
	}
	if got := metadata["host_kind"]; got != "local" {
		t.Errorf("host_kind = %v, want the Vibe picture's %q", got, "local")
	}
}

func TestApplyVibeAttributionTurnsMetadataValuesIntoStrings(t *testing.T) {
	cases := []struct {
		name     string
		metadata string
		key      string
		want     string
	}{
		{"number", `{"n":42}`, "n", "42"},
		{"number keeps every digit", `{"n":1234567890123456789}`, "n", "1234567890123456789"},
		{"fraction", `{"n":0.25}`, "n", "0.25"},
		{"boolean", `{"b":true}`, "b", "true"},
		{"object keeps its members", `{"o":{"k":"v","n":1}}`, "o", `{"k":"v","n":1}`},
		{"array", `{"a":[1,"two"]}`, "a", `[1,"two"]`},
		{"string", `{"s":"kept"}`, "s", "kept"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			converted, err := ApplyVibeAttribution(&dto.GeneralOpenAIRequest{Metadata: json.RawMessage(tc.metadata)}, false)
			if err != nil {
				t.Fatalf("ApplyVibeAttribution() error: %v", err)
			}
			metadata := metadataOfRequest(t, converted)
			if got := metadata[tc.key]; got != tc.want {
				t.Errorf("metadata[%q] = %q, want %q", tc.key, got, tc.want)
			}
			if len(metadata) != 1 {
				t.Errorf("metadata = %v, want the single member %q", metadata, tc.key)
			}
		})
	}
}

func TestApplyVibeAttributionDropsMetadataNothingSurvivesOf(t *testing.T) {
	for name, metadata := range map[string]string{
		"null":            `{"a":null}`,
		"empty string":    `{"a":""}`,
		"empty object":    `{}`,
		"nothing legal":   `{"a":null,"b":""}`,
		"absent metadata": ``,
	} {
		t.Run(name, func(t *testing.T) {
			converted, err := ApplyVibeAttribution(&dto.GeneralOpenAIRequest{Metadata: json.RawMessage(metadata)}, false)
			if err != nil {
				t.Fatalf("ApplyVibeAttribution() error: %v", err)
			}
			if converted.Metadata != nil {
				t.Errorf("metadata = %s, want none", converted.Metadata)
			}
		})
	}
}

func TestApplyVibeAttributionWritesOnlyTheTagsWhenNothingSurvives(t *testing.T) {
	converted, err := ApplyVibeAttribution(&dto.GeneralOpenAIRequest{Metadata: json.RawMessage(`{"a":null,"b":""}`)}, true)
	if err != nil {
		t.Fatalf("ApplyVibeAttribution() error: %v", err)
	}
	metadata := metadataOfRequest(t, converted)
	want := map[string]string{"call_source": "vibe_code", "call_type": "main_call"}
	if len(metadata) != len(want) {
		t.Fatalf("metadata = %v, want only the two tags", metadata)
	}
	for key, value := range want {
		if metadata[key] != value {
			t.Errorf("metadata[%q] = %q, want %q", key, metadata[key], value)
		}
	}
}

// A tag whose value Mistral would reject must not be forwarded as it stands: the
// upstream reads the presence of the key, so a legal value replaces the illegal
// one and the request keeps the Vibe allowance.
func TestApplyVibeAttributionReplacesAnIllegalTagValue(t *testing.T) {
	for name, metadata := range map[string]string{
		"empty string": `{"call_source":"","call_type":""}`,
		"null":         `{"call_source":null,"call_type":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			converted, err := ApplyVibeAttribution(&dto.GeneralOpenAIRequest{Metadata: json.RawMessage(metadata)}, true)
			if err != nil {
				t.Fatalf("ApplyVibeAttribution() error: %v", err)
			}
			got := metadataOfRequest(t, converted)
			if got["call_source"] != "vibe_code" {
				t.Errorf("call_source = %q, want %q", got["call_source"], "vibe_code")
			}
			if got["call_type"] != "main_call" {
				t.Errorf("call_type = %q, want %q", got["call_type"], "main_call")
			}
		})
	}
}

func TestApplyVibeAttributionKeepsALegalTagValue(t *testing.T) {
	converted, err := ApplyVibeAttribution(&dto.GeneralOpenAIRequest{Metadata: json.RawMessage(`{"call_source":"api"}`)}, true)
	if err != nil {
		t.Fatalf("ApplyVibeAttribution() error: %v", err)
	}
	metadata := metadataOfRequest(t, converted)
	if got := metadata["call_source"]; got != "api" {
		t.Errorf("call_source = %q, want the client's %q", got, "api")
	}
	if got := metadata["call_type"]; got != "main_call" {
		t.Errorf("call_type = %q, want the tag %q", got, "main_call")
	}
}

func TestApplyVibeAttributionLeavesAnUntaggedRequestWithoutMetadata(t *testing.T) {
	converted, err := ApplyVibeAttribution(&dto.GeneralOpenAIRequest{Metadata: json.RawMessage(`{"trace":"abc"}`)}, false)
	if err != nil {
		t.Fatalf("ApplyVibeAttribution() error: %v", err)
	}
	metadata := metadataOfRequest(t, converted)
	if len(metadata) != 1 || metadata["trace"] != "abc" {
		t.Errorf("metadata = %v, want only the client's trace", metadata)
	}
}

func TestApplyVibeAttributionRejectsMetadataThatIsNotAnObject(t *testing.T) {
	_, err := ApplyVibeAttribution(&dto.GeneralOpenAIRequest{Metadata: json.RawMessage(`[1,2]`)}, true)
	if err == nil {
		t.Fatal("ApplyVibeAttribution() accepted metadata that is not an object")
	}
}

func TestApplyVibeAttributionLeavesANilRequestAlone(t *testing.T) {
	converted, err := ApplyVibeAttribution(nil, true)
	if err != nil {
		t.Fatalf("ApplyVibeAttribution(nil) error: %v", err)
	}
	if converted != nil {
		t.Errorf("ApplyVibeAttribution(nil) = %v, want nil", converted)
	}
}

func TestTagsVibeAllowance(t *testing.T) {
	off := false
	disabled := vibeRelayInfo("mstrl_vibe_key")
	disabled.ChannelSetting.MistralVibeAttribution = &off

	for name, tc := range map[string]struct {
		info *relaycommon.RelayInfo
		want bool
	}{
		"vibe plan key":              {vibeRelayInfo("mstrl_vibe_key"), true},
		"key of any shape":           {vibeRelayInfo("plainMistralKey"), true},
		"channel turned the tag off": {disabled, false},
		"no relay info":              {nil, false},
		"no channel meta":            {&relaycommon.RelayInfo{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			ledger, err := clientBodyLedger(profileContextForTest(t, ""), tc.info)
			if err != nil {
				t.Fatal(err)
			}
			if got := ledger == bodyLedgerVibe; got != tc.want {
				t.Errorf("Vibe attribution = %v, want %v", got, tc.want)
			}
		})
	}
}

func metadataOfRequest(t *testing.T, request *dto.GeneralOpenAIRequest) map[string]string {
	t.Helper()
	if request == nil {
		t.Fatal("request = nil, want the converted request")
	}
	var metadata map[string]string
	if err := json.Unmarshal(request.Metadata, &metadata); err != nil {
		t.Fatalf("metadata %s is not a JSON object of strings: %v", request.Metadata, err)
	}
	return metadata
}

// selectedKeyBody carries the body a client sends alongside its key, so the
// attribution is asserted on the body the conversion forwards.
const selectedKeyBody = `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hello"}],"prompt_cache_key":"a1b2c3","seed":42}`

func convertedWithSelectedKey(t *testing.T, info *relaycommon.RelayInfo) []byte {
	t.Helper()
	converted, err := (&Adaptor{}).ConvertOpenAIRequest(profileContextForTest(t, selectedKeyBody), info, &dto.GeneralOpenAIRequest{
		Model:    "deepseek-v4.1-flash",
		Messages: []dto.Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v", err)
	}
	body, ok := converted.([]byte)
	if !ok {
		t.Fatalf("converted request is %T, want the forwarded body", converted)
	}
	return body
}

func bodyMembers(t *testing.T, converted any) map[string]json.RawMessage {
	t.Helper()
	body, ok := converted.([]byte)
	if !ok {
		t.Fatalf("converted request is %T, want the forwarded body", converted)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(body, &members); err != nil {
		t.Fatalf("converted body %s is not a JSON object: %v", body, err)
	}
	return members
}

func requestMetadata(t *testing.T, converted any) map[string]any {
	t.Helper()
	members := bodyMembers(t, converted)
	var metadata map[string]any
	if err := json.Unmarshal(members["metadata"], &metadata); err != nil {
		t.Fatalf("metadata %s is not a JSON object: %v", members["metadata"], err)
	}
	return metadata
}
