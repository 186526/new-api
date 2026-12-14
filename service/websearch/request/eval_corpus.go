//go:build fetch_eval

package request

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// The fetch eval corpus is a set of recorded responses replayed offline. One
// snapshot is a directory holding three files:
//
//   - meta.json: what the target answered — the URL that was fetched, the URL
//     that served the body after redirects, the status, the content type and the
//     content encoding;
//   - body.raw: the response body exactly as it arrived, still compressed;
//   - gold.json: what a reader expects the fetch to answer, expressed as the
//     document title, phrases that must survive, phrases that must not leak,
//     minimum markdown structure and the outcome kind (content, an HTTP refusal,
//     or a page the fetch must refuse to serve).
//
// The corpus lives under testdata/fetch-eval; eval_corpus_test.go replays it.
// The build tag keeps the harness out of the ordinary test run and out of the
// binary, since it reads files and exists only for evaluation.

// evalExpectContent marks a snapshot the fetch must extract: it is scored on
// content recall, noise leakage, markdown structure and title.
const evalExpectContent = "content"

// evalExpectHTTPError marks a snapshot whose target answered non-2xx, such as a
// 403. The fetch must fail with that status instead of extracting the error page.
const evalExpectHTTPError = "http_error"

// evalExpectRefused marks a snapshot whose target answered 200 with a bot gate
// rather than a document, such as a Cloudflare challenge. The fetch must report
// that it read nothing rather than serving the gate as the page.
const evalExpectRefused = "refused"

// evalMeta records the response a snapshot replays.
type evalMeta struct {
	URL             string `json:"url"`
	FinalURL        string `json:"final_url"`
	Status          int    `json:"status"`
	ContentType     string `json:"content_type"`
	ContentEncoding string `json:"content_encoding"`
	CapturedAt      string `json:"captured_at"`
	// Source names where the page came from; Note says what the page exercises.
	Source string `json:"source"`
	Note   string `json:"note"`
}

// evalGold records what the fetch is expected to answer for a snapshot.
type evalGold struct {
	Kind           string        `json:"kind"`
	Status         int           `json:"status,omitempty"`
	Title          string        `json:"title"`
	MustContain    []string      `json:"must_contain"`
	MustNotContain []string      `json:"must_not_contain"`
	Structure      evalStructure `json:"structure"`
	// KnownGap records a defect the snapshot cannot yet pass for. Kind and the
	// other expectations above stay at the desired outcome; while KnownGap is
	// present the test scores the snapshot against Observed instead, so the suite
	// is green on the defect it documents. The marker expires two ways: the fetch
	// stops matching Observed, or it starts meeting the top-level gold, which is
	// what a fix that only prunes the leaked text produces. Either failure is the
	// signal to fix the expectations and delete the field, so the marker cannot
	// outlive the defect or hide the next regression.
	KnownGap *evalKnownGap `json:"known_gap,omitempty"`
}

// evalKnownGap is a recorded defect: what the fetch does today where gold expects
// otherwise, and why.
type evalKnownGap struct {
	// Observed is the expectation the fetch currently meets, written in the same
	// shape as the surrounding gold fields for the observed outcome.
	Observed evalGold `json:"observed"`
	Reason   string   `json:"reason"`
}

// effective is the expectation the test scores against right now.
func (g evalGold) effective() evalGold {
	if g.KnownGap != nil {
		return g.KnownGap.Observed
	}
	return g
}

// evalGapState says what a replay did to a recorded gap.
type evalGapState int

const (
	// evalGapOpen: the fetch still matches known_gap.observed and still misses
	// the top-level gold, so the defect is there and the marker is current.
	evalGapOpen evalGapState = iota
	// evalGapFixed: the fetch meets the top-level gold, so the defect is gone.
	// A marker that only waited for observed to stop matching would stay green
	// here whenever the fix removed leaked text; the marker must be deleted.
	evalGapFixed
	// evalGapMoved: the fetch matches neither expectation, so the behaviour
	// moved somewhere new and someone has to look at it.
	evalGapMoved
)

// classifyEvalGap decides whether a replay still leaves a recorded gap open.
//
// The two outcomes are not enough: a fix that prunes the leaking block keeps
// every observed phrase and merely drops its must_not_contain entries, so the
// observed score stays clean while the desired one starts to pass. Only a
// replay that passes the desired expectation proves the defect gone.
func classifyEvalGap(observed, desired evalScore) evalGapState {
	if desired.ok() {
		return evalGapFixed
	}
	if observed.ok() {
		return evalGapOpen
	}
	return evalGapMoved
}

// evalStructure holds the least markdown structure a correct answer carries. A
// threshold of zero is not checked.
type evalStructure struct {
	Headings  int `json:"headings"`
	Fences    int `json:"fences"`
	TableRows int `json:"table_rows"`
	Links     int `json:"links"`
}

// evalSnapshot is one loaded corpus entry.
type evalSnapshot struct {
	Name string
	Meta evalMeta
	Gold evalGold
	Body []byte
}

// pageURL is the URL extraction resolves relative links and the title's site
// suffix against. It is the requested URL, not the one that answered after a
// redirect: localRequester.extract hands extractLocalHTML the parsed target it
// was called with, so a replay that used the final URL would score a base the
// production path never uses. final_url in meta.json is documentation of where
// the capture landed.
func (s evalSnapshot) pageURL() string {
	return s.Meta.URL
}

// loadEvalCorpus reads every snapshot directory under root, in name order.
func loadEvalCorpus(root string) ([]evalSnapshot, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read eval corpus %s: %w", root, err)
	}
	snapshots := make([]evalSnapshot, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		snapshot, err := loadEvalSnapshot(filepath.Join(root, entry.Name()))
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	if len(snapshots) == 0 {
		return nil, fmt.Errorf("eval corpus %s holds no snapshot directory", root)
	}
	return snapshots, nil
}

// loadEvalSnapshot reads one snapshot directory.
func loadEvalSnapshot(dir string) (evalSnapshot, error) {
	name := filepath.Base(dir)
	var meta evalMeta
	if err := decodeEvalJSON(filepath.Join(dir, "meta.json"), &meta); err != nil {
		return evalSnapshot{}, fmt.Errorf("snapshot %s meta: %w", name, err)
	}
	var gold evalGold
	if err := decodeEvalJSON(filepath.Join(dir, "gold.json"), &gold); err != nil {
		return evalSnapshot{}, fmt.Errorf("snapshot %s gold: %w", name, err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "body.raw"))
	if err != nil {
		return evalSnapshot{}, fmt.Errorf("snapshot %s body: %w", name, err)
	}
	if len(body) == 0 {
		return evalSnapshot{}, fmt.Errorf("snapshot %s holds an empty body", name)
	}
	return evalSnapshot{Name: name, Meta: meta, Gold: gold, Body: body}, nil
}

func decodeEvalJSON[T any](path string, value *T) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, value); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

// validate reports a snapshot whose files cannot be replayed or scored, so a
// hand-added directory fails loudly instead of scoring as a silent zero.
func (s evalSnapshot) validate() error {
	var problems []string
	if strings.TrimSpace(s.Meta.URL) == "" {
		problems = append(problems, "meta.json names no url")
	}
	if s.Meta.Status == 0 {
		problems = append(problems, "meta.json names no status")
	}
	if strings.TrimSpace(s.Meta.ContentType) == "" {
		problems = append(problems, "meta.json names no content type")
	}
	if gap := s.Gold.KnownGap; gap != nil {
		if strings.TrimSpace(gap.Reason) == "" {
			problems = append(problems, "known_gap names no reason")
		}
		if gap.Observed.Kind == "" {
			problems = append(problems, "known_gap names no observed kind")
		}
	}
	switch s.Gold.Kind {
	case evalExpectContent:
		if s.Gold.Status != 0 {
			problems = append(problems, "a content snapshot carries a gold status")
		}
		if len(s.Gold.MustContain) == 0 {
			problems = append(problems, "a content snapshot names no must_contain phrase")
		}
	case evalExpectHTTPError:
		if s.Gold.Status == 0 {
			problems = append(problems, "an http_error snapshot names no expected status")
		}
	case evalExpectRefused:
	default:
		problems = append(problems, fmt.Sprintf("gold kind %q is not one of %s, %s, %s",
			s.Gold.Kind, evalExpectContent, evalExpectHTTPError, evalExpectRefused))
	}
	if len(problems) > 0 {
		return fmt.Errorf("snapshot %s: %s", s.Name, strings.Join(problems, "; "))
	}
	return nil
}

// evalReplayTransport answers every request with the recorded response. It is a
// RoundTripper rather than a stub server so the replay reads the real
// localRequester.extract: URL validation, status handling, readLocalBody,
// decodeLocalHTML and extractLocalHTML all run on the recorded bytes.
//
// A capture that followed a redirect replays as the final response at the
// requested URL. The fetch hands extractLocalHTML the URL it was called with,
// not the one that answered, so replaying this way gives extraction exactly the
// input production gives it.
type evalReplayTransport struct {
	status int
	header http.Header
	body   []byte
}

func (t evalReplayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode:    t.status,
		Status:        fmt.Sprintf("%d %s", t.status, http.StatusText(t.status)),
		Header:        t.header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(t.body)),
		ContentLength: int64(len(t.body)),
		Request:       req,
	}, nil
}

// replayEvalFetch runs a snapshot through the whole local fetch path. It calls
// extract rather than Fetch on purpose: Fetch stores its answer in the shared
// cache, and an eval must neither read nor write another test's entries.
func replayEvalFetch(snapshot evalSnapshot, limit int64) (localPage, error) {
	client := &http.Client{Transport: evalReplayTransport{
		status: snapshot.Meta.Status,
		header: evalRecordedHeader(snapshot.Meta),
		body:   snapshot.Body,
	}}
	return localRequester{client: client}.extract(context.Background(), snapshot.Meta.URL, limit)
}

// replayEvalStages runs the recorded body through the three functions the fetch
// composes, so the corpus pins the extraction itself even when the code around
// it moves. It mirrors the HTML branch of localRequester.extract; a snapshot
// recorded under another media type is left to replayEvalFetch.
func replayEvalStages(snapshot evalSnapshot, limit int64) (localPage, error) {
	header := evalRecordedHeader(snapshot.Meta)
	if mediaType := common.MediaTypeOf(header.Get("Content-Type")); mediaType != "text/html" {
		return localPage{}, fmt.Errorf("snapshot %s holds %q, not text/html", snapshot.Name, mediaType)
	}
	response := &http.Response{
		StatusCode: snapshot.Meta.Status,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(snapshot.Body)),
	}
	body, err := readLocalBody(response, limit)
	if err != nil {
		return localPage{}, fmt.Errorf("snapshot %s read body: %w", snapshot.Name, err)
	}
	pageURL, err := url.Parse(snapshot.pageURL())
	if err != nil {
		return localPage{}, fmt.Errorf("snapshot %s url: %w", snapshot.Name, err)
	}
	return extractLocalHTML(decodeLocalHTML(body, header.Get("Content-Type")), pageURL)
}

func evalRecordedHeader(meta evalMeta) http.Header {
	header := http.Header{}
	if meta.ContentType != "" {
		header.Set("Content-Type", meta.ContentType)
	}
	if meta.ContentEncoding != "" {
		header.Set("Content-Encoding", meta.ContentEncoding)
	}
	return header
}

// evalScore is the result of scoring one snapshot against its gold file.
type evalScore struct {
	Name         string
	Kind         string
	ContentChars int

	RecallFound int
	RecallTotal int
	Missing     []string

	Leaked     []string
	NoiseTotal int

	Structure      evalStructure
	StructureShort []string

	TitleGot string

	FetchError string
	Problems   []string
}

// report renders one snapshot's score as the line the test log carries.
func (s evalScore) report() string {
	verdict := "clean"
	if !s.ok() {
		verdict = "FAIL: " + strings.Join(s.Problems, "; ")
	}
	line := fmt.Sprintf("%-24s %-10s %6d chars  recall %d/%d  noise %d/%d  title %q",
		s.Name, s.Kind, s.ContentChars, s.RecallFound, s.RecallTotal,
		s.NoiseTotal-len(s.Leaked), s.NoiseTotal, s.TitleGot)
	if s.Kind == evalExpectContent {
		line += fmt.Sprintf("  structure %d headings/%d fences/%d rows/%d links",
			s.Structure.Headings, s.Structure.Fences, s.Structure.TableRows, s.Structure.Links)
	}
	if s.FetchError != "" {
		line += fmt.Sprintf("  error %q", s.FetchError)
	}
	return line + "  " + verdict
}

func (s evalScore) ok() bool { return len(s.Problems) == 0 }

// scoreEvalSnapshot scores one replayed snapshot against one expectation. The
// expectation kind decides which dimensions apply: a content snapshot is scored
// on recall, noise, structure and title; a refusal is scored on whether the
// fetch honestly reported it instead of answering.
func scoreEvalSnapshot(name string, gold evalGold, page localPage, fetchErr error) evalScore {
	switch gold.Kind {
	case evalExpectHTTPError:
		return scoreEvalHTTPError(name, gold, page, fetchErr)
	case evalExpectRefused:
		return scoreEvalRefusal(name, gold, page, fetchErr)
	default:
		return scoreEvalContent(name, gold, page, fetchErr)
	}
}

func scoreEvalContent(name string, gold evalGold, page localPage, fetchErr error) evalScore {
	score := evalScore{
		Name:         name,
		Kind:         gold.Kind,
		RecallTotal:  len(gold.MustContain),
		NoiseTotal:   len(gold.MustNotContain),
		TitleGot:     page.Title,
		ContentChars: len(page.Content),
	}
	if fetchErr != nil {
		score.FetchError = fetchErr.Error()
		score.Problems = append(score.Problems, fmt.Sprintf("the fetch failed: %v", fetchErr))
		return score
	}
	for _, phrase := range gold.MustContain {
		if strings.Contains(page.Content, phrase) {
			score.RecallFound++
			continue
		}
		score.Missing = append(score.Missing, phrase)
	}
	if len(score.Missing) > 0 {
		score.Problems = append(score.Problems,
			fmt.Sprintf("content recall %d/%d, missing %s",
				score.RecallFound, score.RecallTotal, strings.Join(quoteEvalPhrases(score.Missing), ", ")))
	}
	score.Leaked = evalPhrasesPresent(gold.MustNotContain, page.Content)
	if len(score.Leaked) > 0 {
		score.Problems = append(score.Problems,
			fmt.Sprintf("noise leaked %s", strings.Join(quoteEvalPhrases(score.Leaked), ", ")))
	}
	score.Structure = evalMarkdownCounts(page.Content)
	score.StructureShort = gold.Structure.shortfalls(score.Structure)
	if len(score.StructureShort) > 0 {
		score.Problems = append(score.Problems,
			fmt.Sprintf("markdown structure short: %s", strings.Join(score.StructureShort, ", ")))
	}
	if page.Title != gold.Title {
		score.Problems = append(score.Problems,
			fmt.Sprintf("title is %q, want %q", page.Title, gold.Title))
	}
	return score
}

func scoreEvalHTTPError(name string, gold evalGold, page localPage, fetchErr error) evalScore {
	score := evalScore{
		Name:         name,
		Kind:         gold.Kind,
		ContentChars: len(page.Content),
	}
	if fetchErr == nil {
		score.Leaked = evalPhrasesPresent(gold.MustNotContain, page.Content)
		score.Problems = append(score.Problems,
			fmt.Sprintf("the fetch answered content for a target that returned %d", gold.Status))
		return score
	}
	score.FetchError = fetchErr.Error()
	status, ok := FetchAnswerStatus(fetchErr)
	switch {
	case !ok:
		score.Problems = append(score.Problems,
			fmt.Sprintf("the fetch failed without reporting the target status: %v", fetchErr))
	case status != gold.Status:
		score.Problems = append(score.Problems,
			fmt.Sprintf("the fetch reported status %d, want %d", status, gold.Status))
	}
	return score
}

func scoreEvalRefusal(name string, gold evalGold, page localPage, fetchErr error) evalScore {
	score := evalScore{
		Name:         name,
		Kind:         gold.Kind,
		ContentChars: len(page.Content),
	}
	if fetchErr == nil {
		score.Leaked = evalPhrasesPresent(gold.MustNotContain, page.Content)
		score.Problems = append(score.Problems, "the fetch served the bot gate as the page")
		return score
	}
	score.FetchError = fetchErr.Error()
	if !errors.Is(fetchErr, abstract.ErrEmptyContent) {
		score.Problems = append(score.Problems,
			fmt.Sprintf("the fetch failed with %v, want %v", fetchErr, abstract.ErrEmptyContent))
	}
	return score
}

// shortfalls lists every structure threshold the answer did not reach.
func (g evalStructure) shortfalls(got evalStructure) []string {
	var short []string
	check := func(name string, want, actual int) {
		if want > 0 && actual < want {
			short = append(short, fmt.Sprintf("%s %d<%d", name, actual, want))
		}
	}
	check("headings", g.Headings, got.Headings)
	check("fences", g.Fences, got.Fences)
	check("table rows", g.TableRows, got.TableRows)
	check("links", g.Links, got.Links)
	return short
}

// evalMarkdownCounts measures the structure a rendered answer holds. Headings
// and links inside a fence are code, not structure, so the count skips them.
func evalMarkdownCounts(content string) evalStructure {
	var counts evalStructure
	inFence := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if !inFence {
				counts.Fences++
			}
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if evalHeadingLevel(trimmed) > 0 {
			counts.Headings++
		}
		if strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") {
			counts.TableRows++
		}
		counts.Links += strings.Count(trimmed, "](")
	}
	return counts
}

// evalHeadingLevel reports the ATX heading level of a trimmed line, or zero for
// a line that is not a heading. A lone "#" is not a heading: the renderer never
// writes one, and a line of shell comments inside a fence is skipped before it
// reaches here.
func evalHeadingLevel(trimmed string) int {
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || level == len(trimmed) || trimmed[level] != ' ' {
		return 0
	}
	return level
}

func evalPhrasesPresent(phrases []string, content string) []string {
	var present []string
	for _, phrase := range phrases {
		if strings.Contains(content, phrase) {
			present = append(present, phrase)
		}
	}
	return present
}

func quoteEvalPhrases(phrases []string) []string {
	quoted := make([]string, 0, len(phrases))
	for _, phrase := range phrases {
		quoted = append(quoted, fmt.Sprintf("%q", phrase))
	}
	return quoted
}
