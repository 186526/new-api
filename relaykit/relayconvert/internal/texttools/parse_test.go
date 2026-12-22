package texttools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func requireCall(t *testing.T, calls []Call, index int, name, arguments string) {
	t.Helper()
	if len(calls) <= index {
		t.Fatalf("want at least %d calls, got %d", index+1, len(calls))
	}
	if calls[index].Name != name {
		t.Fatalf("call %d name = %q, want %q", index, calls[index].Name, name)
	}
	if string(calls[index].Arguments) != arguments {
		t.Fatalf("call %d arguments = %s, want %s", index, calls[index].Arguments, arguments)
	}
}

func TestHermesObjectForm(t *testing.T) {
	body := "Before\n<tool_call>{\"name\":\"ls\",\"arguments\":{\"path\":\".\"}}</tool_call>\nAfter"
	calls, cleaned, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	requireCall(t, calls, 0, "ls", `{"path":"."}`)
	if cleaned != "Before\nAfter" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestArgumentsAsJSONString(t *testing.T) {
	body := "<tool_call>{\"name\":\"ls\",\"arguments\":\"{\\\"path\\\":\\\".\\\"}\"}</tool_call>"
	calls, _, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	requireCall(t, calls, 0, "ls", `{"path":"."}`)
}

func TestDoubleEncodedArguments(t *testing.T) {
	body := "<tool_call>{\"name\":\"ls\",\"arguments\":\"\\\"{\\\\\\\"path\\\\\\\":\\\\\\\".\\\\\\\"}\\\"\"}</tool_call>"
	calls, _, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	var fields map[string]string
	if err := json.Unmarshal(calls[0].Arguments, &fields); err != nil {
		t.Fatalf("arguments are not an object: %s (%s)", err, calls[0].Arguments)
	}
	if fields["path"] != "." {
		t.Fatalf("path = %q", fields["path"])
	}
}

func TestDeepSeekDSML(t *testing.T) {
	body := "<|tool_call|>{\"name\":\"read_file\",\"arguments\":{\"path\":\"a.go\"}}<|/tool_call|>"
	calls, cleaned, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	requireCall(t, calls, 0, "read_file", `{"path":"a.go"}`)
	if cleaned != "" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestDeepSeekFunctionForm(t *testing.T) {
	body := "<|function_call|>read_file\n{\"path\":\"a.go\"}<|/function_call|>"
	calls, _, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	requireCall(t, calls, 0, "read_file", `{"path":"a.go"}`)
}

func TestGLMArgForm(t *testing.T) {
	body := "<tool_call>grep<arg_key>pattern</arg_key><arg_value>foo</arg_value><arg_key>limit</arg_key><arg_value>10</arg_value></tool_call>"
	calls, cleaned, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	requireCall(t, calls, 0, "grep", `{"limit":10,"pattern":"foo"}`)
	if cleaned != "" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestMultipleCallsKeepDocumentOrder(t *testing.T) {
	body := "<tool_call>{\"name\":\"first\",\"arguments\":{}}</tool_call>\ntext\n<tool_call>{\"name\":\"second\",\"arguments\":{}}</tool_call>"
	calls, cleaned, found := Parse(body)
	if !found || len(calls) != 2 {
		t.Fatalf("want 2 calls, got %d", len(calls))
	}
	requireCall(t, calls, 0, "first", `{}`)
	requireCall(t, calls, 1, "second", `{}`)
	if cleaned != "text" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestTagInFencedBlockStaysText(t *testing.T) {
	body := "Example:\n```\n<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n```"
	_, cleaned, found := Parse(body)
	if found {
		t.Fatal("a fenced example must not be a call")
	}
	if cleaned != body {
		t.Fatalf("text changed: %q", cleaned)
	}
}

func TestTagInQuoteStaysText(t *testing.T) {
	body := "> <tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>"
	_, cleaned, found := Parse(body)
	if found {
		t.Fatal("a quoted example must not be a call")
	}
	if cleaned != body {
		t.Fatalf("text changed: %q", cleaned)
	}
}

func TestIndentedTagStaysText(t *testing.T) {
	body := "    <tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>"
	if _, cleaned, found := Parse(body); found || cleaned != body {
		t.Fatalf("indented tag parsed: found=%v cleaned=%q", found, cleaned)
	}
}

func TestTagInMiddleOfLineIgnored(t *testing.T) {
	body := "Use <tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call> tags."
	if _, cleaned, found := Parse(body); found || cleaned != body {
		t.Fatalf("inline tag parsed: found=%v cleaned=%q", found, cleaned)
	}
}

func TestMissingArgumentsStaysText(t *testing.T) {
	body := "<tool_call>{\"name\":\"ls\"}</tool_call>"
	if _, cleaned, found := Parse(body); found || cleaned != body {
		t.Fatalf("payload without arguments parsed: found=%v cleaned=%q", found, cleaned)
	}
}

func TestMissingNameStaysText(t *testing.T) {
	body := "<tool_call>{\"arguments\":{}}</tool_call>"
	if _, cleaned, found := Parse(body); found || cleaned != body {
		t.Fatalf("payload without name parsed: found=%v cleaned=%q", found, cleaned)
	}
}

func TestOrdinaryProseUnchanged(t *testing.T) {
	body := "Use <tool_call> tags to call a tool."
	if _, cleaned, found := Parse(body); found || cleaned != body {
		t.Fatalf("prose changed: found=%v cleaned=%q", found, cleaned)
	}
}

func TestRemovalCollapsesBlankLines(t *testing.T) {
	body := "one\n\n<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n\ntwo"
	_, cleaned, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	if cleaned != "one\n\ntwo" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestStreamingSplitAcrossManyDeltas(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	deltas := []string{"be", "fore", "\n<tool", "_call>{", "\"name\":\"ls\",", "\"arguments\":", "{\"path\":\".\"}}", "</tool_call>", "\naf", "ter"}
	var text strings.Builder
	var calls []Call
	for _, delta := range deltas {
		emit, got := parser.Push(delta, now)
		text.WriteString(emit)
		calls = append(calls, got...)
	}
	if text.String() != "before\nafter" {
		t.Fatalf("text = %q", text.String())
	}
	requireCall(t, calls, 0, "ls", `{"path":"."}`)
}

func TestStreamingPrefixThatIsNotATag(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	first, calls := parser.Push("<tool", now)
	if first != "" || len(calls) != 0 {
		t.Fatalf("partial prefix released early: %q %#v", first, calls)
	}
	second, calls := parser.Push("belt", now)
	if second != "<toolbelt\n" && second != "<toolbelt" {
		t.Fatalf("non-tag prefix was lost or held: %q", second)
	}
	if len(calls) != 0 {
		t.Fatalf("unexpected call %#v", calls)
	}
	if rest, _ := parser.Flush(); second+rest != "<toolbelt" {
		t.Fatalf("flushed text = %q", second+rest)
	}
}

func TestStreamingFenceImmunity(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	var text strings.Builder
	for _, delta := range []string{"```\n", "<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n", "```\n"} {
		emit, calls := parser.Push(delta, now)
		if len(calls) != 0 {
			t.Fatalf("fenced tag parsed: %#v", calls)
		}
		text.WriteString(emit)
	}
	if text.String() != "```\n<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n```\n" {
		t.Fatalf("fenced text changed: %q", text.String())
	}
}

func TestStreamingGivesUpAfterSizeLimit(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	body := "x\n<tool_call>" + strings.Repeat("a", streamingLimit+1)
	out, calls := parser.Push(body, now)
	if len(calls) != 0 {
		t.Fatalf("unexpected call %#v", calls)
	}
	if !strings.Contains(out, "<tool_call>") || len(out) != len(body) {
		t.Fatalf("held text was not released unchanged: got %d bytes", len(out))
	}
	if !parser.Disabled() {
		t.Fatal("parser was not disabled after the size limit")
	}
	if later, _ := parser.Push("<tool_call>x</tool_call>", now); later != "<tool_call>x</tool_call>" {
		t.Fatalf("disabled parser changed text: %q", later)
	}
}

func TestStreamingGivesUpAfterHoldTime(t *testing.T) {
	parser := NewStreamParser()
	start := time.Unix(1000, 0)
	if out, _ := parser.Push("<tool_call>{\"name\"", start); out != "" {
		t.Fatalf("partial tag emitted %q", out)
	}
	out, calls := parser.Push("", start.Add(streamingHold+time.Millisecond))
	if out != "<tool_call>{\"name\"" || len(calls) != 0 {
		t.Fatalf("held text not released: %q %#v", out, calls)
	}
	if !parser.Disabled() {
		t.Fatal("parser was not disabled after the hold limit")
	}
}

func TestStreamingFlushReleasesUnterminatedTag(t *testing.T) {
	parser := NewStreamParser()
	if out, _ := parser.Push("<tool_call>{\"name\":", time.Unix(1000, 0)); out != "" {
		t.Fatalf("partial tag emitted %q", out)
	}
	if out, _ := parser.Flush(); out != "<tool_call>{\"name\":" {
		t.Fatalf("flush = %q", out)
	}
}

func TestStreamingTagMustStartItsLine(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	first, _ := parser.Push("use ", now)
	second, calls := parser.Push("<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n", now)
	want := "use <tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n"
	if first+second != want {
		t.Fatalf("inline tag was parsed: %q", first+second)
	}
	if len(calls) != 0 {
		t.Fatalf("unexpected call %#v", calls)
	}
}

func TestStreamingQuoteBlockImmunity(t *testing.T) {
	parser := NewStreamParser()
	emit, calls := parser.Push("> <tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n", time.Unix(1000, 0))
	if len(calls) != 0 {
		t.Fatalf("quoted tag parsed: %#v", calls)
	}
	if emit != "> <tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n" {
		t.Fatalf("quoted text changed: %q", emit)
	}
}

func TestStreamingGLMForm(t *testing.T) {
	parser := NewStreamParser()
	emit, calls := parser.Push("<tool_call>grep<arg_key>pattern</arg_key><arg_value>foo</arg_value></tool_call>\n", time.Unix(1000, 0))
	if emit != "" {
		t.Fatalf("call text leaked: %q", emit)
	}
	requireCall(t, calls, 0, "grep", `{"pattern":"foo"}`)
}

func TestStreamingFenceMarkerSplitAcrossDeltas(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	var text strings.Builder
	for _, delta := range []string{"Example:\n`", "``\n<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n`", "``\nafter"} {
		emit, calls := parser.Push(delta, now)
		if len(calls) != 0 {
			t.Fatalf("fenced tag parsed: %#v", calls)
		}
		text.WriteString(emit)
	}
	want := "Example:\n```\n<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\n```\nafter"
	if text.String() != want {
		t.Fatalf("text = %q", text.String())
	}
}

func TestStreamingImmediateCallAtDeltaBoundary(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	emit, calls := parser.Push("<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>", now)
	if emit != "" {
		t.Fatalf("call text leaked: %q", emit)
	}
	requireCall(t, calls, 0, "ls", `{}`)
	after, calls := parser.Push("\nafter", now)
	if after != "after" || len(calls) != 0 {
		t.Fatalf("after = %q calls = %#v", after, calls)
	}
}

func TestParsingCallAtEndWithoutNewline(t *testing.T) {
	body := "one\n<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>"
	calls, cleaned, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	requireCall(t, calls, 0, "ls", `{}`)
	if cleaned != "one" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestStreamingCallWithTrailingText(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	emit, calls := parser.Push("<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call> then\nnext", now)
	requireCall(t, calls, 0, "ls", `{}`)
	if emit != " then\nnext" {
		t.Fatalf("emit = %q", emit)
	}
}

func TestParseCallWithTrailingText(t *testing.T) {
	body := "<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call> then\nnext"
	calls, cleaned, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	requireCall(t, calls, 0, "ls", `{}`)
	if cleaned != " then\nnext" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestParseCRLFRemoval(t *testing.T) {
	body := "one\r\n<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\r\ntwo"
	calls, cleaned, found := Parse(body)
	if !found {
		t.Fatal("want a call")
	}
	requireCall(t, calls, 0, "ls", `{}`)
	if cleaned != "one\r\ntwo" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestStreamingCRLFCallBoundary(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	emit, calls := parser.Push("one\r\n<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call>\r\n", now)
	requireCall(t, calls, 0, "ls", `{}`)
	if emit != "one\r\n" {
		t.Fatalf("emit = %q", emit)
	}
	after, _ := parser.Push("two", now)
	if after != "two" {
		t.Fatalf("after = %q", after)
	}
}

func TestStreamingSimilarButNotTagPrefix(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	if emit, _ := parser.Push("<tool_cal", now); emit != "" {
		t.Fatalf("prefix emitted early: %q", emit)
	}
	emit, calls := parser.Push("lX", now)
	if emit != "<tool_callX" {
		t.Fatalf("resolved non-tag text = %q", emit)
	}
	if len(calls) != 0 {
		t.Fatalf("unexpected call %#v", calls)
	}
}

func TestStreamingCallFollowedByMoreTextSameLine(t *testing.T) {
	parser := NewStreamParser()
	emit, calls := parser.Push("<tool_call>{\"name\":\"ls\",\"arguments\":{}}</tool_call> done\ntail", time.Unix(1000, 0))
	requireCall(t, calls, 0, "ls", `{}`)
	if emit != " done\ntail" {
		t.Fatalf("emit = %q", emit)
	}
}

func TestDeferredCallAcrossFlush(t *testing.T) {
	body := "first\n<tool_call>{\"name\":\"a\",\"arguments\":{}}</tool_call>\nmid\n<tool_call>{\"name\":\"b\",\"arguments\":{}}</tool_call>\nafter"
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	var text strings.Builder
	var calls []Call
	for _, delta := range []string{body[:10], body[10:40], body[40:]} {
		emit, got := parser.Push(delta, now)
		text.WriteString(emit)
		calls = append(calls, got...)
	}
	rest, _ := parser.Flush()
	text.WriteString(rest)
	if text.String() != "first\nmid\nafter" {
		t.Fatalf("text = %q", text.String())
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d", len(calls))
	}
	requireCall(t, calls, 0, "a", `{}`)
	requireCall(t, calls, 1, "b", `{}`)
}

func TestStreamingDoubleEncodedArguments(t *testing.T) {
	payload := "{\"name\":\"ls\",\"arguments\":\"{\\\"path\\\":\\\".\\\"}\"}"
	parser := NewStreamParser()
	emit, calls := parser.Push("<tool_call>"+payload+"</tool_call>\n", time.Unix(1000, 0))
	if emit != "" {
		t.Fatalf("call text leaked: %q (payload %s)", emit, payload)
	}
	requireCall(t, calls, 0, "ls", `{"path":"."}`)
}

func TestStreamingTagContinuingCallLineStaysText(t *testing.T) {
	parser := NewStreamParser()
	now := time.Unix(1000, 0)
	emit, calls := parser.Push("<tool_call>{\"name\":\"a\",\"arguments\":{}}</tool_call>", now)
	requireCall(t, calls, 0, "a", `{}`)
	if emit != "" {
		t.Fatalf("call text leaked: %q", emit)
	}
	after, calls := parser.Push("<tool_call>{\"name\":\"b\",\"arguments\":{}}</tool_call>\n", now)
	if len(calls) != 0 {
		t.Fatalf("tag after call text was parsed: %#v", calls)
	}
	if after != "<tool_call>{\"name\":\"b\",\"arguments\":{}}</tool_call>\n" {
		t.Fatalf("after = %q", after)
	}
}
