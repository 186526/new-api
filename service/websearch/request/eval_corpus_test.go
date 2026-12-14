//go:build fetch_eval

package request

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
)

// TestFetchEvalCorpus replays every recorded page through the local fetch and
// scores the answer against gold.json. It is the regression gate for the fetch
// extractor: a change that drops article text, serves page chrome or loses the
// title shows up here as a named snapshot instead of as a complaint about a
// live site.
//
// Run it with:
//
//	go test -tags fetch_eval ./service/websearch/request/ -run TestFetchEvalCorpus -v
func TestFetchEvalCorpus(t *testing.T) {
	snapshots, err := loadEvalCorpus(evalCorpusRoot)
	if err != nil {
		t.Fatal(err)
	}
	limit := int64(websearch_setting.Get().LocalFetchMaxBytes)

	var (
		clean     int
		knownGaps []string
		staleGaps []string
		failures  []string
	)
	for _, snapshot := range snapshots {
		if err := snapshot.validate(); err != nil {
			failures = append(failures, err.Error())
			continue
		}

		page, fetchErr := replayEvalFetch(snapshot, limit)
		// A recorded gap keeps the desired outcome in gold and scores against the
		// observed one, so the suite is green on the documented defect and fails
		// the moment the fetch no longer matches the record.
		gold := snapshot.Gold.effective()
		if gold.Kind == evalExpectContent {
			// A content snapshot must answer the same whether the fetch is run
			// whole or its three stages are called one by one; a divergence means
			// the corpus stopped exercising the production composition.
			stagePage, stageErr := replayEvalStages(snapshot, limit)
			if stageErr != nil || stagePage.Title != page.Title || stagePage.Content != page.Content {
				failures = append(failures, fmt.Sprintf(
					"%s: the staged replay differs from the fetch (stage error %v, title %q, %d chars)",
					snapshot.Name, stageErr, stagePage.Title, len(stagePage.Content)))
			}
		}

		score := scoreEvalSnapshot(snapshot.Name, gold, page, fetchErr)
		t.Logf("%s\n%s", score.report(), snapshot.Meta.Note)

		gap := snapshot.Gold.KnownGap
		// The desired expectation is scored beside the observed one, so a reader
		// sees what the snapshot is meant to prove once the gap closes, and so a
		// fix that only removes leaked text expires the marker.
		var desired evalScore
		if gap != nil {
			desired = scoreEvalSnapshot(snapshot.Name, snapshot.Gold, page, fetchErr)
			t.Logf("  desired outcome %q: %s", snapshot.Gold.Kind, strings.Join(desired.Problems, "; "))
		}
		switch {
		case gap == nil && score.ok():
			clean++
		case gap == nil:
			failures = append(failures, fmt.Sprintf("%s: %s",
				snapshot.Name, strings.Join(score.Problems, "; ")))
		default:
			switch classifyEvalGap(score, desired) {
			case evalGapFixed:
				staleGaps = append(staleGaps, fmt.Sprintf(
					"%s: the defect is gone, the fetch now meets the top-level gold; keep that expectation and delete known_gap",
					snapshot.Name))
			case evalGapMoved:
				// The behaviour moved without meeting either expectation, so the
				// recorded defect no longer describes the page and needs a fresh
				// look before the gold is updated.
				staleGaps = append(staleGaps, fmt.Sprintf(
					"%s: the fetch no longer matches known_gap.observed (%s); fix gold and delete known_gap, or re-record the gap",
					snapshot.Name, strings.Join(score.Problems, "; ")))
			default:
				knownGaps = append(knownGaps, fmt.Sprintf("%s: %s", snapshot.Name, gap.Reason))
			}
		}
	}

	t.Logf("corpus: %d snapshots, %d clean, %d known gaps, %d failures",
		len(snapshots), clean, len(knownGaps), len(failures)+len(staleGaps))
	if len(knownGaps) > 0 {
		// A recorded gap is a defect the corpus documents rather than one it
		// hides; the extraction owner sees it here and in the review of the
		// matching gold.json.
		t.Logf("known gaps:\n  %s", strings.Join(knownGaps, "\n  "))
	}
	failures = append(failures, staleGaps...)
	if len(failures) > 0 {
		t.Fatalf("fetch eval failures:\n  %s", strings.Join(failures, "\n  "))
	}
}

// TestFetchEvalCapture records live pages into the corpus. It is off unless
// FETCH_EVAL_CAPTURE is set, because it reaches the network and writes files:
//
//	FETCH_EVAL_CAPTURE=1 go test -tags fetch_eval ./service/websearch/request/ -run TestFetchEvalCapture -v
//
// Seeds come from testdata/fetch-eval/seeds.json. A seed whose directory already
// exists is skipped, so a re-run never overwrites a reviewed snapshot. A new
// snapshot is written without gold.json: the gold phrases have to be read from
// the extractor's own answer and checked by hand, which is what makes them a
// regression expectation rather than a photograph of current behaviour.
func TestFetchEvalCapture(t *testing.T) {
	if os.Getenv("FETCH_EVAL_CAPTURE") != "1" {
		t.Skip("set FETCH_EVAL_CAPTURE=1 to record snapshots")
	}
	seeds, err := loadEvalSeeds(filepath.Join(evalCorpusRoot, evalSeedFile))
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	for _, seed := range seeds {
		dir := filepath.Join(evalCorpusRoot, seed.Name)
		if _, err := os.Stat(dir); err == nil {
			t.Logf("%s: already recorded, kept", seed.Name)
			continue
		}
		snapshot, err := captureEvalSnapshot(client, seed)
		if err != nil {
			t.Errorf("%s: %v", seed.Name, err)
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Errorf("%s: %v", seed.Name, err)
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, "body.raw"), snapshot.Body, 0o644); err != nil {
			t.Errorf("%s: %v", seed.Name, err)
			continue
		}
		meta, err := json.MarshalIndent(snapshot.Meta, "", "  ")
		if err != nil {
			t.Errorf("%s: %v", seed.Name, err)
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, "meta.json"), append(meta, '\n'), 0o644); err != nil {
			t.Errorf("%s: %v", seed.Name, err)
			continue
		}
		t.Logf("%s: recorded %d bytes, status %d, %s — write gold.json before it counts",
			seed.Name, len(snapshot.Body), snapshot.Meta.Status, snapshot.Meta.ContentType)
	}
}

// TestFetchEvalScorer pins the scoring rules on synthetic answers, so a broken
// scorer cannot turn a real regression green.
func TestFetchEvalScorer(t *testing.T) {
	gold := evalGold{
		Kind:           evalExpectContent,
		Title:          "A page",
		MustContain:    []string{"the body", "second phrase"},
		MustNotContain: []string{"page chrome"},
		Structure:      evalStructure{Headings: 1, Fences: 1, TableRows: 2, Links: 1},
	}
	good := localPage{Title: "A page", Content: "# A page\n\n" +
		"the body and the second phrase\n\n" +
		"```\nx\n```\n\n| a | b |\n| --- | --- |\n| 1 | 2 |\n\n[a](https://example.com)\n"}
	if score := scoreEvalSnapshot("synthetic", gold, good, nil); !score.ok() {
		t.Fatalf("a correct answer scored as failing: %s", strings.Join(score.Problems, "; "))
	}

	cases := []struct {
		name  string
		page  localPage
		check string
	}{
		{"missing phrase", localPage{Title: "A page", Content: "# A page\n\nthe body\n"},
			"content recall 1/2"},
		{"leaked chrome", localPage{Title: "A page", Content: "# A page\n\nthe body and the second phrase\n\npage chrome\n"},
			"noise leaked"},
		{"wrong title", localPage{Title: "Another page", Content: good.Content},
			"title is"},
	}
	for _, testCase := range cases {
		score := scoreEvalSnapshot("synthetic", gold, testCase.page, nil)
		if score.ok() {
			t.Errorf("%s: a bad answer scored clean", testCase.name)
			continue
		}
		if joined := strings.Join(score.Problems, "; "); !strings.Contains(joined, testCase.check) {
			t.Errorf("%s: problems %q do not mention %q", testCase.name, joined, testCase.check)
		}
	}

	refusal := evalGold{Kind: evalExpectRefused}
	if score := scoreEvalSnapshot("gate", refusal, localPage{Content: "gate text"}, abstract.ErrEmptyContent); !score.ok() {
		t.Fatalf("an honest refusal scored as failing: %s", strings.Join(score.Problems, "; "))
	}
	if score := scoreEvalSnapshot("gate", refusal, localPage{Content: "gate text"}, nil); score.ok() {
		t.Fatal("serving a bot gate as the page scored clean")
	}

	denied := evalGold{Kind: evalExpectHTTPError, Status: 403}
	if score := scoreEvalSnapshot("denied", denied, localPage{}, localFetchStatusError{URL: "x", StatusCode: 403}); !score.ok() {
		t.Fatalf("a matching refusal status scored as failing: %s", strings.Join(score.Problems, "; "))
	}
	if score := scoreEvalSnapshot("denied", denied, localPage{}, localFetchStatusError{URL: "x", StatusCode: 429}); score.ok() {
		t.Fatal("a wrong refusal status scored clean")
	}
}

// TestFetchEvalKnownGap pins the marker mechanics: a recorded gap keeps the
// desired outcome in gold, scores the observed one, and expires both when the
// fetch stops matching what the marker recorded and when it starts meeting the
// top-level gold. The second case is the one a prune-only fix produces: the
// observed expectation still holds, so only the desired score can show it.
func TestFetchEvalKnownGap(t *testing.T) {
	gold := evalGold{
		Kind:           evalExpectContent,
		Title:          "A page",
		MustContain:    []string{"the body"},
		MustNotContain: []string{"Previous topic", "Next topic"},
		Structure:      evalStructure{Headings: 1},
		KnownGap: &evalKnownGap{
			Observed: evalGold{
				Kind: evalExpectContent, Title: "A page",
				MustContain: []string{"the body"}, MustNotContain: []string{"Navigation"},
				Structure: evalStructure{Headings: 1},
			},
			Reason: "the related block is not pruned, so the topic links leak",
		},
	}
	if state := classifyEvalGap(
		scoreEvalSnapshot("gap", gold.effective(), leakingPage, nil),
		scoreEvalSnapshot("gap", gold, leakingPage, nil)); state != evalGapOpen {
		t.Fatalf("a replay that still leaks the topic links scored as state %d, want open", state)
	}

	// The fix prunes the leaking block. Every observed phrase survives and the
	// must_not_contain entry the marker recorded is still absent, so the observed
	// score is clean; only the desired score shows the defect is gone.
	fixed := localPage{Title: "A page", Content: "# A page\n\nthe body\n"}
	observed := scoreEvalSnapshot("gap", gold.effective(), fixed, nil)
	if !observed.ok() {
		t.Fatalf("the fixture does not reproduce the false green: observed scored %s",
			strings.Join(observed.Problems, "; "))
	}
	if state := classifyEvalGap(observed, scoreEvalSnapshot("gap", gold, fixed, nil)); state != evalGapFixed {
		t.Fatalf("a pruned answer scored as state %d, want fixed", state)
	}

	moved := localPage{Title: "A page", Content: "# A page\n\nsomething else\n"}
	if state := classifyEvalGap(
		scoreEvalSnapshot("gap", gold.effective(), moved, nil),
		scoreEvalSnapshot("gap", gold, moved, nil)); state != evalGapMoved {
		t.Fatalf("an answer matching neither expectation scored as state %d, want moved", state)
	}

	refusal := evalGold{
		Kind: evalExpectRefused,
		KnownGap: &evalKnownGap{
			Observed: evalGold{Kind: evalExpectContent, Title: "nowsecure.nl", MustContain: []string{"NOWSECURE"}},
			Reason:   "a 200 Turnstile gate is answered as a 60-char page",
		},
	}
	if refusal.effective().Kind != evalExpectContent {
		t.Fatalf("effective kind = %q, want the observed %q", refusal.effective().Kind, evalExpectContent)
	}
	if state := classifyEvalGap(
		scoreEvalSnapshot("gate", refusal.effective(), gatePage, nil),
		scoreEvalSnapshot("gate", refusal, gatePage, nil)); state != evalGapOpen {
		t.Fatalf("a gate served as a page scored as state %d, want open", state)
	}
	if state := classifyEvalGap(
		scoreEvalSnapshot("gate", refusal.effective(), localPage{}, abstract.ErrEmptyContent),
		scoreEvalSnapshot("gate", refusal, localPage{}, abstract.ErrEmptyContent)); state != evalGapFixed {
		t.Fatalf("an honest refusal under a gate marker scored as state %d, want fixed", state)
	}
}

const evalCorpusRoot = "testdata/fetch-eval"

// leakingPage is the Sphinx answer as recorded: the related block is not pruned,
// so its topic links sit after the article body.
var leakingPage = localPage{
	Title: "A page",
	Content: "# A page\n\nthe body\n\n#### Previous topic\n\n- [Coroutines and tasks](https://docs.python.org/3/library/asyncio-task.html)\n\n" +
		"#### Next topic\n\n- [Coroutines](https://docs.python.org/3/library/asyncio-task.html#coroutines)\n",
}

// gatePage is a Cloudflare challenge answered as a document.
var gatePage = localPage{Title: "nowsecure.nl", Content: "## NOWSECURE\n\n### by nodriver"}

const evalSeedFile = "seeds.json"

// evalCaptureMaxWireBytes bounds one capture. It is larger than the largest page
// the fetch reads so a compressed body is never cut before readLocalBody sees it;
// the page limit itself is applied by the replay after decompression.
const evalCaptureMaxWireBytes = 16 << 20

// evalSeed is one page to record. The name becomes the snapshot directory, so it
// is written here rather than derived from the URL: a redirect target or a
// query string would make a host's own naming the corpus directory's name.
type evalSeed struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Note   string `json:"note"`
	Source string `json:"source"`
}

func loadEvalSeeds(path string) ([]evalSeed, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("read eval seeds %s: %w", path, err)
	}
	var seeds []evalSeed
	if err := decodeEvalJSON(path, &seeds); err != nil {
		return nil, err
	}
	for _, seed := range seeds {
		if strings.TrimSpace(seed.Name) == "" || strings.TrimSpace(seed.URL) == "" {
			return nil, fmt.Errorf("eval seeds %s hold an entry without a name or a url", path)
		}
	}
	return seeds, nil
}

// captureEvalSnapshot reads one page the way the fetch would, and keeps the
// bytes as they arrived. The request sends the fetch's own headers, because a
// capture taken with another Accept-Encoding or user agent records a different
// response than a live fetch receives.
func captureEvalSnapshot(client *http.Client, seed evalSeed) (evalSnapshot, error) {
	request, err := http.NewRequest(http.MethodGet, seed.URL, nil)
	if err != nil {
		return evalSnapshot{}, err
	}
	for _, header := range localRequestHeaders {
		request.Header.Set(header[0], header[1])
	}
	request.Header.Set("User-Agent", localBrowserUserAgent)

	response, err := client.Do(request)
	if err != nil {
		return evalSnapshot{}, err
	}
	defer response.Body.Close()

	// The body is kept as it arrived, still compressed: readLocalBody does the
	// decompressing during the replay, so the corpus exercises that step on the
	// bytes a live fetch would have received. The capture therefore reads the
	// wire bytes up to evalCaptureMaxWireBytes; the page limit is applied by the
	// replay after decompression, which is where production applies it too.
	body, err := io.ReadAll(io.LimitReader(response.Body, evalCaptureMaxWireBytes))
	if err != nil {
		return evalSnapshot{}, err
	}
	encoding := strings.TrimSpace(response.Header.Get("Content-Encoding"))
	finalURL := seed.URL
	if response.Request != nil && response.Request.URL != nil {
		finalURL = response.Request.URL.String()
	}
	return evalSnapshot{
		Name: seed.Name,
		Meta: evalMeta{
			URL:             seed.URL,
			FinalURL:        finalURL,
			Status:          response.StatusCode,
			ContentType:     response.Header.Get("Content-Type"),
			ContentEncoding: encoding,
			CapturedAt:      time.Now().UTC().Format("2006-01-02"),
			Source:          seed.Source,
			Note:            seed.Note,
		},
		Body: body,
	}, nil
}
