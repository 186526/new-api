package request

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// A bot gate answers 200. Cloudflare, Akamai and the domestic WAFs serve a
// challenge or a login wall as an ordinary document and put the real page behind
// a script the fetch never runs, so the status says nothing and the extracted
// text is the gate's own words. Caching that answer serves the gate as the page
// for the whole TTL and bills it as one, which is why a gate is reported as
// blocked content rather than as a short page.
//
// Every rule below refuses a page, so a rule that fires on a real page costs the
// reader the whole answer while a gate that slips through costs one piece of
// noise. Each rule therefore needs a signal that a real document does not carry,
// and is measured against the text the renderer actually produced rather than
// against an estimate of what the page might show.

// localSoftBlockMarkupFloor is the smallest document whose markup-to-text ratio
// is judged. A genuinely short page is all text and only a few hundred bytes of
// markup, so the ratio says nothing about it; a gate is a large script and style
// payload wrapped around a caption.
const localSoftBlockMarkupFloor = 8 << 10

// localSoftBlockMaxRendered is the most text a page may render while its markup
// is a hundred times larger, beyond which the page is read as a gate. A gate
// renders its caption and nothing else: the recorded Cloudflare gate renders 60
// runes from 180 KB, and the shapes the tests build render 10 to 69. The
// shortest real page measured that carries an article is 323 runes (a short
// article wrapped in inline CSS and SVG), the next is an image journal at 3,279.
// The bound sits above every gate measured and below every real page that
// renders one, so a page with a paragraph of its own is served whatever its
// markup weighs.
const localSoftBlockMaxRendered = 128

// localSoftBlockMarkupMin is the markup-to-text ratio above which a page that
// renders almost nothing is read as a gate. On the recorded corpus the widest
// real page ratio is 67 (a Kubernetes page whose sidebar outweighs its body);
// the narrowest gate measured is 395 and the recorded Cloudflare gate is 3000.
// The bound sits in that gap.
const localSoftBlockMarkupMin = 100

// localShortPageMaxText bounds the page a gate phrase or a login wall may
// identify. A gate's whole text is the sentence challenging the visitor and a
// wall's whole text is the heading above its form, while a documentation page
// about bot gates runs to thousands of characters and quotes the same sentence as
// its subject. Above this bound the page writes something of its own.
const localShortPageMaxText = 400

// localSoftBlockPhrases are the sentences a gate or a WAF refusal page writes
// where a page writes its article, in the languages of the targets this fetch
// reaches. They are matched outside the page's code, and only where the page has
// no text of its own (see localGatePhrase), so a phrase here reads as the gate's
// own words rather than as the page's subject.
//
// Sentences that only ask for a credential ("sign in to continue") are not here:
// a blog post about authentication quotes them, and a wall is recognised by the
// field it asks the visitor to fill instead.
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
	"请完成验证",
	"人机验证",
	"安全验证",
	"访问验证",
	"环境异常",
	"访问过于频繁",
	"当前环境异常",
	"请开启 javascript",
}

// localLoginWallHeadings are the titles a login wall puts above its form. A wall
// is titled with the request it makes, so its heading is the whole document; the
// heading has to match one of these exactly, because "Login issues" is a help
// page about logging in rather than a wall.
var localLoginWallHeadings = []string{
	"sign in", "log in", "login", "sign in to continue", "log in to continue",
	"login required", "authentication required", "登录", "登录后继续", "请先登录",
	"你需要先登录",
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

// localSoftBlock reports whether an extracted page is a gate, a refusal or a
// login wall rather than the document the fetch asked for. It answers the reason
// in a sentence the caller logs, and false when the page holds content.
//
// The document is passed beside the rendered page because two of the signals a
// rule needs are gone from the rendering: a `<form>` is dropped as chrome, and
// the credential field it holds only exists in the markup.
//
// The report is a sentence rather than the page's text: the gate's own words
// must not reach a client, and the reason has to name what was found so an
// operator reads why a page they can open in a browser came back blocked.
func localSoftBlock(doc *html.Node, markup []byte, page localPage) (string, bool) {
	text := page.Content
	if utf8.RuneCountInString(text) <= localShortPageMaxText {
		if phrase := localGatePhrase(page.Title, text); phrase != "" {
			return "the page is a bot gate: it says " + strconv.Quote(phrase), true
		}
	}
	if heading := localLoginWall(doc, text); heading != "" {
		return "the page is a login wall: its only heading is " + strconv.Quote(heading), true
	}
	rendered := utf8.RuneCountInString(text)
	if len(markup) >= localSoftBlockMarkupFloor && rendered < localSoftBlockMaxRendered &&
		len(markup) >= rendered*localSoftBlockMarkupMin {
		return "the page renders " + strconv.Itoa(rendered) + " characters of text under " +
			strconv.Itoa(len(markup)) + " bytes of markup", true
	}
	return "", false
}

// localGatePhrase reports the first gate phrase the page itself carries, or an
// empty string. The phrase has to be where the page names itself — its title, or
// the only heading of a page that has one — rather than a sentence somewhere in
// its prose: a release note saying "wait just a moment while the service
// restarts" is the page's own writing, while a challenge page says nothing else.
func localGatePhrase(title, content string) string {
	body := strings.ToLower(localOutsideCode(content))
	title = strings.ToLower(title)
	headings := localHeadings(content)
	onlyHeading := ""
	if len(headings) == 1 {
		onlyHeading = headings[0]
	}
	for _, phrase := range localSoftBlockPhrases {
		if !strings.Contains(body, phrase) {
			continue
		}
		if strings.Contains(title, phrase) || (onlyHeading != "" && strings.Contains(onlyHeading, phrase)) {
			return phrase
		}
	}
	return ""
}

// localLoginWall reports the page's only heading when the page is a wall: the
// heading asks for a credential and the document holds the field the visitor is
// meant to fill. A short help page titled "Sign in" has the heading and no field,
// which is what tells it from a form.
func localLoginWall(doc *html.Node, content string) string {
	if utf8.RuneCountInString(content) > localShortPageMaxText {
		return ""
	}
	headings := localHeadings(content)
	if len(headings) != 1 || !localAsksForCredential(headings[0]) {
		return ""
	}
	if !localHoldsCredentialField(doc) {
		return ""
	}
	return headings[0]
}

// localAsksForCredential reports whether a heading names a sign-in request. The
// match is exact apart from trailing punctuation, so "Login issues" and "Sign in
// errors" stay help pages.
func localAsksForCredential(heading string) bool {
	normalized := strings.TrimRight(strings.TrimSpace(strings.ToLower(heading)), " :：")
	for _, candidate := range localLoginWallHeadings {
		if normalized == candidate {
			return true
		}
	}
	return false
}

// localHoldsCredentialField reports whether the document holds a field that only
// a page asking for a credential carries: a password input, or an input a browser
// fills from the credential store. The extractor drops `<form>` as chrome, so the
// rendered page cannot answer this.
func localHoldsCredentialField(doc *html.Node) bool {
	if doc == nil {
		return false
	}
	var walk func(node *html.Node) bool
	walk = func(node *html.Node) bool {
		if node.Type == html.ElementNode && node.Data == "input" && localInputAsksForCredential(node) {
			return true
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if walk(child) {
				return true
			}
		}
		return false
	}
	return walk(doc)
}

// localInputAsksForCredential reports whether an input element is where a
// credential is entered.
func localInputAsksForCredential(node *html.Node) bool {
	if strings.EqualFold(strings.TrimSpace(localAttrValue(node, "type")), "password") {
		return true
	}
	for _, token := range strings.Fields(strings.ToLower(localAttrValue(node, "autocomplete"))) {
		switch token {
		case "current-password", "new-password", "one-time-code":
			return true
		}
	}
	return false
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
