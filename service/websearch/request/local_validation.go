package request

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/service/redaction"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
)

type localDownload struct {
	target, requested  string
	mode               localFetchMode
	key                string
	ttl                time.Duration
	shared, revalidate bool
}

// Keep storage under the flight's ownership check. A private or uncacheable
// response can only be identified after the GET has returned.
type localPublication struct {
	key                string
	retention          time.Duration
	noStore, confirmed bool
}

func (r localRequester) cachedPage(ctx context.Context, raw string, mode localFetchMode, ttl time.Duration) (forwardEntry, bool, error) {
	policy := gatewaypolicy.Get()
	download := localDownload{target: localFetchTarget(raw), requested: strings.TrimSpace(raw), mode: mode, ttl: ttl, revalidate: policy.Enabled}
	client := r.httpClient()
	address, err := url.Parse(download.target)
	if err == nil && address.User == nil && client.Jar == nil && ttl > 0 && !redaction.IsProtectedRequest(ctx) {
		download.shared = policy.Enabled && policy.PublicFetch && address.RawQuery == "" && !address.ForceQuery
		download.key, _ = download.cacheKey(ctx)
	}
	if download.key == "" {
		entry, err := download.read(ctx, client, forwardEntry{})
		return entry, false, err
	}
	previous, fresh := lookupForward(download.key)
	if fresh {
		return previous, true, nil
	}
	// A response that turns out to be private must never reach a waiter in
	// another tenant, even when the original URL looks public.
	flightKey := download.key
	if download.shared {
		flightKey = tenantCacheKey(ctx, download.key)
	}
	entry, _, err := forwardFlights.join(ctx, flightKey, ttl, func(ctx context.Context) (forwardEntry, error) {
		if download.shared {
			if current, found := lookupForward(download.key); found {
				current.publication = &localPublication{confirmed: true}
				return current, nil
			}
		}
		return download.read(ctx, client, previous)
	})
	return entry, err == nil && (entry.publication == nil || entry.publication.confirmed), err
}

func (download localDownload) cacheKey(ctx context.Context) (string, error) {
	key := CacheKeyFor(websearch_setting.ProviderLocal, download.mode.cacheKey(download.target)+"\x00"+download.ttl.String())
	if download.shared {
		key = CacheKeyFor("public", key)
	} else {
		key = tenantCacheKey(ctx, key)
	}
	return forwardGenerations.key(ctx, cacheRedis(), forwardSubject("", download.target), key)
}

func setLocalValidators(req *http.Request, stored http.Header) {
	if tag := stored.Get("ETag"); tag != "" {
		req.Header.Set("If-None-Match", tag)
	}
	if modified := stored.Get("Last-Modified"); modified != "" {
		req.Header.Set("If-Modified-Since", modified)
	}
}

// net/http copies validators to redirects. They refer to only the original
// resource. Keep the protected client's redirect checks on every hop.
func conditionalFetchClient(client *http.Client) *http.Client {
	scoped := *client
	scoped.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		req.Header.Del("If-None-Match")
		req.Header.Del("If-Modified-Since")
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &scoped
}

func validLocalConfirmation(req *http.Request, resp *http.Response, previous forwardEntry) bool {
	if len(previous.Body) == 0 || resp.Request == nil || resp.Request.Response != nil || resp.Request.URL.String() != previous.FinalURL {
		return false
	}
	tag := req.Header.Get("If-None-Match")
	if tag == "" {
		return req.Header.Get("If-Modified-Since") != ""
	}
	newTag := resp.Header.Get("ETag")
	return newTag == "" || strings.TrimPrefix(tag, "W/") == strings.TrimPrefix(newTag, "W/")
}

func (download localDownload) validated(entry forwardEntry, resp *http.Response, confirmed bool) forwardEntry {
	headers := make(http.Header)
	for _, key := range []string{"ETag", "Last-Modified", "Vary", "Cache-Control", "Expires"} {
		values := resp.Header.Values(key)
		if confirmed && len(values) == 0 {
			values = entry.Header.Values(key)
		}
		for _, value := range values {
			headers.Add(key, value)
		}
	}
	entry.Header = headers
	lifetime, allowed := localFreshness(headers, resp.Header, download.ttl)
	redirected := entry.FinalURL != download.target || (resp.Request != nil && resp.Request.Response != nil)
	if download.shared && redirected {
		allowed = false
	}
	publication := &localPublication{key: download.key, confirmed: confirmed, noStore: !allowed || download.key == ""}
	entry.publication = publication
	if publication.noStore {
		return entry
	}
	entry.FreshUntil = time.Now().Add(lifetime).UnixNano()
	publication.retention = lifetime
	if download.revalidate && !redirected && (headers.Get("ETag") != "" || headers.Get("Last-Modified") != "") {
		// Expiry only permits a conditional GET. A network error never serves stale content.
		publication.retention = max(lifetime, 24*time.Hour)
	}
	return entry
}

func localFreshness(headers, received http.Header, ttl time.Duration) (time.Duration, bool) {
	if len(received.Values("Set-Cookie")) > 0 || !supportedLocalVary(headers) {
		return 0, false
	}
	directives := map[string]string{}
	for _, field := range headers.Values("Cache-Control") {
		for _, directive := range strings.Split(field, ",") {
			name, value, _ := strings.Cut(strings.TrimSpace(directive), "=")
			name = strings.ToLower(strings.TrimSpace(name))
			if name == "no-store" || name == "private" {
				return 0, false
			}
			if _, exists := directives[name]; exists && (name == "max-age" || name == "s-maxage") {
				return 0, false
			}
			directives[name] = strings.Trim(strings.TrimSpace(value), "\"")
		}
	}
	if _, revalidate := directives["no-cache"]; revalidate {
		return 0, true
	}
	date, err := http.ParseTime(received.Get("Date"))
	if err != nil {
		date = time.Now()
	}
	age, _ := strconv.ParseUint(received.Get("Age"), 10, 32)
	elapsed := max(time.Duration(age)*time.Second, time.Since(date), 0)
	for _, key := range []string{"s-maxage", "max-age"} {
		if value, has := directives[key]; has {
			seconds, err := strconv.ParseUint(value, 10, 32)
			if err != nil {
				return 0, false
			}
			return max(0, min(ttl, time.Duration(seconds)*time.Second-elapsed)), true
		}
	}
	if expires := headers.Get("Expires"); expires != "" {
		until, err := http.ParseTime(expires)
		if err != nil {
			return 0, true
		}
		return max(0, min(ttl, until.Sub(date)-elapsed)), true
	}
	return ttl, true
}

// The agent is in the cache key and the other supported fields are fixed
// headers in localRequestHeaders. All other variants bypass storage.
func supportedLocalVary(headers http.Header) bool {
	for _, field := range headers.Values("Vary") {
		for _, name := range strings.Split(field, ",") {
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "", "accept", "accept-language", "accept-encoding", "upgrade-insecure-requests", "user-agent":
			default:
				return false
			}
		}
	}
	return true
}
