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
// The rule below rests on three findings, each measured, and no length
// threshold decides any of them.
//
// A login wall is a credential field and the page's own words asking for the
// sign-in. The field alone says nothing: a documentation page teaches the
// element and a signed-in settings page offers to change the password, and both
// were refused when the field was a signal of its own. The words alone say
// nothing either: a help page is titled with the request and holds no field.
// Their conjunction is the wall. On the measured fixtures the two halves cannot
// be told apart by structure — a wall and a documentation page were built from
// byte-identical forms — so the heading and prose are what decide.
//
// A challenge is the page Cloudflare serves while it decides about a visitor,
// and it is refused on its own. Its orchestration is loaded only into that
// answer — `window._cf_chl_opt` and a script under `orchestrate/` — while the
// detector script named `jsd` is injected into every page the edge serves and is
// on the captured discord.com, Minecraft server list and twelve-word note. The
// loader is therefore not a marker; reading it as one refused real pages. The
// language of the interstitial does not matter, which is why the orchestration
// rather than the phrase list carries it.
//
// A Turnstile widget is a scored marker rather than a verdict, because the same
// bytes are on every page that embeds the widget. Cloudflare documents its own
// widget with pages that carry it, and so does any site's contact form; refusing
// those cost the reader the documentation of the element it was looking up. The
// scored set therefore takes the widget, and the recorded nowsecure gate still
// reaches two findings with it beside its payload share.
//
// The marker is the verdict rather than half of one, because it is evidence about
// the answer and not about the page. The score reads the page's shape, and an
// interstitial is free to have one: a measured gate renders 1,371 characters with
// a heading and several paragraphs of prose for the site it guards, so requiring
// a second finding beside the marker served it, cached it for the whole TTL and
// billed it.
//
// Everything else is scored: a page is refused when two independent findings
// agree and one of them is about the page's content. The remaining signals are
// `mostlyPayload` (a caption under a program), `selfNaming` (a gate phrase where
// the page names itself and in its body), `gateWordsOnly` (no writing of its own
// once the phrases are removed) and `structureless` (no paragraph of its own). A
// tutorial page holding a demo password field carries one, a documentation page
// about a gate phrase carries one, and neither is refused.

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
// speak about. A page that writes a paragraph has structure whether or not it
// says `<article>`, and the signal exists for the refusal so short that it never
// got one. The bound is not a gate detector on its own: it says a page of this
// length carrying no paragraph is not a document. Above it the page is left to
// the signals that read what it says, because a long page with no paragraph is a
// layout choice rather than a refusal.
//
// Both directions are pinned by TestLocalFetchPinsTheStructurelessBoundFromBothSides,
// because a bound that decides a verdict and no test notices is how the previous
// round's failure survived.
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

// localSignInProseMax is the most of its own writing a page may carry above the
// form and still be read as a wall when its heading names the site. A wall puts
// its heading and then the field; a page that explains the sign-in writes the
// explanation between them. The bound is measured on the shapes: the live
// github.com/login writes nothing above its form (its only paragraphs are the
// footer under it), a console that puts one line of marketing above the form
// writes 76 letters, and the pages that explain a sign-in write 122 to 158.
const localSignInProseMax = 60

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

// localChallengeMarkers name the artifacts Cloudflare's edge injects into the
// answer it serves while it decides about a visitor, and only into that answer. A
// marker refuses the page by itself; nothing else may be required of a challenge,
// because the interstitial decides what it renders (see localSoftBlock). The
// detector script is deliberately absent: `.../challenge-platform/scripts/
// jsd/main.js` is injected into every page a site serves through Cloudflare, and
// matching it refused real pages — discord.com, a Minecraft server list and a
// twelve-word note all carry it and all are documents.
//
// Every marker here is a byte sequence measured on a recorded capture, not a
// documented one. The three interstitials (stackoverflow.com, medium.com and a
// private host) carry `window._cf_chl_opt` and a script under `orchestrate/`,
// while the four documents captured through the same edge carry neither. The
// option blob is matched with its leading underscore because Cloudflare writes it
// as a property of `window`; the path is matched with its trailing slash so the
// word in a page's prose or JSON does not count.
var localChallengeMarkers = []string{
	"_cf_chl_opt",
	"orchestrate/",
}

// localScoredChallengeMarkers name the artifact a site's own Turnstile widget
// leaves, and it is scored rather than refused on its own. The same bytes are on
// every page that embeds the widget: Cloudflare's documentation of the element,
// a contact form built with it, and the recorded nowsecure gate. Only the gate is
// an answer the edge served while it decided, so the widget corroborates the
// score instead of deciding it (see localReadPageSignals).
var localScoredChallengeMarkers = []string{
	"cf-turnstile",
}

// localAnubisChallengeMarkers name the artifacts the Anubis proof-of-work
// interstitial writes into the answer it serves while it decides about a visitor,
// and only into that answer: the challenge it hands the browser as JSON, and the
// address the meta refresh sends the visitor to once the work is done. Measured on
// https://anubis.techaro.lol/ (4,384 bytes, title "Making sure you're not a
// bot!"); the pages captured through the same wall after it was passed carry
// neither. Like the Cloudflare orchestration, the marker is the verdict: the page
// renders a heading and a paragraph of its own, so nothing else about it is a
// finding.
var localAnubisChallengeMarkers = []string{
	"anubis_challenge",
	"pass-challenge",
}

// localRefusalTitlePhrases are the sentences a WAF writes as the title of the
// page it serves instead of the document. The title rather than the body is what
// they are matched in, because that is where a refusal names itself: a help page
// about the same sentence is titled after its subject ("Fix permission errors"),
// and a documentation page that quotes the refusal is titled after the error.
var localRefusalTitlePhrases = []string{
	"access denied",
	"request blocked",
	"request denied",
	"attention required",
	"you have been blocked",
	"you don't have permission",
	"you do not have permission",
	"cannot be served",
	"访问被拒绝",
	"拒绝访问",
	"请求被拦截",
	"禁止访问",
}

// localRequestIdentifierLabels are the footer labels a WAF puts beside the
// reference number it asks a visitor to quote. They are the second half of the
// refusal page: the sentence alone is text a help page can carry, and the
// identifier is what a page served to a blocked visitor carries and an article
// does not.
var localRequestIdentifierLabels = []string{
	"ray id",
	"reference #",
	"reference number",
	"request id",
	"support id",
	"incident id",
	"trace id",
	"参考编号",
	"请求编号",
	"错误编号",
}

// localSignInHeadings are the titles a login wall puts above its form. A wall is
// titled with the request it makes, so the heading *is* the request: "Sign in",
// not "Login pages that work" and not "Login issues". The heading has to match one
// of these as a whole, which is what lets a documentation page, a signed-in
// settings page and a blog post titled after the subject be served. The list is
// per language rather than derived, because a wall's title is a fixed phrase and
// translating a subject title is not what it is for.
var localSignInHeadings = []string{
	"sign in", "log in", "login", "signin", "sign-in", "log-in", "log on", "sign on",
	"sign in to continue", "log in to continue", "login required", "sign in required",
	"authentication required", "authorization required", "sign in to your account",
	"log in to your account", "please sign in", "please log in", "member login",
	"account login", "connexion", "se connecter", "anmelden", "anmeldung",
	"iniciar sesión", "iniciar sesion", "登录", "登入", "ログイン", "サインイン",
	"로그인", "вход", "تسجيل الدخول",
}

// localSignInPrefixes are the openings a wall uses when its heading names the
// site as well as the request. Most consoles write "Sign in to <site>" above the
// form — the live github.com/login answers `<h1>Sign in to GitHub</h1>` — and the
// whole-heading list cannot carry every site name. A prefix is read only when the
// page shows a credential field, which is what keeps a subject title that opens the
// same way a page; see localNamesSignIn.
var localSignInPrefixes = []string{
	"sign in to ",
	"log in to ",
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
	// The login wall decides on its own, because it is the one shape whose two
	// halves are each an ordinary page and only their conjunction is not: the
	// credential field with the page naming a sign-in above it. Measured against
	// the documentation and settings pages that hold the same field, no scoring
	// threshold separated them, so the conjunction is stated instead.
	if signals.loginWall {
		return signals.describe(), true
	}
	// A challenge decides on its own. The markers are only the orchestration the
	// edge loads into the answer it serves while it decides about a visitor, and
	// they are measured on that answer and on no document; requiring a second
	// finding served a real interstitial that rendered a heading and several
	// paragraphs of prose, which is what an interstitial for a site with a
	// description in it looks like. Nothing else about such a page is a finding,
	// so the marker is the verdict rather than half of one.
	if signals.challenge {
		return signals.describe(), true
	}
	// A refusal page decides on its own, for the same reason: the title that names
	// the refusal and the reference number an edge gives a blocked visitor are what
	// the edge wrote, and a page a reader asked for carries neither. Measured on
	// the answers a WAF served instead of the page (a 403 body from a CDN and three
	// standard refusal pages) against the help, documentation and notes pages about
	// the same sentences.
	if signals.refusal {
		return signals.describe(), true
	}
	// Otherwise two independent findings must agree, and one of them must be
	// strong.
	if signals.count() < 2 || !signals.strong() {
		return "", false
	}
	return signals.describe(), true
}

// localPageSignals is the evidence one page carries. Each field is decided from a
// different part of the page, so two of them agreeing is two findings rather than
// one measured twice.
type localPageSignals struct {
	// credential: the markup holds a password field a reader can see.
	credential bool
	// signsIn: the page's title or one of its own headings names the act of
	// signing in, rather than the element or an action on an existing account.
	signsIn bool
	// loginWall: the credential field and the sign-in name together. Either alone
	// is an ordinary page; see localReadPageSignals.
	loginWall bool
	// mostlyPayload: the page is a program with a caption, not a document.
	mostlyPayload bool
	// selfNaming: a gate phrase is in the page's title or one of its own
	// headings, and in its body too.
	selfNaming bool
	// gateWordsOnly: once the gate phrases are removed, the page has no text of
	// its own left.
	gateWordsOnly bool
	// challenge: the markup carries the orchestration the edge loads into the
	// answer it serves while it decides, and not the detector it injects into every
	// page. It is decided on its own, before the score; see localSoftBlock.
	challenge bool
	// challengeKind names the orchestration a challenge was read from, so the
	// reason tells an operator which edge answered.
	challengeKind string
	// refusal: the page names itself a refusal in its title and carries the
	// reference number the edge gives a blocked visitor. It is decided on its own,
	// before the score; see localSoftBlock.
	refusal bool
	// turnstile: the markup embeds a Turnstile widget. The same bytes are on the
	// documentation of the widget and on a contact form built with it, so the widget
	// is one finding of the score rather than a verdict of its own.
	turnstile bool
	// structureless: the page names no section of its own and keeps no sentence of
	// its own writing, so it has no document in it whatever it says.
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
	// The wall is the field and the request together. A documentation page that
	// teaches the element and a signed-in page that changes the password both hold
	// the field; a wall's byte-identical form in the measured fixtures is what
	// forced the second half of the rule onto the words.
	signals.signsIn = localNamesSignIn(facts.page.Title, content, facts.structure)
	signals.loginWall = signals.credential && signals.signsIn
	signals.challengeKind = facts.structure.markers.orchestration
	signals.challenge = signals.challengeKind != ""
	signals.turnstile = facts.structure.markers.turnstile
	// A refusal page names itself in its title and carries the reference number the
	// edge gives a blocked visitor. Neither half decides alone: a help page about
	// the sentence is titled after its subject, and an article that quotes the
	// refusal and the label is written by a person about the mechanism.
	signals.refusal = localNamesARefusal(facts.page.Title) && localCarriesRequestIdentifier(content)
	signals.mostlyPayload = signals.rendered > 0 &&
		signals.rendered <= localSoftBlockPayloadMaxRendered &&
		payloadShareOf(facts.structure, signals.markup) >= localSoftBlockPayloadMin
	// The phrase signals are measured on a page short enough to be a caption, and
	// on any page that shows a credential field: a wall writes its request in the
	// heading, and the phrases are what explain a refusal under a program. Every
	// other page leaves them unmeasured, because localOwnWords and
	// localNamesItselfAGate each make a pass over the whole rendering and the
	// rendering is capped at 400,000 characters (see localSoftBlockPhraseMaxRendered).
	if signals.rendered <= localSoftBlockPhraseMaxRendered || signals.credential {
		ownWords, phrase := localOwnWords(facts.page.Content, facts.page.Title)
		// A caption is one short block: it names no section of its own and offers no
		// link out. That is what separates a challenge written in a language the
		// phrase list does not cover from a short real page, which keeps a heading or
		// a link and renders more than one block. The measured interstitials render
		// 29 to 66 characters with neither; the shortest must-serve page measured
		// renders 114 with a heading, and the recorded help page renders 114 with a
		// heading and a link.
		signals.structureless = signals.rendered > 0 &&
			signals.rendered <= localSoftBlockPageMaxRendered &&
			len(localHeadings(content)) == 0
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

// strong reports whether a page carries a finding about its content rather than
// about the wrapper it was served in: a caption under a program, a page that
// names itself a gate, or a page that says nothing but gate text. The missing
// structure only corroborates those.
//
// The challenge marker is not among them because it is not scored at all: it is
// decided before the score (see localSoftBlock), since the orchestration is only
// on the answer the edge serves while it decides about a visitor.
func (s localPageSignals) strong() bool {
	return s.mostlyPayload || s.selfNaming || s.gateWordsOnly
}

// count is how many independent findings the page carries. Two are required.
// The credential field is not one of them: it is half of a wall, and counting it
// alone refused the documentation and settings pages measured in round 4. The
// challenge marker is not one either: it refuses on its own, before this count is
// read. The Turnstile widget is one, because it corroborates a page it may merely
// be embedded in rather than deciding about it.
func (s localPageSignals) count() int {
	total := 0
	for _, found := range []bool{
		s.mostlyPayload, s.selfNaming, s.gateWordsOnly, s.structureless, s.turnstile,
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
	switch {
	case s.loginWall:
		kind = "login wall"
	case s.refusal:
		kind = "refusal page"
	}
	return "the page is a " + kind + ": " + strings.Join(s.observed(), ", and ")
}

// observed lists the signals that fired, in the order a reader would notice
// them.
func (s localPageSignals) observed() []string {
	var found []string
	if s.loginWall {
		found = append(found, "a credential field a visitor can see under a heading that asks for the sign-in")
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
		switch s.challengeKind {
		case localOrchestrationAnubis:
			found = append(found, "Anubis's challenge orchestration")
		default:
			found = append(found, "Cloudflare's interstitial orchestration")
		}
	}
	if s.refusal {
		found = append(found, "a refusal in its title and the reference number an edge gives a blocked visitor")
	}
	if s.turnstile {
		found = append(found, "a Turnstile widget the page embeds")
	}
	if s.structureless {
		found = append(found, "no document structure beyond one short block")
	}
	return found
}

// localNamesSignIn reports whether the page is titled with the request to sign
// in: one of its headings or its title names the sign-in, rather than naming a
// subject or an action on an existing account. It is the second half of the
// login-wall rule, and it is read from the words for a measured reason: a wall and
// a documentation page teaching the field were built with byte-identical forms, so
// only the writing above the field tells them apart.
//
// The match is on the whole heading because a wall's heading is the request, while
// a page about signing in names a subject: "Login pages that work", "Login issues"
// and "Change password" all contain a word from the list and none of them is a
// wall. The prose is deliberately not read: trying it refused a documentation page
// whose prose says the field is used on a sign-in form, and a settings page that
// says the reader must sign in again afterwards.
//
// A wall that names the site accepts a prefix, because most consoles title theirs
// "Sign in to <site>" or "Log in to <site>" — the live github.com/login answers
// `<h1>Sign in to GitHub</h1>` above a visible password field. The prefix is only
// read when the form is the page: the credential field, and fewer than
// localSignInProseMax letters of the page's own writing above that form. A page
// that explains the sign-in writes the explanation there — "Sign in to the docs"
// above two sentences about the portal — and is served, while a wall puts the
// heading and then the field.
func localNamesSignIn(title, body string, shape localDocumentShape) bool {
	if localSignInNamesOneOfTheHeadings(title, body) {
		return true
	}
	if !shape.credential || shape.proseBeforeCredentialForm >= localSignInProseMax {
		return false
	}
	names := []string{title}
	names = append(names, localHeadings(body)...)
	for _, name := range names {
		if localSignInPrefixesASite(name) {
			return true
		}
	}
	return false
}

// localNamesARefusal reports whether the page's title is one of the sentences a
// WAF writes where the document's own name belongs. The title is the one place a
// page names itself, so it is what tells a refusal from a page about one: a help
// page is titled "Fix permission errors" and a documentation page "Error 1020",
// while the page the edge served in place of the document is titled with the
// refusal itself.
func localNamesARefusal(title string) bool {
	for _, part := range localTitleParts(title) {
		normalized := strings.TrimRight(localNormalizeHeading(part), "!.:")
		for _, phrase := range localRefusalTitlePhrases {
			if normalized == phrase {
				return true
			}
		}
	}
	return false
}

// localTitleParts splits a title at the separators a page puts between its own
// name and the site's. A refusal is titled with the sentence alone, and the site
// name after the separator is dropped, so "Attention Required! | Cloudflare"
// answers with "Attention Required!" while "Access Denied troubleshooting" keeps
// its subject and matches no phrase as a whole.
func localTitleParts(title string) []string {
	parts := []string{title}
	for _, separator := range localTitleSeparators {
		var next []string
		for _, part := range parts {
			next = append(next, strings.Split(part, separator)...)
		}
		parts = next
	}
	return parts
}

// localCarriesRequestIdentifier reports whether the rendering carries the
// reference number an edge gives a blocked visitor, with the label that names it.
// The sentence alone is text a help page can carry; the identifier is what an
// answer served to a blocked visitor carries and an article does not.
func localCarriesRequestIdentifier(content string) bool {
	lowered := strings.ToLower(localOutsideCode(content))
	for _, label := range localRequestIdentifierLabels {
		if strings.Contains(lowered, label) {
			return true
		}
	}
	return false
}

// localSignInNamesOneOfTheHeadings reports whether the title or a heading is one
// of the wall's phrases as a whole.
func localSignInNamesOneOfTheHeadings(title, body string) bool {
	names := []string{title}
	names = append(names, localHeadings(body)...)
	for _, name := range names {
		normalized := localNormalizeHeading(name)
		for _, heading := range localSignInHeadings {
			if normalized == heading {
				return true
			}
		}
	}
	return false
}

// localSignInPrefixesASite reports whether a name opens with a wall's request and
// goes on to name the site. The site name has to follow the prefix, so "Sign in
// to" ending the heading is not the wall's request. Whether the name is the page's
// request or its subject is decided by localNamesSignIn: "Sign in to the docs" is
// a subject title above a paragraph, and the wall's request above the field alone.
func localSignInPrefixesASite(name string) bool {
	normalized := localNormalizeHeading(name)
	for _, prefix := range localSignInPrefixes {
		if !strings.HasPrefix(normalized, prefix) {
			continue
		}
		if strings.TrimSpace(strings.TrimPrefix(normalized, prefix)) != "" {
			return true
		}
	}
	return false
}

// localNormalizeHeading is the form a heading is compared in: lowercased, without
// the ellipsis a wall ends its title with.
func localNormalizeHeading(name string) string {
	normalized := strings.TrimSpace(strings.ToLower(name))
	normalized = strings.TrimSuffix(normalized, "...")
	return strings.TrimSpace(normalized)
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
