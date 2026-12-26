package mistral

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// ledgerInfoForTest is a Mistral channel reached with a plan key. Its own
// registry entry is cleared before and after, so one test's failover cannot
// decide another's choice.
func ledgerInfoForTest(t *testing.T, channelID int, settings dto.ChannelSettings) *relaycommon.RelayInfo {
	t.Helper()
	t.Cleanup(func() { forgetLedgerForTest(channelID) })
	forgetLedgerForTest(channelID)
	return &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeMistral,
			ChannelId:      channelID,
			ApiKey:         "mstrl_plan_key",
			ChannelSetting: settings,
		},
	}
}

func forgetLedgerForTest(channelID int) {
	mistralLedgerStates.mu.Lock()
	defer mistralLedgerStates.mu.Unlock()
	delete(mistralLedgerStates.states, channelID)
}

// An auto channel starts on the Vibe allowance, which is the one a plan spends
// first.
func TestLedgerDrawnFromStartsAnAutoChannelOnTheVibeAllowance(t *testing.T) {
	info := ledgerInfoForTest(t, 4101, dto.ChannelSettings{})
	if got := LedgerDrawnFrom(info); got != dto.LedgerVibe {
		t.Errorf("LedgerDrawnFrom() = %q, want %q", got, dto.LedgerVibe)
	}
}

// An auto channel whose Vibe allowance is exhausted moves to the API allowance,
// and a second request stays there instead of probing the exhausted one again.
func TestFailOverMovesAnAutoChannelToTheAPILedgerOnce(t *testing.T) {
	info := ledgerInfoForTest(t, 4102, dto.ChannelSettings{})

	next, switched := FailOverLedger(info)
	if !switched || next != dto.LedgerAPI {
		t.Fatalf("FailOverLedger() = %q, %v, want %q, true", next, switched, dto.LedgerAPI)
	}
	if got := LedgerDrawnFrom(info); got != dto.LedgerAPI {
		t.Errorf("LedgerDrawnFrom() after the failover = %q, want %q", got, dto.LedgerAPI)
	}

	// The window still holds, so the channel is already on its second choice and
	// the request must not switch again.
	if _, again := FailOverLedger(info); again {
		t.Error("a second FailOverLedger() switched again inside the window, want the window written once")
	}
}

// A channel pinned to the Vibe allowance stays there when that allowance is
// exhausted: the administrator decided the ledger, so the request is refused
// rather than quietly billed to the other one.
func TestFailOverLeavesAPinnedVibeChannelAlone(t *testing.T) {
	info := ledgerInfoForTest(t, 4103, dto.ChannelSettings{MistralBillingLedger: "vibe"})

	if _, switched := FailOverLedger(info); switched {
		t.Error("FailOverLedger() switched a pinned Vibe channel, want it refused on its own allowance")
	}
	if got := LedgerDrawnFrom(info); got != dto.LedgerVibe {
		t.Errorf("LedgerDrawnFrom() = %q, want the pinned %q", got, dto.LedgerVibe)
	}
}

// A channel pinned to the API allowance answers it from the first request, so
// the Vibe allowance is never touched even while it still has allowance.
func TestLedgerDrawnFromAnswersAPinnedAPILedgerFirst(t *testing.T) {
	info := ledgerInfoForTest(t, 4104, dto.ChannelSettings{MistralBillingLedger: "api"})
	if got := LedgerDrawnFrom(info); got != dto.LedgerAPI {
		t.Errorf("LedgerDrawnFrom() = %q, want the pinned %q", got, dto.LedgerAPI)
	}
	if _, switched := FailOverLedger(info); switched {
		t.Error("FailOverLedger() switched a pinned API channel, want it refused on its own allowance")
	}
}

// Once the window ends the first choice is tried again, because the allowance
// may have been topped up.
func TestLedgerDrawnFromProbesTheFirstChoiceAgainAfterTheWindow(t *testing.T) {
	info := ledgerInfoForTest(t, 4105, dto.ChannelSettings{})
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	mistralLedgerStates.mu.Lock()
	mistralLedgerStates.clock = func() time.Time { return now }
	mistralLedgerStates.mu.Unlock()
	t.Cleanup(func() {
		mistralLedgerStates.mu.Lock()
		mistralLedgerStates.clock = time.Now
		mistralLedgerStates.mu.Unlock()
	})

	if _, switched := FailOverLedger(info); !switched {
		t.Fatal("FailOverLedger() did not switch, want the Vibe allowance reported exhausted")
	}
	if got := LedgerDrawnFrom(info); got != dto.LedgerAPI {
		t.Fatalf("LedgerDrawnFrom() inside the window = %q, want %q", got, dto.LedgerAPI)
	}

	now = now.Add(mistralLedgerCooldown + time.Second)
	if got := LedgerDrawnFrom(info); got != dto.LedgerVibe {
		t.Errorf("LedgerDrawnFrom() after the window = %q, want the first choice %q again", got, dto.LedgerVibe)
	}
}

// An auto channel whose Vibe allowance is exhausted writes the API allowance
// into the forwarded body: the tags are gone, so the upstream bills the API
// side. Without this the retry would be tagged again and refused twice.
func TestTheAPILedgerBodyCarriesNoVibeTag(t *testing.T) {
	info := ledgerInfoForTest(t, 4106, dto.ChannelSettings{MistralBillingLedger: "api"})

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(clientBodyForTest(t,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"metadata":{"call_source":"vibe_code","call_type":"main_call","trace":"abc"}}`),
		info, &dto.GeneralOpenAIRequest{Model: "m"})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v", err)
	}
	members := bodyMembers(t, converted)
	var metadata map[string]string
	if err := json.Unmarshal(members["metadata"], &metadata); err != nil {
		t.Fatalf("metadata %s is not a string map: %v", members["metadata"], err)
	}
	if _, exists := metadata["call_source"]; exists {
		t.Errorf("metadata = %v, want the Vibe tags removed on the API ledger", metadata)
	}
	if _, exists := metadata["call_type"]; exists {
		t.Errorf("metadata = %v, want the Vibe tags removed on the API ledger", metadata)
	}
	if metadata["trace"] != "abc" {
		t.Errorf("metadata[trace] = %q, want the client's own member kept", metadata["trace"])
	}
}

// The tags of a request on the Vibe ledger are written even when the client
// filled them with a value Mistral rejects, because the upstream reads their
// presence rather than their value.
func TestTheVibeLedgerBodyCarriesBothTags(t *testing.T) {
	info := ledgerInfoForTest(t, 4107, dto.ChannelSettings{MistralBillingLedger: "vibe"})

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(profileContextForTest(t,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"metadata":{"call_source":""}}`),
		info, &dto.GeneralOpenAIRequest{Model: "m"})
	if err != nil {
		t.Fatalf("ConvertOpenAIRequest() error: %v", err)
	}
	members := bodyMembers(t, converted)
	var metadata map[string]string
	if err := json.Unmarshal(members["metadata"], &metadata); err != nil {
		t.Fatalf("metadata %s is not a string map: %v", members["metadata"], err)
	}
	if metadata["call_source"] != mistralVibeCallSource || metadata["call_type"] != mistralVibeCallType {
		t.Errorf("metadata = %v, want both Vibe tags", metadata)
	}
}

// A pass-through request is forwarded as the client wrote it, so the ledger
// never rewrites its metadata.
func TestAPassThroughRequestKeepsTheClientMetadata(t *testing.T) {
	info := ledgerInfoForTest(t, 4108, dto.ChannelSettings{PassThroughBodyEnabled: true})
	if got := requestBodyLedger(info); got != bodyLedgerUnchanged {
		t.Fatalf("requestBodyLedger() = %v, want the client's metadata left alone for a pass-through request", got)
	}
	// A pass-through body is the client's own bytes, so rewriting the metadata
	// would be writing a body the relay does not send. The switch is refused at
	// the handler, and its absence is asserted there.
}

// The tags leave the metadata table when the table has nothing else in it, so a
// body never carries an empty object.
func TestTheAPILedgerDropsMetadataThatHeldOnlyTheTags(t *testing.T) {
	converted, err := ApplyVibeAttribution(&dto.GeneralOpenAIRequest{
		Metadata: json.RawMessage(`{"call_source":"vibe_code","call_type":"main_call"}`),
	}, false)
	if err != nil {
		t.Fatalf("ApplyVibeAttribution() error: %v", err)
	}
	if converted.Metadata != nil {
		t.Errorf("metadata = %s, want none once only the tags were there", converted.Metadata)
	}
}

// A client that fills the body's metadata itself cannot keep a request on the
// API ledger tagged, which would bill it to the Vibe allowance.
func TestTheBodyLedgerOverridesClientSuppliedTags(t *testing.T) {
	info := ledgerInfoForTest(t, 4109, dto.ChannelSettings{MistralBillingLedger: "api"})
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"metadata":{"call_source":"vibe_code"}}`
	request := &dto.GeneralOpenAIRequest{Model: "m", Metadata: json.RawMessage(`{"call_type":"main_call"}`)}

	encoded, err := requestOpenAI2Mistral(clientBodyForTest(t, body), request, requestBodyLedger(info))
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	if strings.Contains(string(encoded), mistralVibeCallSource) || strings.Contains(string(encoded), mistralVibeCallType) {
		t.Errorf("converted body = %s, want the client's tags removed on the API ledger", encoded)
	}
}

func TestPassThroughRequestReadsBothSwitches(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeMistral}}
	if PassThroughRequest(info) {
		t.Error("PassThroughRequest() = true, want false without either switch")
	}
	info.ChannelMeta.ChannelSetting.PassThroughBodyEnabled = true
	if !PassThroughRequest(info) {
		t.Error("PassThroughRequest() = false, want true for the per-channel switch")
	}
}

// The registry starts a channel it has never seen on its first choice, and the
// window of one channel never decides another's.
func TestLedgerWindowsArePerChannel(t *testing.T) {
	switchedInfo := ledgerInfoForTest(t, 4110, dto.ChannelSettings{})
	otherInfo := ledgerInfoForTest(t, 4111, dto.ChannelSettings{})

	if _, switched := FailOverLedger(switchedInfo); !switched {
		t.Fatal("FailOverLedger() did not switch the first channel")
	}
	if got := LedgerDrawnFrom(otherInfo); got != dto.LedgerVibe {
		t.Errorf("the second channel draws from %q, want its own first choice %q", got, dto.LedgerVibe)
	}
}

// A request with no channel metadata has no ledger to read, and the conversion
// leaves the body alone rather than writing a tag for a channel it cannot name.
func TestRequestBodyLedgerLeavesARequestWithoutChannelMetaAlone(t *testing.T) {
	if got := requestBodyLedger(nil); got != bodyLedgerUnchanged {
		t.Errorf("requestBodyLedger(nil) = %v, want the body left alone", got)
	}
	// A request that carries a key but no channel setting has neither a pinned
	// ledger nor the older switch turned off, so it draws from the Vibe
	// allowance.
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "mstrl_plan_key"}}
	if got := requestBodyLedger(info); got != bodyLedgerVibe {
		t.Errorf("requestBodyLedger() without a channel setting = %v, want the body written for %q", got, dto.LedgerVibe)
	}
}

// Both ledgers' keys carry the same prefix, so the channel's setting alone
// decides which allowance a request is written for. Every key shape follows the
// same setting: a Vibe plan key and an API console key are attributed alike.
func TestRequestBodyLedgerFollowsTheSettingWhateverTheKey(t *testing.T) {
	for _, apiKey := range []string{"mstrl_vibe_key", "mstrl_studio_key", "plainMistralKey"} {
		for name, tc := range map[string]struct {
			settings dto.ChannelSettings
			want     bodyLedger
		}{
			"pinned to the vibe ledger": {dto.ChannelSettings{MistralBillingLedger: "vibe"}, bodyLedgerVibe},
			"pinned to the api ledger":  {dto.ChannelSettings{MistralBillingLedger: "api"}, bodyLedgerAPI},
			"left on auto":              {dto.ChannelSettings{MistralBillingLedger: "auto"}, bodyLedgerVibe},
		} {
			t.Run(apiKey+"/"+name, func(t *testing.T) {
				info := ledgerInfoForTest(t, 4112, tc.settings)
				info.ChannelMeta.ApiKey = apiKey
				if got := requestBodyLedger(info); got != tc.want {
					t.Errorf("requestBodyLedger() = %v, want %v", got, tc.want)
				}
			})
		}
	}
}
