package request

import (
	"net"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
)

func localRawAnchor(node *html.Node) bool {
	if node.Type != html.ElementNode || node.Data != "a" || localAttrValue(node, "href") == "" {
		return false
	}
	if _, download := localAttrValuePresent(node, "download"); download {
		return true
	}
	for _, label := range []string{localAttrValue(node, "aria-label"), localAttrValue(node, "title"), localNodeText(node)} {
		switch strings.ToLower(strings.Join(strings.Fields(label), " ")) {
		case "raw", "view raw", "raw file", "view raw file", "plain", "view as plain text", "download", "download file", "download raw file", "原始文件", "查看原文件", "下载", "下载文件":
			return true
		}
	}
	return false
}

// A single unambiguous file action is stronger evidence than any link in the source itself.
func (view localFileView) rawTarget(doc *html.Node, page *url.URL) *url.URL {
	if page == nil || view.name == "" {
		return nil
	}
	var target *url.URL
	var visit func(*html.Node) bool
	visit = func(node *html.Node) bool {
		if node.Type == html.ElementNode {
			switch node.Data {
			case "script", "style", "template", "pre", "code", "textarea", "noscript":
				return true
			}
			if node == view.block || localNodeHidden(node) {
				return true
			}
		}
		if localRawAnchor(node) {
			link, err := page.Parse(strings.TrimSpace(localAttrValue(node, "href")))
			if err != nil {
				return true
			}
			link.Fragment, link.RawFragment = "", ""
			if !localRawDestination(page, link, view.name) {
				return true
			}
			if target != nil && target.String() != link.String() {
				return false
			}
			target = link
			return true
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if !visit(child) {
				return false
			}
		}
		return true
	}
	if !visit(doc) {
		return nil
	}
	return target
}

func localRawDestination(page, candidate *url.URL, name string) bool {
	if candidate.User != nil || candidate.Host == "" || (candidate.Scheme != "http" && candidate.Scheme != "https") {
		return false
	}
	if page.Scheme == "https" && candidate.Scheme != "https" {
		return false
	}
	if strings.HasSuffix(candidate.Path, "/") || path.Base(candidate.Path) != name || candidate.String() == page.String() {
		return false
	}
	origin, dest := strings.ToLower(page.Hostname()), strings.ToLower(candidate.Hostname())
	if origin == dest {
		return true
	}
	if net.ParseIP(origin) != nil || net.ParseIP(dest) != nil {
		return false
	}
	source, err := publicsuffix.EffectiveTLDPlusOne(origin)
	if err != nil {
		return false
	}
	target, err := publicsuffix.EffectiveTLDPlusOne(dest)
	return err == nil && target == source
}
