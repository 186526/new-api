// Package cachebreakdiff compares only keyed fingerprints of prompt blocks.
// Raw prompts and upstream credentials never enter the session store.
package cachebreakdiff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

func Identity(headers http.Header, raw []byte) string {
	root := strings.TrimSpace(headers.Get("X-Affinity"))
	doc := gjson.ParseBytes(raw)
	if nested := doc.Get("response"); nested.IsObject() {
		doc = nested
	}
	if nested := doc.Get("request"); nested.IsObject() {
		doc = nested
	}
	child := doc.Get("metadata.session_id").String()
	for _, field := range []string{"X-Claude-Code-Session-Id", "Session_id", "Session-Id", "Thread_id", "Thread-Id", "X-Session-Id"} {
		if child == "" {
			child = strings.TrimSpace(headers.Get(field))
		}
	}
	if child == "" {
		child = doc.Get("client_metadata.session_id").String()
	}
	if child == "" {
		child = gjson.Get(doc.Get("metadata.user_id").String(), "session_id").String()
	}
	if (root == "" && strings.TrimSpace(child) == "") || len(child) > 512 || len(root) > 512 {
		return ""
	}
	return common.GenerateHMAC(fmt.Sprintf("session:%d:%s:%s", len(root), root, child))
}

type Block struct {
	Path   string `json:"p"`
	Digest string `json:"h"`
}

type Difference struct {
	Kind   string `json:"kind"`
	Path   string `json:"path,omitempty"`
	Shared int    `json:"shared_blocks"`
}

type Turn struct {
	Input    []Block
	Output   []Block
	Channel  int
	Key      string
	Model    string
	Protocol string
}

type Report struct {
	Input           Difference `json:"input"`
	Output          Difference `json:"output"`
	KeyChanged      bool       `json:"key_changed"`
	ModelChanged    bool       `json:"model_changed"`
	ChannelChanged  bool       `json:"channel_changed"`
	ProtocolChanged bool       `json:"protocol_changed"`
	Read            *int       `json:"cache_read_tokens"`
}

const maxBlocks = 2048

type blocks []Block

func (list *blocks) add(path, raw string) {
	if len(*list) <= maxBlocks {
		*list = append(*list, Block{path, common.GenerateHMAC("block:" + raw)[:32]})
	}
}

func (list *blocks) item(path string, item gjson.Result) {
	for _, key := range []string{"content", "parts"} {
		parts := item.Get(key)
		if !parts.IsArray() {
			continue
		}
		// The message header covers tool ids, role and every non-content field.
		header := map[string]json.RawMessage{}
		item.ForEach(func(field, value gjson.Result) bool {
			if field.String() != key {
				header[field.String()] = json.RawMessage(value.Raw)
			}
			return true
		})
		raw, _ := json.Marshal(header)
		list.add(path, string(raw))
		list.sequence(path+"."+key, parts, false)
		return
	}
	list.add(path, item.Raw)
}

func (list *blocks) sequence(path string, value gjson.Result, split bool) {
	if !value.Exists() {
		return
	}
	if !value.IsArray() {
		list.item(path, value)
		return
	}
	index := 0
	value.ForEach(func(_, item gjson.Result) bool {
		name := fmt.Sprintf("%s[%d]", path, index)
		if split {
			list.item(name, item)
		} else {
			list.add(name, item.Raw)
		}
		index++
		return len(*list) <= maxBlocks
	})
}

func Fingerprint(raw []byte) []Block {
	if !gjson.ValidBytes(raw) {
		return nil
	}
	doc := gjson.ParseBytes(raw)
	for _, field := range []string{"request", "response"} {
		if payload := doc.Get(field); payload.IsObject() {
			doc = payload
		}
	}
	var list blocks
	for _, key := range []string{"tools", "toolConfig.tools", "system", "systemInstruction", "system_instruction", "instructions", "cachedContent", "messages", "input", "contents"} {
		list.sequence(key, doc.Get(key), true)
	}
	if len(list) > maxBlocks {
		return nil
	}
	return list
}

func compare(before, after []Block) Difference {
	if len(before) == 0 || len(after) == 0 {
		return Difference{Kind: "unavailable"}
	}
	shared := 0
	for shared < min(len(before), len(after)) && before[shared] == after[shared] {
		shared++
	}
	diff := Difference{Kind: "unchanged", Shared: shared}
	if shared == len(before) && shared == len(after) {
		return diff
	}
	if shared == len(after) {
		diff.Kind = "removed"
		diff.Path = before[shared].Path
		return diff
	}
	diff.Path = after[shared].Path
	switch {
	case shared == len(before):
		diff.Kind = "appended"
	case isTool(diff.Path) || isTool(before[shared].Path):
		diff.Kind = "tools_changed"
		if reordered(before, after) {
			diff.Kind = "tools_reordered"
		}
	case isSystem(diff.Path) || isSystem(before[shared].Path):
		diff.Kind = "system_changed"
	default:
		diff.Kind = "message_changed"
	}
	return diff
}

func isTool(path string) bool { return strings.HasPrefix(path, "tool") }
func isSystem(path string) bool {
	return strings.HasPrefix(path, "system") || strings.HasPrefix(path, "instructions")
}
func reordered(before, after []Block) bool {
	counts := map[string]int{}
	for _, part := range before {
		if isTool(part.Path) {
			counts[part.Digest]++
		}
	}
	for _, part := range after {
		if isTool(part.Path) {
			counts[part.Digest]--
		}
	}
	for _, count := range counts {
		if count != 0 {
			return false
		}
	}
	return len(counts) > 0
}
