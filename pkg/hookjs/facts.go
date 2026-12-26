package hookjs

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

const ContextKeyRequestFacts = "gateway_hook_request_facts"

// BodyFacts reads the read-only facts of a request body: HasTools reports a
// declared top-level tools or functions array, ContextChars counts the
// characters of every string under messages, input and system. A body that is
// not a JSON object has neither.
func BodyFacts(body []byte) (bool, int) {
	return BodyFactsFor(body).filters()
}

// BodyFactsFor reads the read-only request facts a Hook may consult: the tool
// names a body declares, whether it carries images or audio and how many text
// characters it holds.
func BodyFactsFor(body []byte) RequestFacts {
	var facts RequestFacts
	if !json.Valid(body) {
		return facts
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return facts
	}
	members := make(map[string]gjson.Result, 9)
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "tools", "functions", "messages", "input", "system", "contents", "prompt", "parts", "content":
			members[key.Str] = value
		}
		return true
	})
	for _, name := range []string{"tools", "functions"} {
		if tools := members[name]; tools.IsArray() {
			facts.HasTools = true
			facts.ToolNames = declaredToolNames(json.RawMessage(tools.Raw))
			break
		}
	}
	for _, name := range []string{"messages", "input", "system", "contents", "prompt", "parts", "content"} {
		if member, found := members[name]; found {
			facts.ContextChars += stringRunes(member.Raw)
			images, audio := mediaParts(member.Raw)
			facts.HasImages = facts.HasImages || images
			facts.HasAudio = facts.HasAudio || audio
		}
	}
	facts.ToolNames = NormalizeToolNames(facts.ToolNames)
	return facts
}

// RequestFacts is the shape BodyFactsFor answers. HasTools and ContextChars keep
// their historical meaning; the other members are the newer read-only facts.
type RequestFacts struct {
	HasTools     bool
	ContextChars int
	HasImages    bool
	HasAudio     bool
	ToolNames    []string
}

func (facts RequestFacts) filters() (bool, int) {
	return facts.HasTools, facts.ContextChars
}

// declaredToolNames reads a tool array's declared names. OpenAI-style members
// nest the name under function, Claude and Responses carry it at the top.
func declaredToolNames(raw json.RawMessage) []string {
	var entries []struct {
		Name     string `json:"name"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = strings.TrimSpace(entry.Function.Name)
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

func mediaParts(raw string) (bool, bool) {
	hasImages := strings.Contains(raw, `"image_url"`) ||
		strings.Contains(raw, `"input_image"`) ||
		strings.Contains(raw, `"image_source"`)
	hasAudio := strings.Contains(raw, `"input_audio"`) ||
		strings.Contains(raw, `"audio_url"`) ||
		strings.Contains(raw, `"inline_audio"`)
	if strings.Contains(raw, `"inline_data"`) || strings.Contains(raw, `"inlineData"`) {
		if strings.Contains(raw, `"audio/`) {
			hasAudio = true
		} else {
			hasImages = true
		}
	}
	return hasImages, hasAudio
}

// The enclosing document has already been validated. Scan quoted tokens
// once, skipping member names, without building a tree or copying media.
func stringRunes(raw string) int {
	total := 0
	for {
		start := strings.IndexByte(raw, '"')
		if start < 0 {
			return total
		}
		token := gjson.Parse(raw[start:])
		raw = strings.TrimLeft(raw[start+len(token.Raw):], " \t\n\r")
		if !strings.HasPrefix(raw, ":") {
			total += utf8.RuneCountInString(token.Str)
		}
	}
}

func validateJSONValue(value json.RawMessage) error {
	if len(bytes.TrimSpace(value)) == 0 {
		return nil
	}
	if !json.Valid(value) {
		return errors.New("must be valid JSON")
	}
	return nil
}

func cloneHeaders(headers map[string][]string) map[string][]string {
	if headers == nil {
		return nil
	}
	cloned := make(map[string][]string, len(headers))
	for name, values := range headers {
		cloned[name] = append([]string(nil), values...)
	}
	return cloned
}

// Routing hint bounds. A tag or a channel hint beyond them would turn the hint
// into an unbounded filter, so both lists are cut to a fixed length.
const (
	routingTagLimit         = 16
	routingTagLength        = 64
	routingExcludeLimit     = 32
	policyMaxRetriesLimit   = 3
	policyMinTimeoutMs      = 5000
	policyMaxTimeoutMs      = 300000
	hookToolNameLimit       = 32
	hookToolNameLengthLimit = 128
)

func normalizeRoutingTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tags))
	kept := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || len(tag) > routingTagLength {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		kept = append(kept, tag)
		if len(kept) == routingTagLimit {
			break
		}
	}
	return kept
}

func normalizeExcludeChannels(channels []int) []int {
	if len(channels) == 0 {
		return nil
	}
	kept := make([]int, 0, len(channels))
	for _, channel := range channels {
		if channel <= 0 {
			continue
		}
		kept = append(kept, channel)
		if len(kept) == routingExcludeLimit {
			break
		}
	}
	return kept
}

// normalizePolicyOverride drops a policy the gateway would never apply, so a
// malformed value cannot silently change gateway behaviour.
func normalizePolicyOverride(policy *PolicyOverride) *PolicyOverride {
	if policy == nil {
		return nil
	}
	normalized := PolicyOverride{}
	switch policy.Safeguard {
	case "force", "skip":
		normalized.Safeguard = policy.Safeguard
	}
	if policy.MaxRetries != nil && *policy.MaxRetries >= 0 && *policy.MaxRetries <= policyMaxRetriesLimit {
		retries := *policy.MaxRetries
		normalized.MaxRetries = &retries
	}
	if policy.TimeoutMs != nil && *policy.TimeoutMs >= policyMinTimeoutMs && *policy.TimeoutMs <= policyMaxTimeoutMs {
		timeout := *policy.TimeoutMs
		normalized.TimeoutMs = &timeout
	}
	if normalized.Safeguard == "" && normalized.MaxRetries == nil && normalized.TimeoutMs == nil {
		return nil
	}
	return &normalized
}

// NormalizeToolNames keeps the declared tool names a script may read, cut to
// the length and count limits so a long tool list cannot grow the input
// unboundedly.
func NormalizeToolNames(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	kept := make([]string, 0, min(len(names), hookToolNameLimit))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if len(name) > hookToolNameLengthLimit {
			name = name[:hookToolNameLengthLimit]
		}
		kept = append(kept, name)
		if len(kept) == hookToolNameLimit {
			break
		}
	}
	return kept
}
