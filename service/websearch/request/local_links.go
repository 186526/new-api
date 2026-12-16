package request

import (
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// localContentLinksHref reports whether the rendered body already links this
// address. The match runs to the closing parenthesis so a body link to ".../ab"
// does not stand in for the sidebar's ".../a".
func localContentLinksHref(content, href string) bool {
	return strings.Contains(content, "]("+href+")")
}

// localMaxAppendedLinks bounds the appendix. A page's full link set is a site
// map; the first forty in document order are the entries a reader is looking for.
const localMaxAppendedLinks = 40

// localMaxAppendedTables bounds how many tables the extractor writes beside the
// article. A repository page carries one listing; the cap keeps a page that
// spreads its data over a dozen layouts from filling the answer with grids.
const localMaxAppendedTables = 3

// localMaxAppendedTableRows bounds the rows one table may add, header included.
// It is sized to a repository's root listing, which is the table this rule
// exists for: the roots of rust-lang/rust, kubernetes/kubernetes and torvalds/linux
// carry 38, 36 and 42 rows, so a smaller ceiling would show a truncation marker at
// the top of the very page a reader most wants. Sixty-four leaves room for a
// sixty-three-entry listing, and a blog's comment grid is data too: nothing
// structural separates it from a listing, so the row budget below is what keeps a
// long grid from deciding the answer's size.
const localMaxAppendedTableRows = 64

// localMaxAppendedTableBudget bounds the rows every appended table adds together.
// Three tables at the per-table ceiling would otherwise add more than a typical
// article, and the ceiling is a property of the answer rather than of one table: a
// page whose side data is longer than this is summarised rather than answered in
// full. It is the per-table ceiling rounded up to a little over two whole tables.
const localMaxAppendedTableBudget = 160

// localTableMinRows is the row count at which a table is data rather than a
// block of the page's layout. One row is a badge strip or a single-cell spacer
// grid, which localIsLayoutTable already rejects for its own reasons; two rows
// are a spec table or a one-entry release list, which is content. The header row
// counts, because a grid is what its rows make together.
const localTableMinRows = 2

// localMaxScannedLinks bounds collection. The scan stops once it has this many
// candidates, which leaves room for the forty the appendix keeps after the links
// the body already carries are removed.
const localMaxScannedLinks = 300

// localSkippedLinkPrefixes never point at a page: a fragment stays on this one,
// and the other two open a client rather than a document.
var localSkippedLinkPrefixes = []string{"#", "javascript:", "mailto:", "tel:"}

// localCollectedLink is one link of the appendix.
type localCollectedLink struct {
	Text string
	Href string
}

// localLinkGroups are the page's links split by where they sit: the ones outside
// the page's chrome, which are the links the page itself offers, and the ones
// inside it, which are the site's menu, sidebar and footer. The split is what
// lets the appendix show the two apart instead of one flat list.
type localLinkGroups struct {
	Page   []localCollectedLink
	Chrome []localCollectedLink
}

// collectLocalLinks gathers the page's links, one per absolute address, in the
// two groups described by localLinkGroups. The text is the anchor's own text; a
// card whose only label is an image takes the image's alt.
//
// The links outside the page's chrome are collected first, and the ones inside
// it only with what is left of the budget. Document order alone spends the whole
// allowance on the header: github.com/sunoaki/vpp links its site navigation 85
// times ahead of the repository's file table, so the appendix of a repository
// page listed Copilot, Actions and Enterprises and not one file.
//
// The chrome answer is carried down the walk rather than asked of every anchor.
// Asking localInsideDropped per anchor made collection superlinear: it walks the
// ancestors and an <aside> ancestor scans its whole subtree, so a page with a
// few thousand archived links beside its article cost O(anchors × subtree) and
// two passes of it. Asking it once per element, and only while the answer is
// still no, is what keeps the walk linear.
func collectLocalLinks(doc *html.Node, base *url.URL, limit int) localLinkGroups {
	bodyLinks := make([]localCollectedLink, 0, limit)
	chromeLinks := make([]localCollectedLink, 0, limit)
	bodySeen := make(map[string]bool, limit)
	chromeSeen := make(map[string]bool, limit)
	var walk func(*html.Node, bool)
	walk = func(node *html.Node, inChrome bool) {
		if node.Type == html.ElementNode && localNodeHidden(node) {
			return
		}
		if node.Type == html.ElementNode && node.Data == "a" {
			// An anchor is never chrome itself, so it takes its container's answer.
			// Each bucket stops at the budget: nothing past it can be appended.
			if inChrome {
				if len(chromeLinks) < limit {
					chromeLinks = appendLocalLink(chromeLinks, chromeSeen, node, base)
				}
			} else if len(bodyLinks) < limit {
				bodyLinks = appendLocalLink(bodyLinks, bodySeen, node, base)
			}
			// An anchor holds no anchor, and its own text is already read.
			return
		}
		if !inChrome && node.Type == html.ElementNode && localDroppedElement(node) {
			inChrome = true
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child, inChrome)
		}
	}
	walk(doc, false)

	// The two buckets are merged with the dedupe the two passes used to share, so
	// an address the body already carries is not collected a second time as a
	// chrome link. Each bucket keeps its own order and its own budget: the groups
	// are what the appendix shows apart, so the chrome's share must not thin the
	// page's links. The appendix applies its total budget when it renders them.
	seen := make(map[string]bool, 2*limit)
	return localLinkGroups{
		Page:   mergeLocalLinks(bodyLinks, seen, limit),
		Chrome: mergeLocalLinks(chromeLinks, seen, limit),
	}
}

// mergeLocalLinks appends the addresses of one bucket that no earlier bucket
// carries, up to the budget.
func mergeLocalLinks(collected []localCollectedLink, seen map[string]bool, limit int) []localCollectedLink {
	links := make([]localCollectedLink, 0, len(collected))
	for _, link := range collected {
		if len(links) >= limit {
			break
		}
		if seen[link.Href] {
			continue
		}
		seen[link.Href] = true
		links = append(links, link)
	}
	return links
}

// appendLocalLink records one anchor as an appendix entry. An address the
// appendix never carries — a fragment, a script call, a mail address, an anchor
// with no label at all — adds nothing.
func appendLocalLink(links []localCollectedLink, seen map[string]bool, node *html.Node, base *url.URL) []localCollectedLink {
	href := strings.TrimSpace(localAttrValue(node, "href"))
	if href == "" || localLinkSkipped(href) {
		return links
	}
	text := strings.TrimSpace(localNodeText(node))
	if text == "" {
		text = localImageAlt(node)
	}
	resolved := resolveLocalHref(href, base)
	if text == "" || resolved == "" || seen[resolved] {
		return links
	}
	seen[resolved] = true
	return append(links, localCollectedLink{Text: text, Href: resolved})
}

func localLinkSkipped(href string) bool {
	lowered := strings.ToLower(href)
	for _, prefix := range localSkippedLinkPrefixes {
		if strings.HasPrefix(lowered, prefix) {
			return true
		}
	}
	return false
}

// localImageSource reports whether an image's src is a usable address. A lazy
// loader parks an inline placeholder there and keeps the real address in
// srcset or data-lazy-src, so the inline source is no address at all.
func localImageSource(src string) bool {
	return src != "" && !strings.HasPrefix(strings.ToLower(src), "data:")
}

// localImageAddress resolves the address an image actually loads from.
//
// A lazy loader leaves src empty, or parks an inline placeholder there, and
// keeps the real address in the attribute its own script named: data-src,
// data-lazy-src, data-original, data-actualsrc, or the first entry of srcset.
// Reading src alone turned those images into nothing, and a page of them into a
// page with no pictures.
//
// An address with no scheme is resolved against the page; a data: URI is a
// placeholder wherever it sits and names no file.
func localImageAddress(node *html.Node, base *url.URL) string {
	for _, key := range localImageAddressKeys {
		raw := strings.TrimSpace(localAttrValue(node, key))
		if localImageSource(raw) {
			return resolveLocalHref(raw, base)
		}
	}
	if candidate := localSrcsetAddress(localAttrValue(node, "srcset")); candidate != "" {
		return resolveLocalHref(candidate, base)
	}
	return ""
}

// localImageAddressKeys are the attributes a lazy loader writes the real address
// into, in the order their loaders are common. src goes first: a page that wrote
// it holds the address a browser shows before any script runs.
var localImageAddressKeys = []string{
	"src", "data-src", "data-lazy-src", "data-original", "data-actualsrc",
}

// localSrcsetAddress picks the address a srcset offers. The list is
// "url descriptor, url descriptor"; the first entry is the smallest candidate,
// and the address is all that is taken from it.
func localSrcsetAddress(srcset string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(srcset), ",")
	fields := strings.Fields(first)
	if len(fields) == 0 {
		return ""
	}
	if !localImageSource(fields[0]) {
		return ""
	}
	return fields[0]
}

// localImageAlt is the label of an anchor that holds an image and no text.
func localImageAlt(node *html.Node) string {
	image := findFirstLocalNode(node, "img")
	if image == nil {
		return ""
	}
	return collapseLocalSpace(strings.TrimSpace(localAttrValue(image, "alt")))
}

// localNavigationHeading names the group the site's own links sit under. The
// appendix's first group has no heading of its own: it continues the section
// `## Links` opened, so the page's links read as the page's and the navigation
// reads as something else.
const localNavigationHeading = "### Site navigation"

// renderLocalLinkAppendix writes the links the body does not already carry, the
// page's own links first and the site's navigation under a heading of its own. A
// page whose body links everything it has needs no appendix, and so does a page
// with no links.
//
// The split is what collectLocalLinks already knows: a blog index put its
// categories, tag cloud, archive years and footer credits in one flat list with
// the links to its posts, and a reader could not tell which entries were the
// page.
func renderLocalLinkAppendix(groups localLinkGroups, content string) string {
	page, navigation := missingLocalLinks(groups, content)
	if len(page) == 0 && len(navigation) == 0 {
		return ""
	}
	// The appendix is one budget, spent on the page's own links first: a site
	// map's chrome must not crowd out the entries the page itself offers, which
	// is the same rule collection already applies to the two buckets.
	budget := localMaxAppendedLinks
	shownPage := page
	if len(shownPage) > budget {
		shownPage = shownPage[:budget]
	}
	budget -= len(shownPage)
	shownNavigation := navigation
	if len(shownNavigation) > budget {
		shownNavigation = shownNavigation[:budget]
	}
	// Every entry the budget left out is counted, whichever group it is in. A
	// truncated navigation group that lost its whole section reports its loss
	// beside the page's own, because the appendix is one list and a marker that
	// counts only part of what is missing reads as a complete one.
	droppedPage := len(page) - len(shownPage)
	droppedNavigation := len(navigation) - len(shownNavigation)

	var out strings.Builder
	if len(shownPage) > 0 {
		pageMarker := droppedPage
		if len(shownNavigation) == 0 {
			pageMarker += droppedNavigation
			droppedNavigation = 0
		}
		out.WriteString("## Links\n\n")
		writeLocalLinkBullets(&out, shownPage, pageMarker)
	}
	if len(shownNavigation) > 0 {
		// A page whose own links are all already in the body has no first group.
		// Writing `## Links` and then nothing under it would open a section the
		// reader looks to for entries, so the navigation heading takes its place.
		if len(shownPage) > 0 {
			out.WriteString("\n" + localNavigationHeading + "\n\n")
		} else {
			out.WriteString("## Site navigation\n\n")
		}
		writeLocalLinkBullets(&out, shownNavigation, droppedNavigation)
	}
	return strings.TrimRight(out.String(), "\n")
}

// missingLocalLinks keeps the links the rendered body does not already carry,
// split by the group each belongs to. A label two links share is told apart by
// the address each one goes to, so a reader sees that the category 随笔 and the
// post 随笔 are two targets rather than a duplicate. The labels are counted
// across every collected link, not only the appended ones: the post 随笔 is
// rendered in the body as a heading, and the category 随笔 below it would read
// as the same entry written twice.
func missingLocalLinks(groups localLinkGroups, content string) (page, navigation []localCollectedLink) {
	// The count is taken before the body's own links are removed, because those
	// are the ones a label in the appendix may still be mistaken for.
	counted := make(map[string]int, len(groups.Page)+len(groups.Chrome))
	for _, link := range groups.Page {
		counted[link.Text]++
	}
	for _, link := range groups.Chrome {
		counted[link.Text]++
	}

	// The target each shared label carries is resolved across both groups, since
	// two links of one label may sit in different ones.
	all := append(append([]localCollectedLink{}, groups.Page...), groups.Chrome...)
	targets := localLinkTargets(all, counted)

	missing := func(links []localCollectedLink, offset int) []localCollectedLink {
		var kept []localCollectedLink
		for index, link := range links {
			if localContentLinksHref(content, link.Href) {
				continue
			}
			if target := targets[offset+index]; counted[link.Text] > 1 {
				link.Text = link.Text + " (" + escapeLocalLinkLabel(target) + ")"
			}
			kept = append(kept, link)
		}
		return kept
	}
	return missing(groups.Page, 0), missing(groups.Chrome, len(groups.Page))
}

// writeLocalLinkBullets writes one group of the appendix. truncated counts the
// entries its budget left out, so a summarised list never reads as a whole one.
func writeLocalLinkBullets(out *strings.Builder, links []localCollectedLink, truncated int) {
	for _, link := range links {
		out.WriteString("- [" + link.Text + "](" + link.Href + ")\n")
	}
	if truncated > 0 {
		out.WriteString(fmt.Sprintf("- … %d more links\n", truncated))
	}
}

// localLinkTargets names the target each link leads to, for the ones that share a
// label with another link. Two links whose targets still read the same once the
// query and the fragment are dropped carry the whole address instead, because a
// pagination strip's `Next?page=1` and `Next?page=2` are two pages of the
// listing and would otherwise both read as "/list".
func localLinkTargets(links []localCollectedLink, counted map[string]int) []string {
	targets := make([]string, len(links))
	groups := make(map[string][]int, len(links))
	for index, link := range links {
		targets[index] = localLinkLabelTarget(link.Href)
		if counted[link.Text] > 1 {
			groups[targets[index]] = append(groups[targets[index]], index)
		}
	}
	for _, indexes := range groups {
		if len(indexes) < 2 {
			continue
		}
		for _, index := range indexes {
			targets[index] = links[index].Href
		}
	}
	return targets
}

// localLinkLabelEscaper keeps a label the appendix writes from ending the link
// text early. A bracket closes it, and the extension refuses the text when the
// parens it holds are unbalanced, so those are escaped too. The backslash goes
// first, so a path that already holds one is not read as the start of an escape.
var localLinkLabelEscaper = strings.NewReplacer(
	`\`, `\\`,
	"[", `\[`,
	"]", `\]`,
	"(", `\(`,
	")", `\)`,
)

// escapeLocalLinkLabel writes text that sits inside the brackets of a markdown
// link, where an unescaped bracket or paren ends the label.
func escapeLocalLinkLabel(text string) string {
	return localLinkLabelEscaper.Replace(text)
}

// localLinkLabelTarget names the target an address leads to, which is what tells
// two links of the same label apart: a category and a post both called 随笔 read
// as "/categories/随笔/" and "/post/essays/".
//
// The path is written as the site names it rather than as the address encodes
// it, so a Chinese category reads in Chinese. url.Parse decodes the path already,
// and decoding it a second time would turn a path's literal %25 into %. The query
// and the fragment are left out: the two entries differ by the page they open,
// and a fragment is not a page. An address with no path is the site's front page,
// which the host names.
func localLinkLabelTarget(href string) string {
	parsed, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return href
	}
	path := parsed.Path
	if path == "" || path == "/" {
		return parsed.Host
	}
	return path
}

// collectLocalTablesBesideTheBody gathers the data tables the chosen container
// leaves out, in document order.
//
// A repository landing page keeps two things a reader wants: the README inside
// its <article>, and the listing of the files in a table beside it. Picking the
// article by density is what makes the README win over the repository chrome,
// and it also threw the table away — a fetch of github.com/sunoaki/vpp answered
// with the README and no file listing at all.
//
// The rule is structural, so it reads no class name and no host: a table whose
// subtree is not inside the chosen container, that holds a real grid rather than
// a page layout, and that is not page chrome, is data the page carries
// separately from the body. The link appendix is no substitute for it: a table
// row is a name, a message and a date, not a link.
func collectLocalTablesBesideTheBody(doc *html.Node, roots []*html.Node, base *url.URL) []*html.Node {
	var tables []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if len(tables) >= localMaxAppendedTables {
			return
		}
		if node.Type == html.ElementNode && localNodeHidden(node) {
			return
		}
		if node.Type == html.ElementNode && node.Data == "table" && localKeepsTableBesideTheBody(node, roots, base) {
			tables = append(tables, node)
			// A table inside a table is the layout of the outer one.
			return
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return tables
}

// localKeepsTableBesideTheBody reports whether a table holds data every chosen
// container leaves out. A table inside any one of them is that container's own
// data and is written by its walk; collecting it again would write it twice.
func localKeepsTableBesideTheBody(table *html.Node, roots []*html.Node, base *url.URL) bool {
	for _, root := range roots {
		if localInsideNode(table, root) {
			return false
		}
	}
	// A table the extractor drops is chrome: it sits in a nav or a footer, or the
	// page named the block around it as one.
	if localInsideDropped(table) || localInsideChromeNamed(table, roots) {
		return false
	}
	if localIsLayoutTable(table) {
		return false
	}
	return len(localTableRows(table, base)) >= localTableMinRows
}

// localInsideNode reports whether a node is the given node or sits within it.
func localInsideNode(node, ancestor *html.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if current == ancestor {
			return true
		}
	}
	return false
}

// localInsideChromeNamed reports whether a node sits within a block its class or
// id names as chrome. The named-chrome rule prunes inside the article, and a
// table beside it is held to the same reading: a grid inside a block named
// "sidebar" is the page's sidebar, not its data.
//
// The page's own wrapper is not that block. A wrapper holding both the article
// and the table describes where the two sit, so a page whose layout is named
// "nav-layout" keeps its listing.
func localInsideChromeNamed(node *html.Node, roots []*html.Node) bool {
	for current := node.Parent; current != nil; current = current.Parent {
		if current.Type != html.ElementNode || current.Data == "body" || current.Data == "html" {
			return false
		}
		for _, root := range roots {
			if localInsideNode(root, current) {
				return false
			}
		}
		if localChromeNamed(current) {
			return true
		}
	}
	return false
}

// appendLocalTables writes the tables kept beside the body. They go after the
// body because the article is what the reader came for, and each one keeps its
// own markdown grid.
//
// Two ceilings apply: one table keeps at most localMaxAppendedTableRows rows, and
// all of them together at most localMaxAppendedTableBudget. Either ceiling that
// bites writes how many rows it left out, so a summarised grid never reads as a
// complete one.
func appendLocalTables(out *strings.Builder, tables []*html.Node, base *url.URL) {
	budget := localMaxAppendedTableBudget
	for _, table := range tables {
		if budget <= 0 {
			return
		}
		// Collection already applied localTableMinRows, so every table here is data.
		rows := localTableRows(table, base)
		room := localMaxAppendedTableRows
		if budget < room {
			room = budget
		}
		truncated := 0
		if len(rows) > room {
			truncated = len(rows) - room
			rows = rows[:room]
		}
		budget -= len(rows)
		ensureLocalBlankLine(out)
		writeLocalTableRows(out, rows)
		if truncated > 0 {
			out.WriteString(fmt.Sprintf("| … %d more rows |\n", truncated))
		}
		ensureLocalBlankLine(out)
	}
}
