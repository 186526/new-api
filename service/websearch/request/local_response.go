package request

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// localReadResponse turns one response's body into the page a caller receives.
// The three facts that decide how the body is read are the body itself, the
// media type the server named, and the two addresses the fetch has: the one it
// asked for and the one a redirect finished at. Everything else in the fetch is
// transport, so this is a function of a response rather than of a request.
func localReadResponse(body []byte, contentType string, requested, finalURL *url.URL, mode localFetchMode) (localPage, error) {
	mediaType := common.MediaTypeOf(contentType)
	kind := localResponseKind(mediaType, body, localTextAddress(requested, finalURL))
	switch kind {
	case localMediaHTML:
		document := localTrimCappedBody(decodeLocalHTML(body, contentType), len(body), int64(mode.limit))
		page, err := extractLocalDocument(document, finalURL, mode.keepLinks)
		if err != nil {
			return localPage{}, err
		}
		page.FinalURL = localAddressOf(finalURL)
		return page, nil
	case localMediaText:
		text := capLocalText(string(localTrimCappedBody(decodeLocalText(body, contentType), len(body), int64(mode.limit))))
		if strings.TrimSpace(text) == "" {
			return localPage{}, abstract.ErrEmptyContent
		}
		// A plain-text answer carries no <title>, so the address names the document
		// and the address's extension names its language. Both travel on the page
		// into the cache, because a later range is sliced out of the cached body and
		// no header is read again. The title, the language and the outline mode name
		// the requested address when the redirect dropped the file extension; the
		// address the fetch finished at is still where it finished.
		return localPage{
			Title:    localTextTitle(requested, finalURL),
			Content:  text,
			Outline:  localTextOutlineMode(requested, finalURL, mediaType),
			Language: localTextLanguage(requested, finalURL),
			FinalURL: localAddressOf(finalURL),
		}, nil
	}
	return localPage{}, fmt.Errorf("%w: %s", abstract.ErrUnsupportedContentType, mediaType)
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
	if mediaType == "" && localSourceLanguageOf(address) != "" && localLooksLikeText(body) {
		// A source file with no type at all would otherwise be read as markup, and
		// an HTML parser eats a generic's angle brackets.
		return localMediaText
	}
	kind := localMediaKindOf(mediaType)
	if kind == localMediaUnknown && localUntypedBodyIsText(mediaType, body) {
		// A server that names its file application/octet-stream still served the
		// file, and a code host does that for several extensions. The bytes decide,
		// and they decide only where the header says nothing.
		return localMediaText
	}
	return kind
}
