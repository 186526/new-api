package request

import (
	"strings"

	"golang.org/x/net/html"
)

// findLocalContentRoots picks the containers that hold the page's text. A page
// marks several: www.debian.org has six <article> elements, all of them one-line
// news headings, so taking the first one returns a headline instead of the page
// and taking the densest one returns the one entry that grew a paragraph. Every
// article that carries an article's worth of text is answered, in document
// order, and the chrome inside each is pruned as it would be for one.
//
// An <article> that holds a large share of the page wins over the densest
// container. github.com puts the repository chrome in <main> and the README in
// <article class="markdown-body">; the chrome is denser, so density alone picked
// it and the answer held "Latest commit" instead of the README.
//
// The body is what a page whose containers all come up short falls back to, so
// it is never a candidate here: its density always exceeds any child's, and
// choosing it by density would make the fallback unreachable.
func findLocalContentRoots(doc *html.Node) []*html.Node {
	var best *html.Node
	bestDensity := 0
	// articles collects every <article> in document order, with its density. The
	// chosen ones are read from it after the walk.
	var articles []localRootCandidate
	// hidden is the densest candidate sitting inside a dropped wrapper. Some
	// pages wrap their whole body in one — an ASP.NET <form runat="server">, an
	// <aside> used as the main column — and the wrapper is all walkLocalMarkdown
	// would need to descend through if nothing better qualifies.
	var hidden *html.Node
	hiddenDensity := 0
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && localContentCandidate(node) {
			density := localContentDensity(node)
			if localInsideDropped(node) {
				if density > hiddenDensity {
					hidden, hiddenDensity = node, density
				}
			} else {
				if density > bestDensity {
					best, bestDensity = node, density
				}
				if node.Data == "article" {
					articles = append(articles, localRootCandidate{node: node, density: density})
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)

	// The page's body text is the yardstick for a short container: a page of
	// 2292 characters whose containers are all small still has a body to fall
	// back to, while a page whose container holds a quarter of the text is the
	// page.
	pageBody := findFirstLocalNode(doc, "body")
	pageDensity := 0
	if pageBody != nil {
		pageDensity = localContentDensity(pageBody)
	}
	// A container is the page when it is large enough to stand on its own, or when
	// it is smaller but carries most of the document. The share test is the one
	// that keeps a short page whole: a sponsor banner of 162 characters beside a
	// 404 message is a block, and taking it would answer with advertising.
	//
	// The share is measured against the whole body, so a container holding the
	// article of a news page shares it with the masthead, the app strip and the
	// footer. On a CJK page the body is short in runes, which puts the article
	// just under the quarter and served the whole page instead: div.main of
	// jxnews.com.cn holds 561 runes of a 2,274-rune body, 24.7%, and the quarter
	// falls 1.3% short of it. A container at localExtractMinStandalone therefore
	// gets a 24% floor instead of the quarter, which is the same rule moved down
	// by a point: it still asks for a real share, and a single index card or a
	// trailing note cannot stand for the page.
	//
	// A share of the body's non-link text would separate the article from a list
	// better in principle, and was measured against the recorded jxnews page: its
	// div.main holds 15 of the body's 362 non-link runes, 4.1%, because almost
	// every rune of that page sits inside a link. Any non-link threshold that
	// keeps a listing page whole rejects that article, so the total-share floor
	// is the rule that holds both.
	enough := func(density int) bool {
		if density < localExtractMinChars {
			return false
		}
		if density >= localExtractMinStandalone {
			return density*100 >= pageDensity*localExtractMinStandaloneShare
		}
		return density*localExtractMinPageShare >= pageDensity && density*10 >= pageDensity*6
	}
	// An article is the page when it carries a real share of the densest container
	// beside it, which is the rule the single-article case already used: the
	// densest article wins over the container holding it and its chrome. Read over
	// every article instead of the one, a page that marks its entries as articles
	// keeps them all rather than the one that happens to hold the most text.
	//
	// A thread measures its posts as one list instead. On a forum, an issue page or
	// a question page the opening post is the dense one and each answer runs to a
	// few lines, so weighing an answer alone against the opening post put every
	// answer under the gate and served the question with none of the replies. The
	// siblings that share a parent are the discussion, and the gate is applied to
	// their combined text. Membership is the extractor's own text floor rather than
	// the gate, so a one-line note in the list does not ride in on the posts around
	// it, and a run that does not qualify falls back to the per-article rule.
	groups := localArticleGroups(articles)
	kept := make(map[*html.Node][]*html.Node, len(articles))
	inGroup := make(map[*html.Node]bool, len(articles))
	for _, group := range groups {
		members := localQualifyArticleGroup(group, enough, bestDensity)
		if len(members) == 0 {
			continue
		}
		// The run is answered at its first kept member, which is where it stands in
		// document order.
		kept[members[0]] = members
		for _, member := range members {
			if member != members[0] {
				inGroup[member] = true
			}
		}
	}
	qualifying := make([]*html.Node, 0, len(articles))
	for _, article := range articles {
		if inGroup[article.node] {
			continue
		}
		if members, ok := kept[article.node]; ok {
			for _, node := range members {
				// A member nested in a root already chosen would be written twice.
				if localInsideQualifyingRoot(node, qualifying) {
					continue
				}
				qualifying = append(qualifying, node)
			}
			continue
		}
		if !enough(article.density) {
			continue
		}
		if bestDensity > 0 && article.density*10 < bestDensity*4 {
			continue
		}
		// An article nested in another is that article's section rather than a
		// second one, and rendering both writes its text twice.
		if localInsideQualifyingRoot(article.node, qualifying) {
			continue
		}
		qualifying = append(qualifying, article.node)
	}
	if len(qualifying) > 0 {
		return qualifying
	}
	if best != nil && enough(bestDensity) {
		return []*html.Node{best}
	}
	// Nothing outside a dropped wrapper holds the page, which means the wrapper
	// is the page's layout rather than its chrome. Rendering the body would stop
	// at the same wrapper and answer with nothing.
	if hidden != nil && enough(hiddenDensity) {
		return []*html.Node{hidden}
	}
	if pageBody != nil {
		return []*html.Node{pageBody}
	}
	return []*html.Node{doc}
}

// localRootCandidate is one container the walk found, with the density it was
// scored by.
type localRootCandidate struct {
	node    *html.Node
	density int
}

// localArticleGroups splits the page's articles into runs of adjacent siblings.
// A run shares a parent and no element stands between its members, which is how
// a discussion list is written: one <article> per post, all of them children of
// the same container. An article nested inside another starts a run of its own,
// because its parent is the post rather than the list.
func localArticleGroups(articles []localRootCandidate) [][]localRootCandidate {
	groups := make([][]localRootCandidate, 0, len(articles))
	open := make(map[*html.Node]int, len(articles))
	for _, article := range articles {
		parent := article.node.Parent
		if index, ok := open[parent]; ok && localAdjacentSibling(groups[index][len(groups[index])-1].node, article.node) {
			groups[index] = append(groups[index], article)
			continue
		}
		groups = append(groups, []localRootCandidate{article})
		if parent != nil {
			open[parent] = len(groups) - 1
		}
	}
	return groups
}

// localAdjacentSibling reports whether no element stands between two siblings,
// so the pair is one run of the list rather than two lists with a block apart.
func localAdjacentSibling(previous, current *html.Node) bool {
	for node := current.PrevSibling; node != nil; node = node.PrevSibling {
		if node == previous {
			return true
		}
		if node.Type == html.ElementNode {
			return false
		}
	}
	return false
}

// localQualifyArticleGroup decides whether a run of sibling articles is one
// discussion, and which members of it the reader gets.
//
// The gate is applied to the run's combined text rather than to each member,
// because a reply is short by nature and a thread's opening post is not: the
// 40% rule read over the members alone dropped every answer and served the
// question with none of the replies. Membership is a different question, and it
// stays the extractor's absolute floor rather than the group's share: a card or
// a headline in the same run holds a line, and riding in on the neighbour's
// density would put it back in the answer. The run has to hold at least two such
// members, or there is no list and the single-article rule already covers it.
func localQualifyArticleGroup(group []localRootCandidate, enough func(int) bool, bestDensity int) []*html.Node {
	members := make([]localRootCandidate, 0, len(group))
	combined := 0
	for _, member := range group {
		if member.density < localExtractMinChars {
			continue
		}
		members = append(members, member)
		combined += member.density
	}
	if len(members) < 2 {
		return nil
	}
	if !enough(combined) {
		return nil
	}
	if bestDensity > 0 && combined*10 < bestDensity*4 {
		return nil
	}
	nodes := make([]*html.Node, 0, len(members))
	for _, member := range members {
		nodes = append(nodes, member.node)
	}
	return nodes
}

// localInsideQualifyingRoot reports whether a node sits inside one of the roots
// already chosen.
func localInsideQualifyingRoot(node *html.Node, roots []*html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		for _, root := range roots {
			if parent == root {
				return true
			}
		}
	}
	return false
}

// localInsideDropped reports whether a node sits within an element the extractor
// drops. Such a node is never the page's container: a sidebar's innermost list
// can hold more text than the article, and picking it answers with the site menu.
func localInsideDropped(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == html.ElementNode && localDroppedElement(parent) {
			return true
		}
	}
	return false
}

// localContentCandidate reports whether a node could hold the page's body at
// all. Any element that holds blocks qualifies: a page is free to name its
// wrapper anything, and 186526.xyz does — its body sits in
// <app><contents><group><card>. What is excluded is the elements that never hold
// a body, the elements the extractor drops, and the leaves that hold a phrase.
func localContentCandidate(node *html.Node) bool {
	switch node.Data {
	case "html", "head", "body", "title", "meta", "link":
		return false
	}
	if droppedElements[node.Data] || localContentLeafElements[node.Data] {
		return false
	}
	for _, attr := range node.Attr {
		if attr.Key == "role" {
			role := strings.ToLower(strings.TrimSpace(attr.Val))
			if role == "main" || role == "article" || role == "navigation" {
				return true
			}
		}
	}
	return true
}

// localContentContainer reports whether a node can be the page's container. A
// candidate inside a dropped wrapper is not one: the sidebars and menus those
// wrappers hold would compete with the article. findLocalContentRoot keeps such
// a candidate as a last resort, since some pages wrap their whole body in one.
func localContentContainer(node *html.Node) bool {
	return localContentCandidate(node) && !localInsideDropped(node)
}

// localContentDensity counts the characters a container contributes, ignoring
// the elements that never carry the body. Link text counts for less because a
// list of links is what a navigation block looks like.
//
// The count is in runes. A page of Chinese holds three bytes a character, so a
// byte count read a 120-character paragraph as 360 and made every threshold the
// extractor documents mean three times its stated size there.
func localContentDensity(node *html.Node) int {
	density := 0
	var walk func(*html.Node, bool)
	walk = func(current *html.Node, inLink bool) {
		if current.Type == html.ElementNode && localDroppedElement(current) {
			return
		}
		if localNodeHidden(current) {
			return
		}
		link := inLink || current.Data == "a"
		if current.Type == html.TextNode {
			length := localRuneLength(current.Data)
			if link {
				length /= 2
			}
			density += length
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child, link)
		}
	}
	walk(node, false)
	return density
}
