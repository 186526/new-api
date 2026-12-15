package request

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// A bot gate answers 200. Cloudflare, Akamai and the domestic WAFs serve a
// challenge or a login wall as an ordinary document and put the real page behind
// a script the fetch never runs, so the status says nothing and the extracted
// text is the gate's own words. Caching that answer serves the gate as the page
// for the whole TTL and bills it as one, which is why a gate is reported as
// blocked content rather than as a short page.
//
// The first two attempts at this rule each asked one question about the page's
// text and let one answer decide. Judging the text loosely refused real pages
// that quote a gate ("wait just a moment while the service restarts"); judging
// it tightly served real gates, because Cloudflare's current interstitial writes
// its sentence in a paragraph rather than in its title. Both directions were
// measured against the same recorded pages.
//
// The rule below reads the page's structure instead, takes six independent
// signals, and refuses only when at least two of them agree *and* one of them is
// a strong one: the challenge marker and the missing structure corroborate a
// finding but never stand for one, because a real page served through Cloudflare
// carries the marker and a short page laid out in a single block carries no
// article. A tutorial page holding a demo password field has one signal, a real
// page with Cloudflare's challenge script in it has one signal, and neither is
// refused.

// localSoftBlockPayloadMin is the share of a page's markup that `<script>` and
// `<style>` must hold before the page is read as a challenge program. A gate is a
// program wrapped around a caption; a real page keeps its weight in attributes,
// in structure or in prose. On the recorded corpus the heaviest real page is 79%
// payload but renders 3,360 characters, and the icon index keeps 25% payload and
// 71% attributes; the recorded Cloudflare gate is 97% payload and the two gates
// measured elsewhere are 92% and 78%.
const localSoftBlockPayloadMin = 0.5

// localSoftBlockPayloadMaxRendered bounds what a page that is mostly program may
// render. A site that renders its page in the browser weighs the same as a gate
// until the text is measured: the image index renders 3,360 characters from 79%
// payload and is a page, while the Cloudflare gate renders 60 from 90% payload.
const localSoftBlockPayloadMaxRendered = 2000

// localSoftBlockPageMaxRendered bounds the page the structureless signal may
// speak about, and bounds it low on purpose: a page that writes a paragraph has
// structure whether or not it says `<article>`, and the signal exists for the
// refusal so short that it never got one. The two shortest real pages measured
// render 156 and 195 characters with a paragraph of their own, so the bound sits
// just above them and below Cloudflare's 1020 page at 452, which the challenge
// marker catches instead.
const localSoftBlockPageMaxRendered = 200

// localSoftBlockOnlyWordsMax is the most of its own writing a page may keep once
// the gate phrases it carries are removed. A gate's whole text is the sentence
// challenging the visitor; a release note that says "wait just a moment" keeps the
// rest of its sentence, which is why the bound counts what is left rather than
// what matched. The same bound decides whether a short page is structureless: a
// page that keeps a sentence of its own has a document in it, whatever its markup.
const localSoftBlockOnlyWordsMax = 24

// localSoftBlockPhraseMaxRendered bounds the page the two phrase signals are
// measured on, because measuring them costs a pass over the whole rendering and
// the rendering is capped at 400,000 characters. Measuring them unconditionally
// doubled the cost of extracting a page that fills that cap and failed
// TestLocalFetchBoundsTheNestedListDepthCost under -race.
//
// The bound changes no verdict on the pages measured for it: with the bound
// removed, the five gate fixtures, the nine pages that must be served and the
// corpus snapshots all answer exactly as they do with it, because a gate title
// alone and gate text alone are one signal each and two are required. It exists to
// bound cost; a page whose verdict does depend on a phrase measured past it would
// be one no measurement here has produced.
//
// A page showing a credential field is measured whatever its length. A wall needs
// the phrase to corroborate the field it shows, and serving a page that asks for a
// password is the failure this guard exists to prevent.
const localSoftBlockPhraseMaxRendered = 2000

// localSoftBlockPhrases are the sentences a gate or a WAF refusal page writes
// where a page writes its article, in the languages of the targets this fetch
// reaches. They are matched outside the page's code, and a phrase on its own
// refuses nothing (see localPageSignals).
//
// Sentences that only ask for a credential ("sign in to continue") are not here:
// a blog post about authentication quotes them, and a wall is recognised by the
// field it asks the visitor to fill instead.
var localSoftBlockPhrases = []string{
	"just a moment",
	"checking your browser",
	"verify you are human",
	"verify you are a human",
	"verifying you are human",
	"verify you are not a robot",
	"complete the security check",
	"enable javascript and cookies to continue",
	"enable cookies and javascript",
	"attention required!",
	"you have been blocked",
	"unusual traffic from your",
	"ddos protection by cloudflare",
	"checking if the site connection is secure",
	"one more step before you proceed",
	"please solve this captcha",
	"请完成验证",
	"人机验证",
	"安全验证",
	"访问验证",
	"环境异常",
	"访问过于频繁",
	"当前环境异常",
	"请开启 javascript",
}

// localChallengeMarkers name the artifacts Cloudflare's edge injects while it
// decides about a visitor. A site's own captcha widget is deliberately absent: a
// contact form that embeds reCAPTCHA is an ordinary page, and its marker is on
// every one of them.
var localChallengeMarkers = []string{
	"challenge-platform",
	"/cdn-cgi/challenge",
	"cf_chl_opt",
	"cf-browser-verification",
	"cf-turnstile",
	"cf_chl",
}

// localSoftBlockError reports a 200 answer that was a gate, a refusal page or a
// login wall rather than the document. It carries ErrEmptyContent because that is
// what the answer is: a page the fetch read and found no document in. A caller
// that already releases the reservation for an empty page therefore keeps doing
// so, while the reason stays readable for the log and for FetchBlocked.
type localSoftBlockError struct {
	URL    string
	Reason string
}

func (e localSoftBlockError) Error() string {
	if e.URL == "" {
		return "websearch: fetch returned no content: " + e.Reason
	}
	return fmt.Sprintf("websearch: fetch %s returned no content: %s", e.URL, e.Reason)
}

// Unwrap exposes ErrEmptyContent to errors.Is.
func (e localSoftBlockError) Unwrap() error { return abstract.ErrEmptyContent }

// ExtractLocalHTML turns decoded markup into the page's text, and reports a
// challenge or a login wall as ErrEmptyContent with the reason attached. It reads
// markup a caller already holds, so a caller with bytes rather than a response
// gets the answer Fetch would give.
//
// The base address names the page in the rejection and resolves the page's own
// relative links; a nil base is accepted and only leaves those links as they were
// written.
func ExtractLocalHTML(markup []byte, pageURL *url.URL) (localPage, error) {
	return extractLocalHTML(markup, pageURL)
}

// localBaseURL names the page a rejection is about. A nil base is a caller that
// passed markup alone, so the rejection names no address rather than inventing
// one.
func localBaseURL(pageURL *url.URL) string {
	if pageURL == nil {
		return ""
	}
	return pageURL.String()
}

// FetchBlocked reports why a fetched page was refused as a gate, a refusal page
// or a login wall. It reports false for every other failure.
func FetchBlocked(err error) (string, bool) {
	var blocked localSoftBlockError
	if errors.As(err, &blocked) {
		return blocked.Reason, true
	}
	return "", false
}

// localPageFacts is what deciding needs: the page as the reader would get it
// before the link appendix is written, the markup it came from, and the shape read
// from the parsed document.
type localPageFacts struct {
	page      localPage
	markup    []byte
	structure localDocumentShape
}

// localSoftBlock reports whether an extracted page is a gate, a refusal or a
// login wall rather than the document the fetch asked for. It answers the reason
// in a sentence the caller logs, and false when the page holds content.
//
// The decision needs the document as it was parsed, not only the rendering: a
// `<form>` is dropped as chrome, and the credential field it holds exists only in
// the markup. The page is the rendering before the link appendix is appended,
// because the appendix writes headings of its own and a rule that counts headings
// over the finished page reads the appendix instead of the page.
//
// The report is a sentence rather than the page's text: the gate's own words must
// not reach a client, and the reason has to name what was found so an operator
// reads why a page they can open in a browser came back blocked.
func localSoftBlock(facts localPageFacts) (string, bool) {
	signals := localReadPageSignals(facts)
	// Two signals must agree, and one of them must be a strong one. The challenge
	// marker and the missing structure are corroboration: a real page served
	// through Cloudflare carries the marker, and a short page laid out in one block
	// carries neither an article nor a paragraph of its own. Either may support a
	// finding; neither may stand for one.
	if signals.count() < 2 || !signals.strong() {
		return "", false
	}
	return signals.describe(), true
}

// localPageSignals is the evidence one page carries. Each field is independent:
// it is decided from a different part of the page, so two of them agreeing is two
// findings rather than one measured twice.
type localPageSignals struct {
	// credential: the markup holds a password field a reader can see.
	credential bool
	// mostlyPayload: the page is a program with a caption, not a document.
	mostlyPayload bool
	// selfNaming: a gate phrase is in the page's title or one of its own
	// headings, and in its body too.
	selfNaming bool
	// gateWordsOnly: once the gate phrases are removed, the page has no text of
	// its own left.
	gateWordsOnly bool
	// challenge: the markup carries Cloudflare's challenge artifacts.
	challenge bool
	// structureless: the page keeps almost none of its own writing and renders only
	// a short block, so it has no document in it whatever it says.
	structureless bool

	phrase   string
	rendered int
	markup   int
}

// localReadPageSignals measures one page. The order is the order a reader would
// notice them, and it is the order the reason lists them in.
func localReadPageSignals(facts localPageFacts) localPageSignals {
	content := facts.page.Content
	signals := localPageSignals{
		rendered: len([]rune(content)),
		markup:   len(facts.markup),
	}
	signals.credential = facts.structure.credential
	signals.mostlyPayload = signals.rendered > 0 &&
		signals.rendered <= localSoftBlockPayloadMaxRendered &&
		payloadShareOf(facts.structure, signals.markup) >= localSoftBlockPayloadMin
	signals.challenge = localHoldsChallengePayload(facts.markup)
	// The two phrase signals are measured on a page short enough to be a caption,
	// and on any page that shows a credential field: a wall needs the phrase to
	// corroborate the field it shows, and a page that asks for a password is one the
	// fetch cannot answer anyway, so paying for the pass there is worth it. Every
	// other page leaves them unmeasured, because localOwnWords and
	// localNamesItselfAGate each make a pass over the whole rendering and the
	// rendering is capped at 400,000 characters (see localSoftBlockPhraseMaxRendered).
	if signals.rendered <= localSoftBlockPhraseMaxRendered || signals.credential {
		ownWords, phrase := localOwnWords(facts.page.Content, facts.page.Title)
		signals.structureless = ownWords < localSoftBlockOnlyWordsMax &&
			signals.rendered > 0 && signals.rendered <= localSoftBlockPageMaxRendered
		if named, ok := localNamesItselfAGate(facts.page.Title, facts.page.Content); ok {
			signals.selfNaming, signals.phrase = true, named
		}
		if phrase != "" {
			signals.gateWordsOnly = ownWords < localSoftBlockOnlyWordsMax
			if signals.phrase == "" {
				signals.phrase = phrase
			}
		}
	}
	return signals
}

// strong reports whether a page carries a finding that is about its content rather
// than about the wrapper it was served in: a credential field, a caption under a
// program, and a page that names itself a gate or says nothing but gate text. The
// challenge marker and the missing structure only corroborate those.
func (s localPageSignals) strong() bool {
	return s.credential || s.mostlyPayload || s.selfNaming || s.gateWordsOnly
}

// count is how many independent findings the page carries. Two are required.
func (s localPageSignals) count() int {
	total := 0
	for _, found := range []bool{
		s.credential, s.mostlyPayload, s.selfNaming, s.gateWordsOnly, s.challenge, s.structureless,
	} {
		if found {
			total++
		}
	}
	return total
}

// describe is the sentence a caller logs. It names the signals that fired, so a
// page an operator can open in a browser is explained by what the fetch saw
// rather than by a threshold.
func (s localPageSignals) describe() string {
	kind := "bot gate"
	if s.credential {
		kind = "login wall"
	}
	return "the page is a " + kind + ": " + strings.Join(s.observed(), ", and ")
}

// observed lists the signals that fired, in the order a reader would notice
// them.
func (s localPageSignals) observed() []string {
	var found []string
	if s.credential {
		found = append(found, "a credential field a visitor can see")
	}
	if s.selfNaming {
		found = append(found, "a gate phrase ("+strconv.Quote(s.phrase)+
			") in its title or heading and in its text")
	}
	if s.gateWordsOnly {
		found = append(found, "nothing but gate text ("+strconv.Quote(s.phrase)+")")
	}
	if s.mostlyPayload {
		found = append(found, "a script or style payload holding most of its "+
			strconv.Itoa(s.markup)+" bytes of markup, around "+strconv.Itoa(s.rendered)+
			" characters of text")
	}
	if s.challenge {
		found = append(found, "Cloudflare's challenge script")
	}
	if s.structureless {
		found = append(found, "no document structure beyond one short block")
	}
	return found
}

// localNamesItselfAGate reports the first gate phrase the page names itself with,
// and whether it did. The phrase has to be where the page names itself — its
// title, or a heading of its own — and in its body as well: a page titled "Just a
// moment" whose body says something else is a page with that title, while a
// challenge page says nothing else.
//
// The headings are counted over the rendered body before the link appendix is
// appended. The appendix writes `## Links` and `## Site navigation` of its own, so
// reading the finished page turned one heading into three and switched this rule
// off for every gate that carries a footer link.
func localNamesItselfAGate(title, body string) (string, bool) {
	text := strings.ToLower(localOutsideCode(body))
	names := strings.ToLower(title)
	for _, heading := range localHeadings(body) {
		names += "\n" + heading
	}
	for _, phrase := range localSoftBlockPhrases {
		if strings.Contains(text, phrase) && strings.Contains(names, phrase) {
			return phrase, true
		}
	}
	return "", false
}

// localOwnWords measures what a page has to say for itself: the letters left once
// the gate phrases it carries and its own title are removed, and the first phrase
// it carried. A gate leaves almost nothing, because its sentences are the phrases;
// a release note that says "wait just a moment" keeps the rest of its sentence,
// which is what tells the two apart. A page with no phrase at all keeps every
// letter, which is how a short page of prose is told from a short refusal.
//
// The phrase may sit anywhere in the text, not only in a heading: a domestic WAF
// writes its whole refusal as one paragraph under a title that names the site.
func localOwnWords(content, title string) (int, string) {
	rest := strings.ToLower(localOutsideCode(content))
	phrase := ""
	for _, candidate := range localSoftBlockPhrases {
		if phrase == "" && strings.Contains(rest, candidate) {
			phrase = candidate
		}
		rest = strings.ReplaceAll(rest, candidate, " ")
	}
	if title != "" {
		rest = strings.ReplaceAll(rest, strings.ToLower(title), " ")
	}
	rest = localWithoutLinkTargets(rest)
	remaining := 0
	for _, r := range rest {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			remaining++
		}
	}
	return remaining, phrase
}

// localHeadings lists the rendered page's headings in order, lowercased.
func localHeadings(content string) []string {
	var headings []string
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || localHeadingLevel(trimmed) == 0 {
			continue
		}
		headings = append(headings, strings.ToLower(strings.TrimSpace(strings.TrimLeft(trimmed, "#"))))
	}
	return headings
}

// localHeadingLevel reports the ATX heading level of a trimmed line, or zero for
// a line that is not a heading.
func localHeadingLevel(trimmed string) int {
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || level == len(trimmed) || trimmed[level] != ' ' {
		return 0
	}
	return level
}

// localOutsideCode joins the lines of a rendered page that are not code: fenced
// blocks are skipped whole, and an inline code span is removed from the line that
// carries it. A page that quotes a challenge as a field name is writing about it.
func localOutsideCode(content string) string {
	var out strings.Builder
	inFence := false
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		out.WriteString(localWithoutCodeSpans(line))
		out.WriteByte('\n')
	}
	return out.String()
}

// localWithoutCodeSpans drops the spans a rendered line marks with backticks. The
// renderer writes an inline `<code>` as `text`, so a span is code even when it
// sits in the middle of a sentence.
func localWithoutCodeSpans(line string) string {
	var out strings.Builder
	for i := 0; i < len(line); {
		if line[i] != '`' {
			out.WriteByte(line[i])
			i++
			continue
		}
		open := 0
		for i+open < len(line) && line[i+open] == '`' {
			open++
		}
		closing := strings.Index(line[i+open:], strings.Repeat("`", open))
		if closing < 0 {
			// An unterminated run is text, not a span.
			out.WriteString(line[i : i+open])
			i += open
			continue
		}
		i += open + closing + open
	}
	return out.String()
}

// localWithoutLinkTargets drops the address of each rendered link and keeps its
// label. A label is the page's writing, so it stays counted; the address is not.
func localWithoutLinkTargets(content string) string {
	var out strings.Builder
	for i := 0; i < len(content); {
		open := strings.Index(content[i:], "](")
		if open < 0 {
			out.WriteString(content[i:])
			break
		}
		out.WriteString(content[i : i+open])
		closeAt := strings.IndexByte(content[i+open:], ')')
		if closeAt < 0 {
			i += open
			continue
		}
		i += open + closeAt + 1
	}
	return out.String()
}
