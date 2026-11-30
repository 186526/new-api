package image_compress

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

func gjsonString(value string) gjson.Result { return gjson.Result{Type: gjson.String, Str: value} }

func responsesToolBody(withCall bool) []byte {
	call := `{"type":"function_call","call_id":"call_1","name":"view_image","arguments":"{\"path\":\"/tmp/shot0.png\"}"},`
	if !withCall {
		call = ""
	}
	return []byte(`{"model":"m","input":[` + call + `
		{"type":"function_call_output","call_id":"call_1","output":[
			{"type":"input_text","text":"see shot"},
			{"type":"input_image","image_url":"data:image/png;base64,` + imageMarker(0) + `"}
		]},
		{"type":"function_call_output","call_id":"call_2","output":[
			{"type":"input_image","image_url":"data:image/png;base64,` + imageMarker(1) + `"}
		]}]}`)
}

func TestEvictPlaceholderNamesSourcePath(t *testing.T) {
	raw := responsesToolBody(true)
	if call := pathOfArguments(gjsonString(`{"path":"/tmp/shot0.png"}`)); call != "/tmp/shot0.png" {
		t.Fatalf("pathOfArguments returned %q", call)
	}
	out, stats, err := Evict(context.Background(), EvictSettings{Limit: 1, KeepNewest: 1, LowWatermark: 100}, types.RelayFormatOpenAIResponses, raw)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Retired != 1 || stats.Kept != 1 {
		t.Fatalf("stats=%+v", stats)
	}
	text := ` It is the file /tmp/shot0.png; call view_image on that path if you need to look at it again.`
	if !bytes.Contains(out, []byte(text)) {
		t.Fatalf("placeholder does not name the source path: %s", out)
	}
	if !bytes.Contains(out, []byte("a view_image result")) {
		t.Fatalf("placeholder does not name the tool: %s", out)
	}
	if !bytes.Contains(out, []byte(`"input_text"`)) || bytes.Contains(out, []byte(imageMarker(0))) {
		t.Fatalf("evicted image was not replaced by text: %s", out)
	}
}

func TestEvictPlaceholderWithoutPairedCall(t *testing.T) {
	out, stats, err := Evict(context.Background(), EvictSettings{Limit: 1, KeepNewest: 1, LowWatermark: 100}, types.RelayFormatOpenAIResponses, responsesToolBody(false))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Retired != 1 {
		t.Fatalf("stats=%+v", stats)
	}
	if !bytes.Contains(out, []byte("If you need it again, ask the user to attach it once more.")) {
		t.Fatalf("placeholder does not fall back to the no-path wording: %s", out)
	}
	if bytes.Contains(out, []byte("It is the file")) {
		t.Fatalf("placeholder invented a path: %s", out)
	}
}

func TestEvictPlaceholderExpandsTemplate(t *testing.T) {
	payload := imageMarker(0)
	template := "{kind}|{tool}|{path}|{mb}|{mime}|{id}"
	slot := imageSlot{
		value:  gjsonString("data:image/png;base64," + payload),
		media:  gjsonString("image/png"),
		origin: imageOrigin{kind: "tool", tool: "view_image", path: "/tmp/a.png"},
	}
	text := placeholderText(template, slot)
	fields := strings.Split(text, "|")
	if len(fields) != 6 {
		t.Fatalf("placeholder=%q", text)
	}
	if fields[0] != "a view_image result" || fields[1] != "view_image" || fields[2] != "/tmp/a.png" ||
		fields[3] != "0.00" || fields[4] != "image/png" || len(fields[5]) != 8 {
		t.Fatalf("placeholder=%q", text)
	}
	if fields[5] != payloadID(payload) {
		t.Fatalf("id %q does not match payloadID", fields[5])
	}
}

func TestEvictPlaceholderLegacyTextRendersAsIs(t *testing.T) {
	legacy := "（这里的图片已被压缩，请重新读取）"
	slot := imageSlot{value: gjsonString("data:image/png;base64," + imageMarker(0)), origin: imageOrigin{path: "/tmp/a.png"}}
	if text := placeholderText(legacy, slot); text != legacy {
		t.Fatalf("placeholder=%q", text)
	}
	if text := placeholderText(DefaultEvictPlaceholder, slot); !strings.Contains(text, "/tmp/a.png") {
		t.Fatalf("default placeholder lost the path: %q", text)
	}
}

func TestEvictPlaceholderCustomTemplateWithoutPath(t *testing.T) {
	// A custom template that names {path} cannot render an image whose request
	// carried no path, so it must fall back to the wording that asks for a
	// re-attachment rather than leave "It is the file ;" or a double space.
	custom := "[out: {kind} {path} {mb} {mime} {id}]"
	slot := imageSlot{value: gjsonString("data:image/png;base64," + imageMarker(0)), media: gjsonString("image/png")}
	text := placeholderText(custom, slot)
	if strings.Contains(text, "[out:") {
		t.Fatalf("custom template rendered for a path-less image: %q", text)
	}
	if strings.Contains(text, "It is the file") {
		t.Fatalf("placeholder kept the path sentence without a path: %q", text)
	}
	if strings.Contains(text, "  ") {
		t.Fatalf("placeholder contains a double space: %q", text)
	}
	if text != strings.NewReplacer(
		"{kind}", slot.origin.describe(), "{mb}", mb(imageMarker(0)),
		"{mime}", "image/png", "{id}", payloadID(imageMarker(0)),
	).Replace(DefaultEvictPlaceholderWithoutPath) {
		t.Fatalf("placeholder=%q", text)
	}
	// A path-bearing image still gets the custom template verbatim.
	slot.origin = imageOrigin{kind: "tool", tool: "view_image", path: "/tmp/a.png"}
	if withPath := placeholderText(custom, slot); !strings.HasPrefix(withPath, "[out: a view_image result /tmp/a.png ") {
		t.Fatalf("custom template not honoured with a path: %q", withPath)
	}
}

func TestPayloadIDHashesTheFirstFourKilobytes(t *testing.T) {
	head := strings.Repeat("a", 4096)
	if payloadID(head) != payloadID(head+"tail") {
		t.Fatal("payload beyond the first 4096 bytes changed the id")
	}
	if payloadID(head) == payloadID(base64.StdEncoding.EncodeToString([]byte(head))) {
		t.Fatal("different payload prefixes produced the same id")
	}
}

func TestEvictClaudeToolResultPath(t *testing.T) {
	raw := []byte(`{"messages":[
		{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"screenshot","input":{"file_path":"/tmp/shot1.png"}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[
			{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + imageMarker(0) + `"}}]},
			{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + imageMarker(1) + `"}}]}]}`)
	out, stats, err := Evict(context.Background(), EvictSettings{Limit: 1, KeepNewest: 1, LowWatermark: 100}, types.RelayFormatClaude, raw)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Retired != 1 || !bytes.Contains(out, []byte("It is the file /tmp/shot1.png")) {
		t.Fatalf("stats=%+v out=%s", stats, out)
	}
}

func TestEvictKeepsEveryContentBlock(t *testing.T) {
	for _, format := range []types.RelayFormat{
		types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses,
		types.RelayFormatClaude, types.RelayFormatGemini,
	} {
		t.Run(string(format), func(t *testing.T) {
			raw := evictBody(format, 22)
			out, stats, err := Evict(context.Background(), EvictSettings{Limit: 20, KeepNewest: 2, LowWatermark: 100}, format, raw)
			if err != nil || stats.Retired != 2 {
				t.Fatalf("stats=%+v err=%v", stats, err)
			}
			if blocksBefore, blocksAfter := countBlocks(t, raw), countBlocks(t, out); blocksBefore != blocksAfter {
				t.Fatalf("content blocks %d -> %d", blocksBefore, blocksAfter)
			}
			list := contentList(t, out)
			if len(list.Array()) != 23 {
				t.Fatalf("blocks=%d, want the original 22 images plus one text block", len(list.Array()))
			}
			texts := 0
			for _, block := range list.Array() {
				if block.Get("text").Type == gjson.String {
					texts++
				}
			}
			if texts != 3 {
				t.Fatalf("text blocks after eviction = %d, want the original text plus 2 placeholders", texts)
			}
		})
	}
}

func countBlocks(t *testing.T, body []byte) int { return len(contentList(t, body).Array()) }

func contentList(t *testing.T, body []byte) gjson.Result {
	t.Helper()
	root := gjson.ParseBytes(body)
	var list gjson.Result
	switch {
	case root.Get("messages").IsArray():
		list = root.Get("messages.0.content")
	case root.Get("input").IsArray():
		list = root.Get("input.0.content")
	case root.Get("contents").IsArray():
		list = root.Get("contents.0.parts")
	}
	if !list.IsArray() {
		t.Fatalf("no content list in %s", body)
	}
	return list
}
