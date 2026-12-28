package request

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/service/websearch/abstract"
)

var errLocalFetchTimeout = errors.New("websearch: local fetch deadline reached")

type localRawRead struct {
	origin, target *url.URL
	budget         localBodyBudget
}

func (download localDownload) completeView(ctx context.Context, client *http.Client, raw localRawRead, viewer forwardEntry) (forwardEntry, error) {
	file, err := raw.read(ctx, client, download.mode)
	if err != nil {
		if ctx.Err() != nil && context.Cause(ctx) != errLocalFetchTimeout {
			return forwardEntry{}, ctx.Err()
		}
		if len(viewer.Body) == 0 {
			return forwardEntry{}, abstract.ErrEmptyContent
		}
		// A partial page may be useful now but must not mask a recovered file.
		viewer.publication.noStore = true
		viewer.publication.retention = 0
		return viewer, nil
	}
	return download.validatedFile(viewer, file), nil
}

func (raw localRawRead) client(client *http.Client) *http.Client {
	scoped := *client
	scoped.Jar = nil
	scoped.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !localRawDestination(raw.origin, req.URL, path.Base(raw.target.Path)) {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		return nil
	}
	return &scoped
}

func (raw localRawRead) read(ctx context.Context, client *http.Client, mode localFetchMode) (forwardEntry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw.target.String(), nil)
	if err != nil {
		return forwardEntry{}, err
	}
	mode.setHeaders(req)
	req.Header.Set("Accept", "text/plain,*/*;q=0.8")
	resp, err := raw.client(client).Do(req)
	if err != nil {
		return forwardEntry{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return forwardEntry{}, errors.New("incomplete raw response")
	}
	// Probe one byte past the remaining allowance to distinguish an exact fit
	// from a prefix. A truncated file must not replace the viewer.
	raw.budget.decoded++
	body, err := raw.budget.read(resp)
	if err != nil {
		return forwardEntry{}, err
	}
	if raw.budget.decoded == 0 || raw.budget.wire == 0 {
		return forwardEntry{}, errors.New("raw file exceeds remaining limit")
	}
	return raw.file(resp, body)
}

func (raw localRawRead) file(resp *http.Response, body []byte) (forwardEntry, error) {
	if disposition := resp.Header.Get("Content-Disposition"); disposition != "" {
		_, params, err := mime.ParseMediaType(disposition)
		if err != nil || params["filename"] != "" && params["filename"] != path.Base(raw.target.Path) {
			return forwardEntry{}, errors.New("unconfirmed raw attachment")
		}
	}
	contentType := resp.Header.Get("Content-Type")
	final := resp.Request.URL
	mediaType := common.MediaTypeOf(contentType)
	if localResponseKind(mediaType, body, final) != localMediaText {
		return forwardEntry{}, abstract.ErrUnsupportedContentType
	}
	decoded := decodeLocalText(body, contentType)
	if !localLooksLikeText(decoded) || strings.HasPrefix(http.DetectContentType(decoded), "text/html") {
		return forwardEntry{}, abstract.ErrUnsupportedContentType
	}
	page, err := localTextPage(decoded, mediaType, final)
	if err != nil {
		return forwardEntry{}, err
	}
	page.FinalURL = final.String()
	entry := page.entry()
	entry.Header = resp.Header
	return entry, nil
}

// The viewer and file may change independently. Neither validator confirms
// both resources, so a composite entry is refetched in full after expiry.
func (download localDownload) validatedFile(viewer, file forwardEntry) forwardEntry {
	lifetime, allowed := localFreshness(file.Header, file.Header, download.ttl)
	file.Header = nil
	file.publication = viewer.publication
	if !allowed || download.shared || viewer.publication.noStore {
		file.publication.noStore = true
		file.publication.retention = 0
		return file
	}
	now := time.Now()
	lifetime = max(0, min(lifetime, time.Unix(0, viewer.FreshUntil).Sub(now)))
	file.FreshUntil = now.Add(lifetime).UnixNano()
	file.publication.retention = lifetime
	return file
}
