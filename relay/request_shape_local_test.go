package relay

import (
	"bytes"
	"reflect"
	"testing"

	common "github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// legacyResponsesBody is the body PrepareResponsesRequest built before the
// local rewrite: serialize, then scan the bytes for disabled members. Keep it
// as the reference the new path is compared against, since that is exactly
// what production sent.
func legacyResponsesBody(convertedRequest any, info *relaycommon.RelayInfo) ([]byte, error) {
	jsonData, isRaw := convertedRequest.([]byte)
	if !isRaw {
		var err error
		jsonData, err = common.Marshal(convertedRequest)
		if err != nil {
			return nil, err
		}
	}
	return relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
}

// sameJSONDocument reports whether two encodings carry the same members with
// the same values. A struct rewrites members in field order; the map round trip
// it replaces sorted top-level keys, so byte equality no longer holds and the
// document is what must match.
func sameJSONDocument(t *testing.T, left, right []byte) bool {
	t.Helper()
	var leftDoc, rightDoc any
	if err := common.Unmarshal(left, &leftDoc); err != nil {
		t.Fatalf("unmarshal left: %v", err)
	}
	if err := common.Unmarshal(right, &rightDoc); err != nil {
		t.Fatalf("unmarshal right: %v", err)
	}
	return reflect.DeepEqual(leftDoc, rightDoc)
}

// TestStripDisabledResponsesFieldsMatchesLegacy proves the typed rewrite is
// the same document as the whole-body filter it replaces, on every combination
// of the channel switches and on every member the filter can remove.
func TestStripDisabledResponsesFieldsMatchesLegacy(t *testing.T) {
	bodies := map[string]string{
		"plain":             `{"model":"gpt-4o","input":"hi"}`,
		"service_tier":      `{"model":"gpt-4o","service_tier":"auto","input":"hi"}`,
		"store":             `{"model":"gpt-4o","store":true,"input":"hi"}`,
		"safety_identifier": `{"model":"gpt-4o","safety_identifier":"u1","input":"hi"}`,
		"stream_options":    `{"model":"gpt-4o","stream":true,"stream_options":{"include_obfuscation":true,"include_usage":true},"input":"hi"}`,
		"every_member":      `{"model":"gpt-4o","service_tier":"flex","store":false,"safety_identifier":"u1","stream":true,"stream_options":{"include_obfuscation":true},"input":"hi"}`,
		// inference_geo and speed have no Responses field, so a typed request
		// cannot carry them; the legacy filter would drop them from raw bytes.
		// A converter that emits raw bytes keeps the legacy call, which the
		// raw subtest covers below.
	}
	settings := map[string]struct {
		other dto.ChannelOtherSettings
	}{
		"default":         {dto.ChannelOtherSettings{}},
		"allow_all":       {dto.ChannelOtherSettings{AllowServiceTier: true, AllowSafetyIdentifier: true, AllowIncludeObfuscation: true}},
		"disable_store":   {dto.ChannelOtherSettings{DisableStore: true}},
		"pass_through_on": {dto.ChannelOtherSettings{}},
	}

	for bodyName, body := range bodies {
		for settingsName, settings := range settings {
			t.Run(bodyName+"/"+settingsName, func(t *testing.T) {
				var request dto.OpenAIResponsesRequest
				if err := common.Unmarshal([]byte(body), &request); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
					ChannelOtherSettings: settings.other,
					ChannelSetting:       dto.ChannelSettings{PassThroughBodyEnabled: settingsName == "pass_through_on"},
				}}
				want, err := legacyResponsesBody(request, info)
				if err != nil {
					t.Fatalf("legacy: %v", err)
				}
				got, err := stripDisabledResponsesFields(request, info)
				if err != nil {
					t.Fatalf("strip: %v", err)
				}
				if !sameJSONDocument(t, got, want) {
					t.Fatalf("documents differ:\n got = %s\nwant = %s", got, want)
				}
			})
		}
	}
}

// TestStripDisabledResponsesFieldsKeepsMembersOutsideTheFilter pins the key
// order the typed rewrite now emits: field order, with the removed members
// gone, instead of the alphabetical order the map round trip produced.
func TestStripDisabledResponsesFieldsKeepsMembersOutsideTheFilter(t *testing.T) {
	var request dto.OpenAIResponsesRequest
	const body = `{"service_tier":"auto","store":true,"input":"hi","model":"gpt-4o","safety_identifier":"u1"}`
	if err := common.Unmarshal([]byte(body), &request); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelOtherSettings: dto.ChannelOtherSettings{DisableStore: true}}}
	got, err := stripDisabledResponsesFields(request, info)
	if err != nil {
		t.Fatalf("strip: %v", err)
	}
	const want = `{"model":"gpt-4o","input":"hi"}`
	if string(got) != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

// TestStripDisabledResponsesFieldsRawBytes keeps the byte-level filter for a
// converter that returned raw JSON. Such bytes can carry members the typed
// request has no field for, so the scan must still run.
func TestStripDisabledResponsesFieldsRawBytes(t *testing.T) {
	raw := []byte(`{"model":"gpt-4o","service_tier":"auto","inference_geo":"eu","speed":"fast","input":"hi"}`)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
	got, err := stripDisabledResponsesFields(raw, info)
	if err != nil {
		t.Fatalf("strip: %v", err)
	}
	for _, member := range []string{"service_tier", "inference_geo", "speed"} {
		if bytes.Contains(got, []byte(`"`+member+`"`)) {
			t.Fatalf("raw body still carries %s: %s", member, got)
		}
	}
	// The raw converter's own bytes are the whole document, so the comparison
	// against the legacy filter must hold here too.
	want, err := legacyResponsesBody(raw, info)
	if err != nil {
		t.Fatalf("legacy: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("raw bytes differ:\n got = %s\nwant = %s", got, want)
	}
}

// TestStripDisabledResponsesFieldsStillRemovesMembers checks the observable
// behavior, not just equality with the old path: every member a channel
// disables is gone from the serialized body, and every allowed member stays.
func TestStripDisabledResponsesFieldsStillRemovesMembers(t *testing.T) {
	var request dto.OpenAIResponsesRequest
	const body = `{"model":"gpt-4o","service_tier":"auto","store":true,"safety_identifier":"u1","stream":true,"stream_options":{"include_obfuscation":true},"input":"hi"}`
	if err := common.Unmarshal([]byte(body), &request); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelOtherSettings: dto.ChannelOtherSettings{DisableStore: true},
	}}
	got, err := stripDisabledResponsesFields(request, info)
	if err != nil {
		t.Fatalf("strip: %v", err)
	}
	for _, removed := range []string{"service_tier", "store", "safety_identifier", "include_obfuscation"} {
		if bytes.Contains(got, []byte(`"`+removed+`"`)) {
			t.Fatalf("%s was not removed: %s", removed, got)
		}
	}

	allowedInfo := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelOtherSettings: dto.ChannelOtherSettings{
			AllowServiceTier:        true,
			AllowSafetyIdentifier:   true,
			AllowIncludeObfuscation: true,
		},
	}}
	kept, err := stripDisabledResponsesFields(request, allowedInfo)
	if err != nil {
		t.Fatalf("strip: %v", err)
	}
	for _, member := range []string{"service_tier", "store", "safety_identifier", "include_obfuscation"} {
		if !bytes.Contains(kept, []byte(`"`+member+`"`)) {
			t.Fatalf("%s should have been kept: %s", member, kept)
		}
	}
}

// TestStripDisabledResponsesFieldsTypedPathSkipsScan pins the decision the
// fast path makes: a clean typed request is serialized once, so the bytes are
// the sequence of one Marshal call, not a decode and re-encode of a map. The
// key order in the body is the DTO's field order, which a map round trip would
// have sorted alphabetically.
func TestStripDisabledResponsesFieldsTypedPathSkipsScan(t *testing.T) {
	var request dto.OpenAIResponsesRequest
	const body = `{"model":"gpt-4o","temperature":0.2,"top_p":0.9,"input":"hi"}`
	if err := common.Unmarshal([]byte(body), &request); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
	got, err := stripDisabledResponsesFields(request, info)
	if err != nil {
		t.Fatalf("strip: %v", err)
	}
	want, err := common.Marshal(request)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("clean typed request was not serialized once:\n got = %s\nwant = %s", got, want)
	}
}
