package request

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/service/websearch/abstract"
)

// localReadResponse turns one response's body into the page a caller receives.
// The three facts that decide how the body is read are the body itself, the
// media type the server named, and the two addresses the fetch has: the one it
// asked for and the one a redirect finished at. Everything else in the fetch is
// transport, so this is a function of a response rather than of a request.
func localReadResponse(body []byte, contentType string, requested, finalURL *url.URL, mode localFetchMode) (localPage, error) {
	mediaType := common.MediaTypeOf(contentType)
	address := localTextAddress(requested, finalURL)
	kind := localResponseKind(mediaType, body, address)
	switch kind {
	case localMediaHTML:
		document := localTrimCappedBody(decodeLocalHTML(body, contentType), len(body), int64(mode.limit))
		page, err := extractLocalDocument(document, finalURL, mode.keepLinks, len(body) >= mode.limit)
		if err != nil {
			return localPage{}, err
		}
		page.FinalURL = localAddressOf(finalURL)
		return page, nil
	case localMediaText:
		decoded := localTrimCappedBody(decodeLocalText(body, contentType), len(body), int64(mode.limit))
		page, err := localTextPage(decoded, mediaType, address)
		if err != nil {
			return localPage{}, err
		}
		page.FinalURL = localAddressOf(finalURL)
		return page, nil
	}
	return localPage{}, fmt.Errorf("%w: %s", abstract.ErrUnsupportedContentType, mediaType)
}

func localTextPage(decoded []byte, mediaType string, address *url.URL) (localPage, error) {
	text := string(decoded)
	if strings.TrimSpace(text) == "" {
		return localPage{}, abstract.ErrEmptyContent
	}
	// A hostname can supply the title, but its suffix never identifies code.
	view := localFileView{source: text}
	if address != nil && address.Path != "" && !strings.HasSuffix(address.Path, "/") {
		view.name = localSourceTitle(address)
	}
	page := view.filePage(mediaType)
	if page.Title == "" {
		page.Title = localSourceTitle(address)
	}
	return page, nil
}

// localAddressOf writes a URL as the address a fetch reports, or "" when there is
// none.
func localAddressOf(target *url.URL) string {
	if target == nil {
		return ""
	}
	return target.String()
}

// localResponseKind reports how a body is read. The header decides except where
// it says nothing: a server that names a source file no type at all, or names it
// application/octet-stream, still served a document, and the bytes and the
// address's extension say so.
func localResponseKind(mediaType string, body []byte, address *url.URL) localMediaKind {
	if mediaType == "" && localLooksLikeText(body) {
		// Parsing untyped code as HTML would eat a generic's angle brackets.
		prefix := strings.TrimPrefix(string(body[:min(len(body), localTextSniffBytes)]), "\uFEFF")
		if localSourceLanguageOf(address) != "" || localInterpreter(prefix) != "" {
			return localMediaText
		}
	}
	kind := localMediaKindOf(mediaType)
	if kind == localMediaUnknown && localGenericMediaType(mediaType) && localLooksLikeText(body) {
		// A server that names its file application/octet-stream still served the
		// file, and a code host does that for several extensions. The bytes decide,
		// and they decide only where the header says nothing.
		return localMediaText
	}
	return kind
}
