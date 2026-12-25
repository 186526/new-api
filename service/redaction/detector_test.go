package redaction

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubDetector answers the spans a test prepared for the text it saw.
type stubDetector struct {
	spans []ExternalSpan
	err   error
	calls int
	texts []ScanText
}

func (d *stubDetector) Detect(_ context.Context, texts []ScanText) ([]ExternalSpan, error) {
	d.calls++
	d.texts = append(d.texts, texts...)
	if d.err != nil {
		return nil, d.err
	}
	return d.spans, nil
}

func testSession(t *testing.T) *Session {
	t.Helper()
	cfg := DefaultConfig()
	cfg.RestorePII = true
	policy, err := Compile(cfg, 10, true)
	require.NoError(t, err)
	session, err := policy.NewSession(nil)
	require.NoError(t, err)
	return session
}

func TestConfigHookScriptKeyIsValidatedStatically(t *testing.T) {
	cfg := DefaultConfig()
	cfg.HookScriptKey = "mask-entities"
	decoded, err := DecodeConfig([]byte(`{"strategy":"typed_placeholder","builtin_rules":["email"],"scopes":{"user_messages":true},"hook_script_key":"mask-entities"}`))
	require.NoError(t, err)
	assert.Equal(t, "mask-entities", decoded.HookScriptKey)
	policy, err := Compile(decoded, 10, true)
	require.NoError(t, err)
	assert.Equal(t, "mask-entities", policy.HookScriptKey())

	_, err = DecodeConfig([]byte(`{"hook_script_keys":"mask-entities"}`))
	require.ErrorIs(t, err, ErrInvalidDocument)

	for _, test := range []struct {
		name string
		key  string
	}{
		{name: "too long", key: strings.Repeat("k", 129)},
		{name: "control character", key: "mask\x07"},
		{name: "line feed", key: "mask\nname"},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := DefaultConfig()
			config.HookScriptKey = test.key
			_, err := Compile(config, 10, true)
			var field *FieldError
			require.ErrorAs(t, err, &field)
			assert.Equal(t, "hook_script_key", field.Field)
		})
	}

	config := DefaultConfig()
	config.HookScriptKey = strings.Repeat("k", 128)
	_, err = Compile(config, 10, true)
	require.NoError(t, err)
}

func TestDetectorSpansUseUTF16OffsetsAndRestoreAcrossChunks(t *testing.T) {
	session := testSession(t)
	// "你好🙂" is four UTF-16 code units over ten bytes; the span starts after
	// it and covers "alice".
	const text = "你好🙂alice"
	detector := &stubDetector{spans: []ExternalSpan{{ID: 0, Start: 4, End: 9, Label: "PERSON", Restorable: true}}}
	session.UseDetector(detector)
	// A detector runs over the document walk, which is where a request body
	// reaches the texts the ordinary walk would redact.
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"` + text + `"}]}`)
	redacted, err := session.RewriteJSONContext(context.Background(), body, Chat)
	require.NoError(t, err)
	require.NotContains(t, string(redacted), "alice")
	require.Contains(t, string(redacted), "你好🙂")
	assert.Equal(t, 1, detector.calls)

	var decoded struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(redacted, &decoded))
	tokenStart := strings.Index(decoded.Messages[0].Content, "<")
	require.Greater(t, tokenStart, 0)
	restorer := session.NewRestorer()
	rebuilt := restorer.Push(decoded.Messages[0].Content[:tokenStart], false) + restorer.Push(decoded.Messages[0].Content[tokenStart:], true)
	assert.Equal(t, text, rebuilt)
	assert.Equal(t, 1, session.Counts()["hook"])
}

// detectorBody answers a Chat body whose user text carries value, the shape a
// detector runs over.
func detectorBody(value string) []byte {
	encoded, _ := json.Marshal(map[string]any{
		"model":    "m",
		"messages": []any{map[string]any{"role": "user", "content": value}},
	})
	return encoded
}

func TestDetectorSpanInsideSurrogatePairIsRefused(t *testing.T) {
	session := testSession(t)
	session.UseDetector(&stubDetector{spans: []ExternalSpan{{ID: 0, Start: 3, End: 4, Label: "PERSON"}}})
	_, err := session.RewriteJSONContext(context.Background(), detectorBody("你好🙂alice"), Chat)
	require.ErrorIs(t, err, ErrLimit)

	for _, span := range []ExternalSpan{
		{ID: 0, Start: 0, End: 10, Label: "PERSON"},
		{ID: 0, Start: 4, End: 4, Label: "PERSON"},
		{ID: 0, Start: -1, End: 4, Label: "PERSON"},
		{ID: 9, Start: 0, End: 4, Label: "PERSON"},
		{ID: 0, Start: 0, End: 4, Label: "person"},
		{ID: 0, Start: 0, End: 4, Label: "P"},
		{ID: 0, Start: 0, End: 4, Label: "PERSON_NAME_TOO_LONG_FOR_LABEL"},
	} {
		t.Run(span.Label+"/"+strings.Repeat("x", span.Start+1), func(t *testing.T) {
			session := testSession(t)
			session.UseDetector(&stubDetector{spans: []ExternalSpan{span}})
			_, err := session.RewriteJSONContext(context.Background(), detectorBody("你好🙂alice"), Chat)
			require.ErrorIs(t, err, ErrLimit)
		})
	}
}

func TestDetectorSpanOverApiKeyIsNotRestorable(t *testing.T) {
	const secret = "sk-000000000000000000000000"
	const value = "prefix " + secret + " suffix"
	session := testSession(t)
	// UTF-16 offsets cover "sk-0000...", the same range the builtin api_keys
	// rule finds, so the merged span must not be restored.
	session.UseDetector(&stubDetector{spans: []ExternalSpan{{ID: 0, Start: 7, End: 7 + len(secret), Label: "PERSON", Restorable: true}}})
	redacted, err := session.RewriteJSONContext(context.Background(), detectorBody(value), Chat)
	require.NoError(t, err)
	require.NotContains(t, string(redacted), secret)
	assert.Equal(t, string(redacted), session.NewRestorer().Push(string(redacted), true))
	require.Equal(t, 1, session.Counts()["api_keys"])
}

func TestDetectorErrorAbortsTheRequest(t *testing.T) {
	session := testSession(t)
	session.UseDetector(&stubDetector{err: ErrLimit})
	_, err := session.RewriteJSONContext(context.Background(), []byte(`{"model":"m","messages":[{"role":"user","content":"你好🙂alice"}]}`), Chat)
	require.ErrorIs(t, err, ErrLimit)
}

func TestRewriteJSONContextWithoutDetectorMatchesRewriteJSON(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"你好🙂 alice@example.invalid sk-000000000000000000000000"},{"role":"assistant","tool_calls":[{"function":{"arguments":"{\"note\":\"bob@example.invalid\"}"}}]}]}`)
	plain := testSession(t)
	_, err := plain.RewriteJSON(body, Chat)
	require.NoError(t, err)
	explicit := testSession(t)
	got, err := explicit.RewriteJSONContext(context.Background(), body, Chat)
	require.NoError(t, err)
	assert.Equal(t, plain.scanned, explicit.scanned)
	assert.Equal(t, plain.matches, explicit.matches)
	assert.Equal(t, plain.Counts(), explicit.Counts())
	assert.NotContains(t, string(got), "alice@example.invalid")
	assert.NotContains(t, string(got), "sk-000000000000000000000000")
	assert.Contains(t, string(got), "你好🙂")
}

func TestRewriteJSONContextWithDetectorOnlyWalksWhatItRedacts(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"你好🙂 alice@example.invalid"},{"role":"assistant","tool_calls":[{"function":{"arguments":"{\"note\":\"bob@example.invalid\"}"}}]}]}`)
	plain := testSession(t)
	_, err := plain.RewriteJSON(body, Chat)
	require.NoError(t, err)
	detected := testSession(t)
	detector := &stubDetector{}
	detected.UseDetector(detector)
	got, err := detected.RewriteJSONContext(context.Background(), body, Chat)
	require.NoError(t, err)
	assert.Equal(t, 1, detector.calls)
	// Only the strings the ordinary walk redacts reach the detector, once each.
	require.Equal(t, []ScanText{
		{ID: 0, Scope: "document", Text: "你好🙂 alice@example.invalid"},
		{ID: 1, Scope: "document", Text: "bob@example.invalid"},
	}, detector.texts)
	// The collecting walk adds every text it records to the scan budget; the
	// applying walk then redacts those texts again, exactly as the ordinary
	// walk does.
	assert.Equal(t, plain.scanned+30, detected.scanned)
	assert.Equal(t, plain.Counts(), detected.Counts())
	assert.NotContains(t, string(got), "alice@example.invalid")
	assert.NotContains(t, string(got), "bob@example.invalid")
	assert.NotContains(t, string(got), "SGD:")
}

func TestRewriteJSONContextDetectorSeesScopesPathsAndEmbeddedToolIO(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"你好🙂 alice@example.invalid"},{"role":"assistant","tool_calls":[{"function":{"arguments":"{\"note\":\"明日广场 bob@example.invalid\"}"}}]}]}`)
	session := testSession(t)
	// The span covers the two Chinese characters of the embedded tool
	// arguments, which is four UTF-16 code units there.
	detector := &stubDetector{spans: []ExternalSpan{
		{ID: 1, Start: 0, End: 4, Label: "CUSTOM"},
	}}
	session.UseDetector(detector)
	out, err := session.RewriteJSONContext(context.Background(), body, Chat)
	require.NoError(t, err)
	// The collector hands over the texts the walk redacts, once each.
	require.Len(t, detector.texts, 2)
	assert.Equal(t, "document", detector.texts[0].Scope)
	assert.Equal(t, "你好🙂 alice@example.invalid", detector.texts[0].Text)
	assert.Equal(t, "document", detector.texts[1].Scope)
	assert.Equal(t, "明日广场 bob@example.invalid", detector.texts[1].Text)

	var decoded struct {
		Messages []struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Function struct {
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(out, &decoded))
	assert.NotContains(t, decoded.Messages[0].Content, "alice@example.invalid")
	assert.Contains(t, decoded.Messages[0].Content, "你好🙂")
	assert.Contains(t, decoded.Messages[1].ToolCalls[0].Function.Arguments, "CUSTOM")
	assert.NotContains(t, decoded.Messages[1].ToolCalls[0].Function.Arguments, "bob@example.invalid")
	assert.Equal(t, 1, session.Counts()["hook"])
}

func TestRewriteJSONContextWithoutMatchesReturnsTheOriginalBytes(t *testing.T) {
	session := testSession(t)
	session.UseDetector(&stubDetector{})
	body := []byte("{ \"model\" : \"m\", \"messages\":[{\"role\":\"user\",\"content\":\"plain text\"}] }")
	out, err := session.RewriteJSONContext(context.Background(), body, Chat)
	require.NoError(t, err)
	assert.Equal(t, body, out)
	assert.Equal(t, len("plain text"), session.scanned)
}

func TestRedactWithDetectorCountsEachTextOnce(t *testing.T) {
	session := testSession(t)
	detector := &stubDetector{}
	session.UseDetector(detector)
	redacted, err := session.Redact("你好🙂")
	require.NoError(t, err)
	assert.Equal(t, "你好🙂", redacted)
	assert.Equal(t, len("你好🙂"), session.scanned)
	// A bare Redact call has no walk to collect the detector's texts; the
	// detector runs when the session rewrites a body.
	assert.Empty(t, detector.texts)
}

func TestHookSpanDetectorRefusesWhenTheScriptIsNotLoaded(t *testing.T) {
	detector := NewHookSpanDetector(HookDetectorRequest{ScriptKey: "not-loaded-by-any-test"})
	require.Nil(t, NewHookSpanDetector(HookDetectorRequest{}))
	_, err := detector.Detect(context.Background(), []ScanText{{ID: 0, Scope: "content", Text: "alice"}})
	require.ErrorIs(t, err, ErrLimit)
}

func TestHookChunkSplitsByTheCallCeiling(t *testing.T) {
	texts := []ScanText{{ID: 0, Text: strings.Repeat("a", 700<<10)}, {ID: 1, Text: strings.Repeat("b", 700<<10)}}
	items, next := hookChunk(texts, 0)
	require.Len(t, items, 1)
	require.Equal(t, 1, next)
	items, next = hookChunk(texts, next)
	require.Len(t, items, 1)
	require.Equal(t, 2, next)
}

func TestDetectorSpanStartingEarlierThanACredentialIsNotRestorable(t *testing.T) {
	const secret = "sk-000000000000000000000000"
	const value = "call " + secret + " now"
	session := testSession(t)
	// The Hook span starts before the credential and ends inside it, so the
	// union carries the whole secret but keeps a wider boundary.
	session.UseDetector(&stubDetector{spans: []ExternalSpan{{ID: 0, Start: 0, End: 8, Label: "PERSON", Restorable: true}}})
	redacted, err := session.RewriteJSONContext(context.Background(), detectorBody(value), Chat)
	require.NoError(t, err)
	require.NotContains(t, string(redacted), secret)
	assert.NotContains(t, string(redacted), "sk-")
	// The Builtin credential outranks the detector span, so the union is
	// charged to it and no Hook count is written.
	require.Equal(t, 1, session.Counts()["api_keys"])
}

func TestDetectorSpanCountStopsAtTheMatchLimit(t *testing.T) {
	// The walk charges the text twice, once per pass, so maxMatches-1 spans
	// fit the match budget and one more exceeds it.
	spans := make([]ExternalSpan, 0, maxMatches+1)
	for index := 0; index < maxMatches+1; index++ {
		start := index * 2
		spans = append(spans, ExternalSpan{ID: 0, Start: start, End: start + 1, Label: "PERSON"})
	}
	text := strings.Repeat("ab", maxMatches+1) + strings.Repeat(" ", 937)

	session := testSession(t)
	session.UseDetector(&stubDetector{spans: spans})
	_, err := session.RewriteJSONContext(context.Background(), detectorBody(text), Chat)
	require.ErrorIs(t, err, ErrLimit)

	within := testSession(t)
	within.UseDetector(&stubDetector{spans: spans[:maxMatches-1]})
	redacted, err := within.RewriteJSONContext(context.Background(), detectorBody(text), Chat)
	require.NoError(t, err)
	assert.Equal(t, maxMatches-1, within.Counts()["hook"])
	assert.Contains(t, string(redacted), strings.Repeat(" ", 937))
}
