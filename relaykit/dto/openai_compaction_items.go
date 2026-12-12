package dto

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// CompactionContentPrefix marks a compaction blob this relay produced. Any other
// encrypted_content value belongs to the upstream and is forwarded unchanged.
const CompactionContentPrefix = "newapi:v1:"

// CompactionItemType is the Responses output item a compact endpoint returns for
// its summary.
const CompactionItemType = "compaction"

const (
	compactionItemIDPrefix = "cmp_"
	compactionItemIDBytes  = 16
)

// EncodeCompactionContent wraps a summary in the relay's own compaction blob.
func EncodeCompactionContent(summary string) string {
	return CompactionContentPrefix + base64.StdEncoding.EncodeToString([]byte(summary))
}

// DecodeCompactionContent reads a blob this relay produced. ok is false both for
// an upstream blob and for a corrupt one; callers that must tell the two apart
// use decodeCompactionContentState.
func DecodeCompactionContent(encrypted string) (summary string, ok bool) {
	summary, state := decodeCompactionContentState(encrypted)
	return summary, state == compactionContentDecoded
}

type compactionContentState int

const (
	compactionContentNotLocal compactionContentState = iota
	compactionContentDecoded
	compactionContentCorrupt
)

func decodeCompactionContentState(encrypted string) (string, compactionContentState) {
	encoded, found := strings.CutPrefix(encrypted, CompactionContentPrefix)
	if !found {
		return "", compactionContentNotLocal
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", compactionContentCorrupt
	}
	return string(decoded), compactionContentDecoded
}

// NewCompactionItemID is the id a compact response shares between its message
// and its compaction item.
func NewCompactionItemID() string {
	var raw [compactionItemIDBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return compactionItemIDPrefix
	}
	return compactionItemIDPrefix + hex.EncodeToString(raw[:])
}

// ExpandResponsesInput replaces every compaction item this relay produced with
// the summary it carries, so a converter that reads messages sees the text.
// A blob that is not ours is forwarded unchanged; one whose base64 does not
// decode is dropped rather than failing the request. When a readable message
// already carries the same summary the compaction item is dropped instead of
// duplicated. changed reports whether the returned bytes differ from raw.
func ExpandResponsesInput(raw json.RawMessage) (json.RawMessage, bool, error) {
	if !isJSONArray(raw) {
		return raw, false, nil
	}
	hasCompaction, err := responsesInputHasCompaction(raw)
	if err != nil {
		return nil, false, fmt.Errorf("invalid responses input array: %w", err)
	}
	// The host validators expand compaction before conversion, and most bodies
	// never had a compaction item: those requests must not pay for decoding
	// every item just to find out.
	if !hasCompaction {
		return raw, false, nil
	}
	items, changed, err := ResponsesInputItems(raw)
	if err != nil {
		return nil, false, err
	}
	if !changed {
		return raw, false, nil
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil, false, fmt.Errorf("failed to encode expanded responses input: %w", err)
	}
	return encoded, true, nil
}

// ResponsesInputItems decodes a Responses input array and replaces every
// compaction item this relay produced with the summary message
// ExpandResponsesInput writes. A converter that reads the items uses this
// rather than expanding the bytes and decoding them again. changed reports
// whether the items differ from the array as received.
func ResponsesInputItems(raw json.RawMessage) ([]map[string]any, bool, error) {
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, false, fmt.Errorf("invalid responses input array: %w", err)
	}
	return expandResponsesItems(items)
}

func expandResponsesItems(items []map[string]any) ([]map[string]any, bool, error) {
	existing := ""
	existingCollected := false
	inserted := make(map[string]bool, 2)
	expanded := make([]map[string]any, 0, len(items))
	changed := false
	for _, item := range items {
		encrypted, isCompaction := compactionContent(item)
		if !isCompaction {
			expanded = append(expanded, item)
			continue
		}
		summary, state := decodeCompactionContentState(encrypted)
		switch state {
		case compactionContentNotLocal:
			expanded = append(expanded, item)
			continue
		case compactionContentCorrupt:
			changed = true
			continue
		}
		if !existingCollected {
			// Whether the summary is already spelled out decides whether the item
			// is duplicated, so the readable text is only collected once a
			// compaction item is there to need it.
			existing = readableResponsesText(items)
			existingCollected = true
		}
		trimmed := strings.TrimSpace(summary)
		// An empty summary carries nothing a model can read, and a summary the
		// input already spells out in a message would be read twice.
		if trimmed == "" || strings.Contains(existing, summary) || inserted[summary] {
			changed = true
			continue
		}
		inserted[summary] = true
		expanded = append(expanded, compactionSummaryMessage(summary))
		changed = true
	}
	if !changed {
		return items, false, nil
	}
	return expanded, true, nil
}

// responsesInputHasCompaction reports whether the array holds a compaction
// item. It rejects an array a full item decode would reject, without decoding
// the items it accepts.
func responsesInputHasCompaction(raw json.RawMessage) (bool, error) {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return false, err
	}
	for _, rawItem := range rawItems {
		trimmed := bytes.TrimSpace(rawItem)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			// null decodes into a nil item; every other non-object is the error
			// a full item decode reports.
			var item map[string]any
			if err := json.Unmarshal(trimmed, &item); err != nil {
				return false, err
			}
			continue
		}
		var itemType struct {
			Type string `json:"type"`
		}
		// A non-string type is read as no compaction item, the way the item map
		// is read.
		if err := json.Unmarshal(trimmed, &itemType); err != nil {
			continue
		}
		if strings.TrimSpace(itemType.Type) == CompactionItemType {
			return true, nil
		}
	}
	return false, nil
}

func readableResponsesText(items []map[string]any) string {
	var text strings.Builder
	for _, item := range items {
		text.WriteString(responsesItemText(item))
	}
	return text.String()
}

func isJSONArray(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '['
}

// compactionContent reports the encrypted_content of a compaction item.
func compactionContent(item map[string]any) (string, bool) {
	itemType, _ := item["type"].(string)
	if strings.TrimSpace(itemType) != CompactionItemType {
		return "", false
	}
	encrypted, _ := item["encrypted_content"].(string)
	return encrypted, true
}

func compactionSummaryMessage(summary string) map[string]any {
	return map[string]any{
		"type": "message",
		"role": "user",
		"content": []any{
			map[string]any{"type": "input_text", "text": summary},
		},
	}
}

// responsesItemText concatenates the readable text of one Responses input item.
func responsesItemText(item map[string]any) string {
	switch content := item["content"].(type) {
	case string:
		return content
	case []any:
		var text strings.Builder
		for _, part := range content {
			partMap, ok := part.(map[string]any)
			if !ok {
				continue
			}
			partType, _ := partMap["type"].(string)
			switch partType {
			case "input_text", "output_text", "text":
				value, _ := partMap["text"].(string)
				text.WriteString(value)
			}
		}
		return text.String()
	}
	return ""
}
