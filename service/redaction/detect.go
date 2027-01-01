package redaction

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

// detectorMarkerPrefix opens the marker the collecting walk leaves in place of
// a text the detector has to see. A NUL can never occur in a decoded JSON
// string, so a marker never collides with request content.
const detectorMarkerPrefix = "\x00SGD:"

const detectorMarkerSuffix = "\x00"

// rewriteDetected walks the document twice when a detector is installed. The
// collecting walk applies the builtin and custom rules exactly as the ordinary
// walk does and replaces every text it would redact with a marker; the detector
// runs once over those texts; the applying walk puts each recorded text back
// with its detector spans. Only text the ordinary walk would redact reaches the
// detector.
func (s *Session) rewriteDetected(ctx context.Context, raw []byte, document map[string]any, format Format) ([]byte, error) {
	collector := newDetectorCollector(s.detectors)
	collector.collecting = true
	s.collector = collector
	collected, err := s.walkNode(document, format, noScope, "", 0)
	if err != nil {
		return nil, err
	}
	collector.collecting = false
	collector.applying = true
	collector.remains = map[string]bool{}
	for _, text := range collector.texts {
		collector.remains[text] = true
	}
	if err := collector.ask(s, ctx); err != nil {
		return nil, err
	}
	rewritten, err := s.walkNode(collected, format, noScope, "", 0)
	if err != nil {
		return nil, err
	}
	s.collector = nil
	return s.finishRewritten(raw, rewritten, format)
}

// finishRewritten marshals a rewritten document, or answers the original body
// when neither a rule nor a detector span changed anything.
func (s *Session) finishRewritten(raw []byte, rewritten any, format Format) ([]byte, error) {
	if len(s.counts) == 0 {
		return raw, nil
	}
	if document, ok := rewritten.(map[string]any); ok && format == Claude {
		if safeguards, present := document["safeguards"]; present {
			// A rewritten transcript no longer matches the upstream classifier
			// context. Only the local judge may read its redacted copy.
			sanitized, err := json.Marshal(safeguards)
			if err != nil {
				return nil, ErrInvalidDocument
			}
			s.claudeSafeguards = sanitized
			delete(document, "safeguards")
		}
	}
	out, err := json.Marshal(rewritten)
	if err != nil {
		return nil, ErrInvalidDocument
	}
	if len(out) > MaxBodyBytes {
		return nil, ErrLimit
	}
	return out, nil
}

// detectorCollector answers the texts of one rewrite to the detector and keeps
// its spans for the applying walk.
type detectorCollector struct {
	hook SpanDetector
	// collecting is set during the collecting walk and asking during the
	// detector call; the applying walk runs with both unset.
	collecting bool
	asking     bool
	// texts holds every text the detector sees once, in walk order, and ids
	// holds the ID each text was handed to the detector with.
	texts []string
	ids   []int
	// spans answers the detector spans recorded for each text, and rules the
	// matches the collecting walk counted for it.
	spans map[string][]match
	rules map[string][]match
	// applying is set during the applying walk; remains names every text the
	// collecting walk left behind the running walk, so a rule finds nothing in
	// an already collected text and asks for its recorded matches by name.
	applying bool
	remains  map[string]bool
	// labels numbers the detector labels of this request. replacements keeps
	// every token the applying walk produced, in the order it produced them.
	labels       []string
	replacements []string
	// embedded maps a text carrying escaped markers to the text it stood for,
	// so the applying walk hands the markers back to the recorded text.
	embedded map[string]string
}

func newDetectorCollector(hook SpanDetector) *detectorCollector {
	return &detectorCollector{hook: hook, spans: map[string][]match{}, rules: map[string][]match{}}
}

// ruleMatch answers the recorded rules of a text being collected or of the
// text a marker stands for during the applying walk, and where the text came
// from.
func (c *detectorCollector) ruleMatch(text string) ([]match, bool) {
	if recorded, ok := c.marker(text); ok {
		if c.applying {
			return c.rulesFor(recorded), true
		}
		return nil, true
	}
	if c.collecting {
		return nil, true
	}
	return nil, false
}

// record answers the marker of a text the detector has to see, or the marker
// recorded before: the spans of a text apply to every occurrence of it.
func (c *detectorCollector) record(text string) string {
	index := indexOf(c.texts, text)
	if index < 0 {
		index = len(c.texts)
		c.texts = append(c.texts, text)
		c.ids = append(c.ids, index)
	}
	return detectorMarkerPrefix + strconv.Itoa(c.ids[index]) + detectorMarkerSuffix
}

// restore swaps the tokens the applying walk answers for the texts of the
// collecting walk back to their markers, so a rule matching a replacement
// never sees the replacement and no marker reaches the upstream. It answers
// false when a marker is left, which only a rule exempting a marker can cause.
func (c *detectorCollector) restore(value string) (string, bool) {
	for index, token := range c.replacements {
		value = strings.ReplaceAll(value, token, detectorMarkerPrefix+strconv.Itoa(index)+detectorMarkerSuffix)
	}
	return value, !strings.Contains(value, detectorMarkerPrefix)
}

// marker answers the text a marker stands for.
func (c *detectorCollector) marker(value string) (string, bool) {
	if !isDetectorMarker(value) {
		return "", false
	}

	number := value[len(detectorMarkerPrefix) : len(value)-len(detectorMarkerSuffix)]
	id, err := strconv.Atoi(number)
	if err != nil || id < 0 {
		return "", false
	}
	for index, candidate := range c.ids {
		if candidate == id {
			return c.texts[index], true
		}
	}
	return "", false
}

// seen answers whether a text was collected before the running walk.
func (c *detectorCollector) seen(text string) bool {
	return c.remains == nil || c.remains[text]
}

// ask hands every recorded text to the detector once and keeps its spans.
func (c *detectorCollector) ask(s *Session, ctx context.Context) error {
	if c.hook == nil || len(c.texts) == 0 {
		return nil
	}
	items := make([]ScanText, len(c.texts))
	for index, text := range c.texts {
		items[index] = ScanText{ID: c.ids[index], Scope: "document", Text: text}
	}
	c.asking = true
	spans, err := c.hook.Detect(ctx, items)
	c.asking = false
	if err != nil {
		return err
	}
	return s.registerExternal(c, spans)
}

// spanFor answers the detector spans recorded for text.
func (c *detectorCollector) spanFor(text string) []match {
	return append([]match(nil), c.spans[text]...)
}

// rulesFor answers the rule matches the collecting walk counted for text.
func (c *detectorCollector) rulesFor(text string) []match {
	return append([]match(nil), c.rules[text]...)
}

// decodedMarker answers the text an escaped marker inside value stands for.
func (c *detectorCollector) decodedMarker(value string) (string, bool) {
	if !strings.Contains(value, `\u0000SGD:`) || c.embedded == nil {
		return "", false
	}
	recorded, ok := c.embedded[value]
	return recorded, ok
}

// embeddedText replaces the escaped markers inside a rewritten embedded
// payload with the markers of the texts they stood for, and keeps the mapping
// so the applying walk hands them back to the recorded texts.
func (c *detectorCollector) embeddedText(markerText, walked string) (string, error) {
	if !strings.Contains(walked, `\u0000SGD:`) {
		return walked, nil
	}
	var decoded any
	decoder := json.NewDecoder(strings.NewReader(walked))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return "", ErrInvalidDocument
	}
	restored, ok := replaceEmbeddedMarkers(decoded)
	if !ok {
		return walked, nil
	}
	encoded, err := json.Marshal(restored)
	if err != nil {
		return "", ErrInvalidDocument
	}
	if c.embedded == nil {
		c.embedded = map[string]string{}
	}
	c.embedded[string(encoded)] = markerText
	return string(encoded), nil
}

// replaceEmbeddedMarkers swaps nested strings carrying escaped markers for a
// text made of the marker characters.
func replaceEmbeddedMarkers(node any) (any, bool) {
	found := false
	switch value := node.(type) {
	case string:
		if strings.Contains(value, `\u0000SGD:`) {
			found = true
			return strings.NewReplacer(`\u0000SGD:`, detectorMarkerPrefix, `\u0000`, detectorMarkerSuffix).Replace(value), true
		}
	case []any:
		for index, item := range value {
			replaced, ok := replaceEmbeddedMarkers(item)
			if ok {
				found = true
				value[index] = replaced
			}
		}
	case map[string]any:
		for field, item := range value {
			replaced, ok := replaceEmbeddedMarkers(item)
			if ok {
				found = true
				value[field] = replaced
			}
		}
	}
	return node, found
}

// keepRules remembers the rule matches of a text the detector has to see, so
// the applying walk counts them once, as the walk without a detector does.
func (c *detectorCollector) keepRules(text string, found []match) {
	if _, ok := c.rules[text]; !ok {
		c.rules[text] = append([]match(nil), found...)
	}
}

// registerSpan validates one span against its text and keeps it.
func (c *detectorCollector) registerSpan(span ExternalSpan) error {
	text, ok := c.byID(span.ID)
	if !ok {
		return ErrLimit
	}
	start, end, ok := utf16Range(text, span.Start, span.End)
	if !ok {
		return ErrLimit
	}
	c.spans[text] = append(c.spans[text], match{
		start: start, end: end, priority: hookPriorityBase + c.labelPriority(span.Label),
		restorable: span.Restorable, external: true, label: span.Label,
	})
	return nil
}

func (c *detectorCollector) byID(id int) (string, bool) {
	for index, candidate := range c.ids {
		if candidate == id {
			return c.texts[index], true
		}
	}
	return "", false
}

// labelPriority answers the synthetic priority of one validated label.
func (c *detectorCollector) labelPriority(label string) int {
	for index, known := range c.labels {
		if known == label {
			return index
		}
	}
	c.labels = append(c.labels, label)
	return len(c.labels) - 1
}

func indexOf(values []string, value string) int {
	for index, candidate := range values {
		if candidate == value {
			return index
		}
	}
	return -1
}

// isDetectorMarker reports whether text is exactly one marker the collecting
// walk could leave.
func isDetectorMarker(text string) bool {
	if !strings.HasPrefix(text, detectorMarkerPrefix) || !strings.HasSuffix(text, detectorMarkerSuffix) || len(text) == len(detectorMarkerPrefix)+len(detectorMarkerSuffix) {
		return false
	}
	for _, char := range text[len(detectorMarkerPrefix) : len(text)-len(detectorMarkerSuffix)] {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

// utf16Range converts a span in UTF-16 code units to a byte range. An offset
// inside a surrogate pair, or outside the text, is refused.
func utf16Range(text string, start, end int) (int, int, bool) {
	if start < 0 || start >= end {
		return 0, 0, false
	}
	byteStart, ok := utf16Offset(text, start)
	if !ok {
		return 0, 0, false
	}
	byteEnd, ok := utf16Offset(text, end)
	if !ok {
		return 0, 0, false
	}
	return byteStart, byteEnd, true
}

// utf16Offset answers the byte offset of a UTF-16 code unit offset; an offset
// that falls inside a surrogate pair is refused.
func utf16Offset(text string, target int) (int, bool) {
	units := 0
	for index, char := range text {
		if units == target {
			return index, true
		}
		if char >= 0x10000 {
			units += 2
		} else {
			units++
		}
		if units > target {
			return 0, false
		}
	}
	return len(text), units == target
}
