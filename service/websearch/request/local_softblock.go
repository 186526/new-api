package request

import (
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// A bot gate answers 200. Cloudflare, Akamai and the domestic WAFs serve a
// challenge or a login wall as an ordinary document and put the real page behind
// a script the fetch never runs, so the status says nothing and the extracted
// text is the gate's own words. Caching that answer serves the gate as the page
// for the whole TTL and bills it as one, which is why a gate is reported as
// blocked content rather than as a short page.

// localSoftBlockMarkupFloor is the smallest document whose text/markup ratio is
// judged. A genuinely short page is all text and only a few hundred bytes of
// markup, so the ratio says nothing about it; a gate is a large script and style
// payload wrapped around a caption.
const localSoftBlockMarkupFloor = 8 << 10

// localSoftBlockMaxVisible is the most text a page may still show while its
// markup is a hundred times larger. Measured on the recorded corpus, the
// thinnest real page shows about two percent of its markup (github.com's
// repository page, 4.9k runes of text in 257 KB), while a Cloudflare Turnstile
// gate shows 0.04 percent (66 runes in 180 KB). The bound sits an order of
// magnitude below the thinnest page and above the gate.
const localSoftBlockMaxVisible = 512

// localSoftBlockMarkupMin is the markup-to-text ratio above which a page that
// shows little text is read as a gate rather than as a page that keeps its text
// in attributes.
const localSoftBlockMarkupMin = 100

// localLoginWallMaxProse bounds how much text may sit beside a wall's heading.
// A wall renders a form, which holds a field label or two; a page that writes
// more than this under its heading has content of its own, so its heading is a
// section title rather than the whole document.
const localLoginWallMaxProse = 400

// localSoftBlockMaxProse bounds the page a gate phrase may identify. A gate's
// whole text is the sentence challenging the visitor, while a documentation page
// about bot gates runs to thousands of characters and quotes the same sentence as
// its subject. The bound keeps the phrase rule on the page that says nothing else.
const localSoftBlockMaxProse = 2000

// localSoftBlockPhrases are the sentences a gate, a WAF refusal page or a login
// wall writes where a page writes its article, in the languages of the targets
// this fetch reaches. They are matched against the text of the rendered page
// outside its code samples, so the phrase has to be the page's own visible text.
var localSoftBlockPhrases = []string{
	"just a moment",
	"checking your browser",
	"verify you are human",
	"verify you are a human",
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
	"sign in to continue",
	"log in to continue",
	"please log in to continue",
	"login required to view",
	"你需要先登录",
	"请先登录",
	"登录后继续",
	"请完成验证",
	"人机验证",
	"安全验证",
	"访问验证",
	"环境异常",
	"访问过于频繁",
	"当前环境异常",
	"请开启 javascript",
}

// localLoginWallHeadings are the titles a login wall uses as its only content. A
// wall is titled with the request it makes, so its heading is the whole
// document; matching it as a heading keeps an article that merely mentions
// signing in from reading as a wall.
var localLoginWallHeadings = []string{
	"sign in", "log in", "login", "sign in to continue", "log in to continue",
	"login required", "authentication required", "登录", "登录后继续", "请先登录",
}

// localSoftBlockError reports a 200 answer that was a gate, a refusal page or a
// login wall rather than the document. It carries ErrEmptyContent because that is
// what the answer is: a page the fetch read and found no document in. A caller
// that already releases the reservation for an empty page therefore keeps doing
// so, while the reason stays readable for the log and for the model.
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

// localSoftBlock reports whether an extracted page is a gate, a refusal or a
// login wall rather than the document the fetch asked for. It answers the reason
// in a sentence the caller logs, and false when the page holds content.
//
// The report is a sentence rather than the page's text: the gate's own words
// must not reach a client, and the reason has to name what was found so an
// operator reads why a page they can open in a browser came back blocked.
func localSoftBlock(markup []byte, page localPage) (string, bool) {
	text := strings.ToLower(page.Content)
	short := utf8.RuneCountInString(text) <= localSoftBlockMaxProse
	if phrase := localGatePhrase(text); phrase != "" && short {
		return "the page is a bot gate: it says " + strconv.Quote(phrase), true
	}
	if heading := localWallHeading(page.Content); heading != "" {
		return "the page is a login wall: its only heading is " + strconv.Quote(heading), true
	}
	visible := utf8.RuneCountInString(localVisibleText(markup))
	if len(markup) >= localSoftBlockMarkupFloor && visible < localSoftBlockMaxVisible &&
		len(markup) >= visible*localSoftBlockMarkupMin {
		return "the page is a gate: " + strconv.Itoa(len(markup)) + " bytes of markup show " +
			strconv.Itoa(visible) + " characters of text", true
	}
	return "", false
}

// localGatePhrase reports the first gate phrase the page's text carries, or an
// empty string. A phrase that appears only inside a fenced code sample is the
// page's subject rather than its own sentence, so fences are skipped.
func localGatePhrase(text string) string {
	body := strings.ToLower(localOutsideFences(text))
	for _, phrase := range localSoftBlockPhrases {
		if strings.Contains(body, phrase) {
			return phrase
		}
	}
	return ""
}

// localWallHeading reports the page's only heading when that heading names a
// login wall. A page titled "Sign in" whose body is a form is a wall; a page
// whose heading says "Sign in" above prose of its own is not, because the prose
// is the content.
func localWallHeading(content string) string {
	headings := 0
	var only string
	prose := 0
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if level := localHeadingLevel(trimmed); level > 0 {
			headings++
			only = strings.ToLower(strings.TrimSpace(strings.TrimLeft(trimmed, "#")))
			continue
		}
		prose += utf8.RuneCountInString(trimmed)
	}
	if headings != 1 || prose > localLoginWallMaxProse {
		return ""
	}
	for _, heading := range localLoginWallHeadings {
		if only == heading || strings.HasPrefix(only, heading+" ") || strings.HasPrefix(only, heading+":") ||
			strings.HasPrefix(only, heading+"：") || strings.HasPrefix(only, heading+"（") {
			return only
		}
	}
	return ""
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

// localOutsideFences joins the lines of a rendered page that are not inside a
// fenced code sample.
func localOutsideFences(content string) string {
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
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String()
}

var localMarkupComment = regexp.MustCompile(`(?s)<!--.*?-->`)

var localRawTextElement = regexp.MustCompile(`(?is)<(script|style|template|noscript)\b[^>]*>.*?</(script|style|template|noscript)\s*>`)

var localTagRun = regexp.MustCompile(`(?s)<[^>]*>`)

// localVisibleText estimates the text a page shows, measured from the markup
// rather than from the extractor's answer. It is what the collapse rule compares
// markup against, so it strips the parts of the document a reader never sees —
// comments, scripts and styles — and drops the tags themselves.
//
// The estimate is deliberately generous: entities are decoded, whitespace is
// collapsed rather than dropped, and the title is counted. A generous estimate
// can only make a gate look like it shows more, so the rule errs toward serving
// a page rather than refusing one.
func localVisibleText(markup []byte) string {
	body := localMarkupComment.ReplaceAll(markup, nil)
	body = localRawTextElement.ReplaceAll(body, nil)
	body = localTagRun.ReplaceAll(body, []byte(" "))
	return collapseLocalSpace(html.UnescapeString(string(body)))
}
