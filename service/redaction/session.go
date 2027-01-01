package redaction

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
)

const maxMatches = 2048
const maxRestoreBytes = 64 << 10
const maxRestorablePlaceholder = 32

type Session struct {
	claudeSafeguards []byte
	policy           *Policy
	key              []byte
	nonce            string
	tokens           map[string]string
	restore          map[string]string
	counts           map[string]int
	scanned          int
	matches          int
	restoreBytes     int
	restorePrefixes  map[string]struct{}
	// detectors holds the detector the caller installed; collector is the
	// collector answering the walk that is running.
	detectors SpanDetector
	// collector answers the walk that is running; it stays nil until the first
	// rewrite of the session installs a detector walk.
	collector *detectorCollector
	// restoreLeft is the byte budget every restorer of this session shares.
	restoreLeft       int
	restoreBudgetOnce sync.Once
}

// ScanText is one string a detector may locate spans in. ID is stable inside
// one request, Scope names the request area and Path is a JSON path.
type ScanText struct {
	ID    int    `json:"id"`
	Path  string `json:"path"`
	Scope string `json:"scope"`
	Text  string `json:"text"`
}

// ExternalSpan is a span a SpanDetector reports, in UTF-16 code units over the
// text it scanned.
type ExternalSpan struct {
	ID         int    `json:"id"`
	Start      int    `json:"start"`
	End        int    `json:"end"`
	Label      string `json:"label"`
	Restorable bool   `json:"restorable"`
}

// SpanDetector answers extra spans for the texts of one request. An error
// aborts the whole redaction.
type SpanDetector interface {
	Detect(ctx context.Context, texts []ScanText) ([]ExternalSpan, error)
}

// UseDetector installs the detector whose spans join the builtin and custom
// matches. It must run before the first rewrite of a session.
func (s *Session) UseDetector(d SpanDetector) {
	s.detectors = d
}

func (p *Policy) NewSession(fingerprintKey []byte) (*Session, error) {
	if p.strategy == "hmac_short" && len(fingerprintKey) < 16 {
		return nil, ErrInvalidDocument
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, ErrInvalidDocument
	}
	return &Session{policy: p, key: fingerprintKey, nonce: hex.EncodeToString(nonce[:]), tokens: map[string]string{}, restore: map[string]string{}, counts: map[string]int{}}, nil
}

type match struct {
	start, end, priority int
	restorable           bool
	// external selects a detector span instead of a rule of the policy, and
	// label names the detector label the span carries.
	external bool
	label    string
}

// hookPriorityBase keeps detector spans after every builtin and custom rule, so
// a detector span overlapping one of them keeps the builtin rule's label.
const hookPriorityBase = 1 << 20

// find answers the merged builtin and custom matches of text. A text the
// detector's collecting walk already paid for joins neither the scan budget nor
// the rule count a second time.
func (s *Session) find(text string) ([]match, error) {
	if collector := s.collector; collector != nil && collector.seen(text) {
		return mergeMatches(collector.rulesFor(text)), nil
	}
	if !s.chargeScan(text) {
		return nil, ErrLimit
	}
	found, err := s.ruleMatches(text)
	if err != nil {
		return nil, err
	}
	return mergeMatches(found), nil
}

// chargeScan adds text to the scan budget.
func (s *Session) chargeScan(text string) bool {
	if len(text) > MaxScanBytes-s.scanned {
		return false
	}
	s.scanned += len(text)
	return true
}

// ruleMatches answers the unmerged builtin and custom matches of text. While
// the applying walk of a detector runs, a text the collecting walk left keeps
// the matches counted there instead of paying for them twice.
func (s *Session) ruleMatches(text string) ([]match, error) {
	if collector := s.collector; collector != nil && collector.applying && collector.seen(text) {
		return collector.rulesFor(text), nil
	}
	return s.ruleMatchesUncached(text)
}

// ruleMatchesUncached answers the unmerged builtin and custom matches of text.
func (s *Session) ruleMatchesUncached(text string) ([]match, error) {
	var found []match
	for priority, item := range s.policy.rules {
		for _, indices := range item.pattern.FindAllStringSubmatchIndex(text, maxMatches-s.matches+1) {
			s.matches++
			if s.matches > maxMatches {
				return nil, ErrLimit
			}
			start, end := indices[item.group*2], indices[item.group*2+1]
			if start < 0 || start == end {
				continue
			}
			value := text[start:end]
			if item.valid != nil && !item.valid(value) {
				continue
			}
			if s.policy.exempt(value) {
				continue
			}
			found = append(found, match{start: start, end: end, priority: priority, restorable: item.restorable})
		}
	}
	return found, nil
}

// mergeMatches sorts matches by position and unions the overlapping ones. A
// union is never restored, because its boundaries covered more than either part
// and a credential or custom rule may sit in the wider value. The union keeps
// the lowest priority (the earlier builtin rule) and the label that belongs to
// it, and a builtin span always outranks a detector span.
func mergeMatches(found []match) []match {
	sort.SliceStable(found, func(i, j int) bool { return found[i].start < found[j].start })
	merged := found[:0]
	for _, current := range found {
		if len(merged) == 0 || current.start >= merged[len(merged)-1].end {
			merged = append(merged, current)
			continue
		}
		previous := &merged[len(merged)-1]
		previous.restorable = false
		if current.priority < previous.priority {
			previous.priority, previous.external, previous.label = current.priority, current.external, current.label
		}
		previous.end = max(previous.end, current.end)
	}
	return merged
}

// detect redacts text while a detector walk is running: the collecting walk
// records the text and leaves its marker, and the applying walk puts a recorded
// text back with the detector's spans.
func (s *Session) detect(collector *detectorCollector, text string) (string, []PreviewSegment, error) {
	if recorded, ok := collector.marker(text); ok {
		text = recorded
	} else if recorded, ok := collector.decodedMarker(text); ok {
		text = recorded
	}
	if collector.collecting {
		found, err := s.ruleMatchesUncached(text)
		if err != nil {
			return "", nil, err
		}
		collector.keepRules(text, found)
		marker := collector.record(text)
		return marker, nil, nil
	}
	return s.collectRecorded(collector, text)
}

// collectRecorded redacts a text recorded by the collecting walk: the rules of
// the text were counted there, so they are placed back without a second find,
// and the text joins the scan budget again, once.
func (s *Session) collectRecorded(collector *detectorCollector, text string) (string, []PreviewSegment, error) {
	spans := mergeMatches(append(collector.rulesFor(text), collector.spanFor(text)...))
	if !s.chargeScan(text) {
		return "", nil, ErrLimit
	}
	if len(spans) == 0 {
		return text, []PreviewSegment{{Text: text}}, nil
	}
	output, segments := s.replaceMatches(text, spans)
	collector.replacements = append(collector.replacements, replacements(segments)...)
	restored, ok := collector.restore(output)
	if restored == text || !ok {
		return output, segments, nil
	}
	// A rule matched a marker the text carried before: the restored text joins
	// the walk again so the upstream never sees the marker.
	return s.detect(collector, restored)
}

// replacements answers the tokens of a replaced text.
func replacements(segments []PreviewSegment) []string {
	tokens := []string{}
	for _, segment := range segments {
		if segment.Rule != "" {
			tokens = append(tokens, segment.Text)
		}
	}
	return tokens
}

// registerExternal validates the detector spans against the recorded texts and
// keeps them for the applying walk.
func (s *Session) registerExternal(collector *detectorCollector, spans []ExternalSpan) error {
	for _, span := range spans {
		if _, ok := s.spanLabel(span.Label); !ok {
			return ErrLimit
		}
		s.matches++
		if s.matches > maxMatches {
			return ErrLimit
		}
		if err := collector.registerSpan(span); err != nil {
			return err
		}
	}
	return nil
}

// spanLabel validates a detector label.
func (s *Session) spanLabel(label string) (string, bool) {
	if !ruleLabel.MatchString(label) {
		return "", false
	}
	return label, true
}

func (p *Policy) exempt(value string) bool {
	if p.literals[value] {
		return true
	}
	for _, pattern := range p.exceptions {
		location := pattern.FindStringIndex(value)
		if location != nil && location[0] == 0 && location[1] == len(value) {
			return true
		}
	}
	return false
}

func (s *Session) Matches(text string) (bool, error) {
	matches, err := s.find(text)
	return len(matches) > 0, err
}

func (s *Session) CheckControlIdentifiers(values ...string) error {
	matcher := Session{policy: s.policy}
	for _, value := range values {
		if value == "" {
			continue
		}
		matched, err := matcher.Matches(value)
		if err != nil {
			return err
		}
		if matched {
			return ErrInvalidDocument
		}
	}
	return nil
}

type PreviewSegment struct {
	Text string `json:"text"`
	Rule string `json:"rule,omitempty"`
}

func (s *Session) Redact(text string) (string, error) {
	output, _, err := s.redact(text)
	return output, err
}

func (s *Session) Preview(text string) (string, []PreviewSegment, error) {
	return s.redact(text)
}

// redact answers text with the builtin and custom rules, and the detector spans
// recorded for it while a detector's applying walk is running.
func (s *Session) redact(text string) (string, []PreviewSegment, error) {
	if active := s.collector; active != nil {
		return s.detect(active, text)
	}
	if !s.chargeScan(text) {
		return "", nil, ErrLimit
	}
	return s.collect(text)
}

// collect redacts text with the builtin and custom rules.
func (s *Session) collect(text string) (string, []PreviewSegment, error) {
	matches, err := s.ruleMatches(text)
	if err != nil {
		return "", nil, err
	}
	matches = mergeMatches(matches)
	if len(matches) == 0 {
		return text, []PreviewSegment{{Text: text}}, nil
	}
	output, segments := s.replaceMatches(text, matches)
	return output, segments, nil
}

// replaceMatches substitutes every match in value with its replacement and
// answers the plain and replaced segments in order.
func (s *Session) replaceMatches(value string, matches []match) (string, []PreviewSegment) {
	segments := []PreviewSegment{}
	var output strings.Builder
	offset := 0
	for _, span := range matches {
		plain := value[offset:span.start]
		output.WriteString(plain)
		item := s.ruleFor(span)
		s.counts[item.id]++
		replacement := s.replacement(item, value[span.start:span.end], span.restorable)
		output.WriteString(replacement)
		if plain != "" {
			segments = append(segments, PreviewSegment{Text: plain})
		}
		segments = append(segments, PreviewSegment{Text: replacement, Rule: item.id})
		offset = span.end
	}
	plain := value[offset:]
	output.WriteString(plain)
	if plain != "" {
		segments = append(segments, PreviewSegment{Text: plain})
	}
	return output.String(), segments
}

// ruleFor answers the rule a match is charged to: a detector span is the hook
// rule labelled with the detector label.
func (s *Session) ruleFor(span match) rule {
	if span.external {
		if span.label == "" {
			return rule{id: "hook", label: "HOOK"}
		}
		return rule{id: "hook", label: span.label}
	}
	return s.policy.rules[span.priority]
}

func (s *Session) replacement(item rule, value string, restorable bool) string {
	if item.replacement != "" {
		return item.replacement
	}
	switch s.policy.strategy {
	case "mask":
		return "[REDACTED_" + item.label + "]"
	case "hmac_short":
		mac := hmac.New(sha256.New, s.key)
		mac.Write([]byte(item.label))
		mac.Write([]byte{0})
		mac.Write([]byte(value))
		return "<" + item.label + "#" + hex.EncodeToString(mac.Sum(nil)[:6]) + ">"
	}
	canRestore := s.policy.restore && restorable
	lookup := fmt.Sprintf("%t\x00%s\x00%s", canRestore, item.label, value)
	if existing := s.tokens[lookup]; existing != "" {
		return existing
	}
	token := fmt.Sprintf("<%s_%s_%d>", item.label, s.nonce, len(s.tokens)+1)
	s.tokens[lookup] = token
	if canRestore && len(token) <= maxRestorablePlaceholder && len(value) <= maxRestoreBytes-s.restoreBytes {
		s.restore[token] = value
		s.restoreBytes += len(value)
	}
	return token
}

func (s *Session) Counts() map[string]int {
	copyOfCounts := make(map[string]int, len(s.counts))
	for key, value := range s.counts {
		copyOfCounts[key] = value
	}
	return copyOfCounts
}

// Restorer is owned by a single client text output item. It must never be used
// for tool arguments, logs, errors, or upstream-bound messages.
type Restorer struct {
	session   *Session
	pending   string
	remaining *int
}

// restoreBudget answers how many bytes the restorers of a response may still
// put back, so the ceiling covers the whole answer rather than one text.
func (s *Session) restoreBudget() int {
	s.restoreBudgetOnce.Do(func() {
		s.restoreLeft = maxRestoreBytes
	})
	return s.restoreLeft
}

func (s *Session) NewRestorer() *Restorer {
	s.restoreBudgetOnce.Do(func() { s.restoreLeft = maxRestoreBytes })
	return &Restorer{session: s, remaining: &s.restoreLeft}
}

func (s *Session) hasRestorePrefix(prefix string) bool {
	if s.restorePrefixes == nil {
		s.restorePrefixes = make(map[string]struct{})
		for token := range s.restore {
			for length := 1; length < len(token); length++ {
				s.restorePrefixes[token[:length]] = struct{}{}
			}
		}
	}
	_, exists := s.restorePrefixes[prefix]
	return exists
}

func (r *Restorer) Push(delta string, final bool) string {
	if len(r.session.restore) == 0 {
		return delta
	}
	text := r.pending + delta
	r.pending = ""
	var result strings.Builder
	for len(text) > 0 {
		start := strings.IndexByte(text, '<')
		if start < 0 {
			result.WriteString(text)
			break
		}
		result.WriteString(text[:start])
		text = text[start:]
		prefix := text[:min(len(text), maxRestorablePlaceholder)]
		if end := strings.IndexByte(prefix, '>'); end >= 0 {
			token := prefix[:end+1]
			if plain, ok := r.session.restore[token]; ok && len(plain) <= *r.remaining {
				result.WriteString(plain)
				*r.remaining -= len(plain)
				text = text[len(token):]
				continue
			}
		}
		if !final && len(text) < maxRestorablePlaceholder && r.session.hasRestorePrefix(text) {
			r.pending = strings.Clone(text)
			break
		}
		result.WriteByte('<')
		text = text[1:]
	}
	return result.String()
}
