package relay

import (
	"bytes"
	"io"
	"reflect"
	"testing"

	common "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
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
	return relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled, relaycommon.TargetRequestFieldsFor(info))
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
		// An empty stream_options object is only dropped when the byte filter
		// fires on another member: it deletes include_obfuscation, sees the
		// object empty and removes the key. Alone, it survives.
		"empty_stream_options": `{"model":"gpt-4o","stream_options":{},"input":"hi"}`,
		// include_obfuscation:false never reaches the byte filter from a typed
		// request, because the field is omitempty and the old path serialized
		// the typed request before filtering. It must behave like the empty
		// object.
		"obfuscation_false":        `{"model":"gpt-4o","stream_options":{"include_obfuscation":false},"input":"hi"}`,
		"empty_so_service_tier":    `{"model":"gpt-4o","service_tier":"auto","stream_options":{},"input":"hi"}`,
		"obf_false_service_tier":   `{"model":"gpt-4o","service_tier":"auto","stream_options":{"include_obfuscation":false},"input":"hi"}`,
		"usage_false_service_tier": `{"model":"gpt-4o","stream":true,"service_tier":"auto","stream_options":{"include_usage":false},"input":"hi"}`,
		"empty_so_store":           `{"model":"gpt-4o","store":true,"stream_options":{},"input":"hi"}`,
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

// TestStripDisabledResponsesFieldsDoesNotMutateTheClientRequest pins the copy:
// the converted request may share its stream_options pointer with the request
// the adaptor holds, so a retried attempt must still see the client's value.
func TestStripDisabledResponsesFieldsDoesNotMutateTheClientRequest(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

	// The pointer branch: strip serializes a cleared copy, not the request.
	pointerRequest := &dto.OpenAIResponsesRequest{
		Model:         "gpt-4o",
		StreamOptions: &dto.StreamOptions{IncludeObfuscation: true, IncludeUsage: true},
	}
	originalOptions := pointerRequest.StreamOptions
	body, err := stripDisabledResponsesFields(pointerRequest, info)
	if err != nil {
		t.Fatalf("strip: %v", err)
	}
	if bytes.Contains(body, []byte("include_obfuscation")) {
		t.Fatalf("body still carries include_obfuscation: %s", body)
	}
	if pointerRequest.StreamOptions != originalOptions {
		t.Fatalf("the request's stream_options pointer was replaced")
	}
	if !originalOptions.IncludeObfuscation {
		t.Fatalf("the client's include_obfuscation was cleared in place")
	}

	// The value branch shares the same pointer, so it must not clear it either.
	valueRequest := dto.OpenAIResponsesRequest{
		Model:         "gpt-4o",
		StreamOptions: &dto.StreamOptions{IncludeObfuscation: true},
	}
	sharedOptions := valueRequest.StreamOptions
	body, err = stripDisabledResponsesFields(valueRequest, info)
	if err != nil {
		t.Fatalf("strip: %v", err)
	}
	if bytes.Contains(body, []byte("include_obfuscation")) {
		t.Fatalf("body still carries include_obfuscation: %s", body)
	}
	if !sharedOptions.IncludeObfuscation {
		t.Fatalf("the shared stream_options was cleared in place")
	}
}

// responsesBodyWithMembers builds a Responses request with the given members.
// An empty member string is skipped.
func responsesBodyWithMembers(members ...string) []byte {
	body := `{"model":"gpt-4o","stream":true,"input":"hi"`
	for _, member := range members {
		if member != "" {
			body += "," + member
		}
	}
	return []byte(body + "}")
}

// TestPrepareResponsesMatchesLegacyFilter is the acceptance matrix for the
// typed rewrite: every member the channel filter can delete, at every value
// the DTO can represent, against every switch that decides whether it is
// deleted, run through the production entry point and compared with the body
// the pre-M22 path built. That path serialized the typed request and then ran
// RemoveDisabledFields over those bytes, so the typed decode's loss of an
// explicit zero is shared by both sides.
func TestPrepareResponsesMatchesLegacyFilter(t *testing.T) {
	members := []struct {
		name   string
		values []string
	}{
		{"store", []string{"", `"store":{}`, `"store":false`, `"store":true`}},
		{"safety_identifier", []string{"", `"safety_identifier":""`, `"safety_identifier":"u1"`}},
		{"service_tier", []string{"", `"service_tier":""`, `"service_tier":"auto"`}},
	}
	streamOptions := []string{
		"",
		`"stream_options":{}`,
		`"stream_options":{"include_obfuscation":true}`,
		`"stream_options":{"include_obfuscation":false}`,
		`"stream_options":{"include_usage":true}`,
		`"stream_options":{"include_usage":true,"include_obfuscation":true}`,
	}
	settings := []struct {
		name  string
		other dto.ChannelOtherSettings
	}{
		{"default", dto.ChannelOtherSettings{}},
		{"allow_service_tier", dto.ChannelOtherSettings{AllowServiceTier: true}},
		{"allow_safety_identifier", dto.ChannelOtherSettings{AllowSafetyIdentifier: true}},
		{"allow_include_obfuscation", dto.ChannelOtherSettings{AllowIncludeObfuscation: true}},
		{"disable_store", dto.ChannelOtherSettings{DisableStore: true}},
		{"allow_all", dto.ChannelOtherSettings{AllowServiceTier: true, AllowSafetyIdentifier: true, AllowIncludeObfuscation: true, AllowInferenceGeo: true, AllowSpeed: true}},
	}

	for _, store := range members[0].values {
		for _, safety := range members[1].values {
			for _, tier := range members[2].values {
				for _, streamOptionsMember := range streamOptions {
					for _, setting := range settings {
						body := responsesBodyWithMembers(store, safety, tier, streamOptionsMember)
						c, req, info := newShapeContext(t, body)
						common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, setting.other)
						_, replay, closer, apiErr := PrepareResponsesRequest(c, info, req)
						if apiErr != nil {
							t.Fatalf("%s: prepare: %v", body, apiErr)
						}
						got, err := io.ReadAll(replay)
						if err != nil {
							t.Fatalf("%s: read body: %v", body, err)
						}
						_ = closer.Close()
						common.CleanupBodyStorage(c)

						want, err := legacyResponsesBody(*req, info)
						if err != nil {
							t.Fatalf("%s: legacy: %v", body, err)
						}
						if !sameJSONDocument(t, got, want) {
							t.Fatalf("documents differ for %s with %s:\n got = %s\nwant = %s", body, setting.name, got, want)
						}

						// The recorded facts must match the work the path did.
						typed, err := common.Marshal(*req)
						if err != nil {
							t.Fatalf("%s: marshal typed: %v", body, err)
						}
						filtered := !sameJSONDocument(t, typed, want)
						shape := info.RequestShape
						if shape.Plan != RequestShapeLocalRewrite || !shape.Has(relaycommon.ShapeReasonSerialized) {
							t.Fatalf("%s with %s: shape = %s %v, want a serialized local rewrite", body, setting.name, shape.Plan, shape.ReasonList())
						}
						if shape.Has(relaycommon.ShapeReasonDisabledFields) != filtered {
							t.Fatalf("%s with %s: disabled-fields recorded = %t, filter changed the body = %t", body, setting.name, shape.Has(relaycommon.ShapeReasonDisabledFields), filtered)
						}
					}
				}
			}
		}
	}
}

// TestPrepareResponsesPassThroughForwardsClientBytes pins the other branch the
// matrix cannot share: a pass-through channel keeps the client's own bytes, so
// no serialization or filter applies however many disabled members the body
// carries. The global switch and the channel switch take the same branch.
func TestPrepareResponsesPassThroughForwardsClientBytes(t *testing.T) {
	globalSettings := model_setting.GetGlobalSettings()
	test := func(t *testing.T, global, channel bool) {
		previous := globalSettings.PassThroughRequestEnabled
		t.Cleanup(func() { globalSettings.PassThroughRequestEnabled = previous })
		globalSettings.PassThroughRequestEnabled = global
		body := []byte(`{"model":"gpt-4o","stream":true,"store":{},"safety_identifier":"","service_tier":"","stream_options":{}}`)
		c, req, info := newShapeContext(t, body)
		common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: channel})
		_, replay, closer, apiErr := PrepareResponsesRequest(c, info, req)
		if apiErr != nil {
			t.Fatalf("prepare: %v", apiErr)
		}
		t.Cleanup(func() {
			_ = closer.Close()
			common.CleanupBodyStorage(c)
		})
		got, err := io.ReadAll(replay)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if !bytes.Equal(got, body) {
			t.Fatalf("pass-through body = %s, want the client's %s", got, body)
		}
		shape := info.RequestShape
		if shape.Plan != RequestShapeFullConversion || !shape.Has(relaycommon.ShapeReasonPassThrough) || shape.Has(relaycommon.ShapeReasonSerialized) {
			t.Fatalf("shape = %s %v, want a pass-through decision", shape.Plan, shape.ReasonList())
		}
	}
	t.Run("global switch", func(t *testing.T) { test(t, true, false) })
	t.Run("channel switch", func(t *testing.T) { test(t, false, true) })
}
