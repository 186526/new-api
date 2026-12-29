package channel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	common2 "github.com/186526/new-api/common"
	appconstant "github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/pkg/billingexpr"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relay/requestplugin"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/redaction"
	"github.com/186526/new-api/service/upstreamhealth"
	"github.com/186526/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// ApplyUpstreamBodyMetadata restores metadata that net/http cannot infer from
// a ReplayableBody. Callers must pass the original body because NewRequest
// hides its dynamic type behind req.Body's io.ReadCloser wrapper.
func ApplyUpstreamBodyMetadata(req *http.Request, body io.Reader) {
	replayable, ok := body.(common2.ReplayableBody)
	if !ok {
		return
	}

	req.ContentLength = replayable.Size()
	if req.GetBody == nil {
		req.GetBody = replayable.NewReader
	}

	// Each attempt reads from a cursor of its own. The transport copies req.Body
	// from a goroutine of its own, and an upstream that answers before it drained
	// the body leaves that goroutine reading while the relay starts the next
	// attempt against the same storage. On one shared cursor the two readers split
	// the bytes between them, so the retry declared the whole ContentLength and
	// then sent a prefix ("ContentLength=N with Body length M").
	//
	// The reader is also what the transport closes, and that is safe: NewReader
	// returns a new cursor over the same payload (a NopCloser over a fresh
	// bytes.Reader for a memory body, a separate descriptor for a disk one), so
	// closing it never closes the storage a retry still reads. It also closes at
	// the right moment, once the write that reads it finished, where doRequest's
	// own Close closed it while a full-duplex attempt was still copying.
	if reader, err := replayable.NewReader(); err == nil {
		req.Body = reader
		return
	}

	// The storage is already closed and has no reader to give. Keep the request
	// constructible, and hide Close from the transport when the caller passed the
	// storage itself: BodyStorage satisfies ReplayableBody but also exposes
	// io.Closer, so the transport would close the shared replay source.
	if _, rawStorage := body.(common2.BodyStorage); rawStorage {
		req.Body = io.NopCloser(body)
	}
}

// BodyHandoff owns an outbound request body until the request reaches the
// transport, the only other code that closes it. ApplyUpstreamBodyMetadata
// installs a reader of its own — a separate descriptor for a disk body — so a
// return before the send leaves that descriptor open until a garbage
// collection runs the os.File finalizer, while the storage has already released
// its own ledger claim on the same bytes.
//
// It is exported for the adaptors that build their request by hand because they
// have to inspect the body between the build and the send; HandOverBody and the
// Close it defers keep that window leak-free.
type BodyHandoff struct {
	body   io.Closer
	handed bool
}

// HandOverBody takes ownership of the body installed on req. Call it right
// after the body is on the request and defer Close; Hand once the send is about
// to happen.
func HandOverBody(req *http.Request) *BodyHandoff {
	handoff := &BodyHandoff{}
	if req != nil {
		handoff.body = req.Body
	}
	return handoff
}

// Hand marks the body handed to the transport, which closes it from here on.
func (h *BodyHandoff) Hand() {
	h.handed = true
}

// Close closes the body of an attempt that never reached the transport. Call it
// deferred, right after the body is installed on the request.
func (h *BodyHandoff) Close() {
	if h == nil || h.handed || h.body == nil {
		return
	}
	_ = h.body.Close()
}

// StartRelayStreamKeepAlive publishes the stream response headers and, when the
// heartbeat is enabled and this request allows it, commits the response with
// the first heartbeat so a slow prefill never leaves the connection silent.
// With the heartbeat off only the headers are set and the response stays
// uncommitted until the first data frame. Callers invoke it only after the
// upstream accepted the request, so an attempt that fails before that point
// still reaches the client as its real status code.
func StartRelayStreamKeepAlive(c *gin.Context, info *common.RelayInfo) {
	helper.SetEventStreamHeaders(c)
	generalSettings := operation_setting.GetGeneralSetting()
	if !generalSettings.PingIntervalEnabled || info.DisablePing {
		return
	}
	pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
	helper.StartStreamKeepAlive(c, pingInterval)
}

// streamErrorsSkipRetry reports whether this lane can raise only errors the
// retry loop stops on after a stream is accepted. Every error read after the
// headers were committed still reaches the client inside the answer it already
// reads, so a retry would write a second answer into that stream.
//
// That is a property of the error shape alone, not a promise the retry loop
// keeps: an in-stream error frame whose code starts with "channel:" is ranked as
// a channel error by types.IsChannelError, and DecideRelayRetry retries it
// before it reads the frame's skip-retry option. So this predicate narrows the
// lanes the release may look at, and the release itself also requires a
// committed response, which is what actually excludes a retry.
//
// Only the OpenAI chat lane qualifies: openai.OaiStreamHandler raises its
// in-stream errors with ErrOptionWithSkipRetry or ErrorCodeBadResponseBody.
// Every other lane can still retry after the stream started:
//
//   - the Claude handlers turn an error envelope inside a 2xx stream into a
//     500 (relay-claude.go, relay_responses.go), which the retry policy
//     matches;
//   - the Responses lane's buffered and streaming converters raise
//     ErrorCodeBadResponse with a 500 for a failed or unsupported event
//     (chat_via_responses.go, gemini/relay_responses.go);
//   - the image lane's stream handler does the same for an unreadable frame.
//
// RelayMode is checked as well as ApiType because the OpenAI adaptor serves
// several modes whose 2xx answer is not a chat stream, and because the
// chat-to-Responses upgrade and the server-search rounds rewrite the mode
// before the send.
func streamErrorsSkipRetry(info *common.RelayInfo) bool {
	if info == nil || info.ApiType != appconstant.APITypeOpenAI {
		return false
	}
	switch info.RelayMode {
	case constant.RelayModeChatCompletions, constant.RelayModeCompletions:
		return true
	}
	return false
}

func SetupApiRequestHeader(info *common.RelayInfo, c *gin.Context, req *http.Header) {
	if info.ChannelMeta != nil && info.ChannelType == appconstant.ChannelTypeAntigravity {
		req.Set("Content-Type", c.GetHeader("Content-Type"))
		return
	}
	if info.RelayMode == constant.RelayModeAudioTranscription || info.RelayMode == constant.RelayModeAudioTranslation {
		// multipart/form-data
	} else if info.RelayMode == constant.RelayModeRealtime {
		// websocket
	} else if info.RelayMode == constant.RelayModeSystemOne {
		req.Set("Content-Type", "application/json")
		req.Set("Accept", c.GetHeader("Accept"))
		for _, name := range []string{"TypeSafe-Danger-Zone-Images", "TypeSafe-Danger-Zone-Long-Context"} {
			if strings.EqualFold(strings.TrimSpace(c.GetHeader(name)), "true") {
				req.Set(name, "true")
			}
		}
	} else {
		req.Set("Content-Type", c.Request.Header.Get("Content-Type"))
		req.Set("Accept", c.Request.Header.Get("Accept"))
		if info.IsStream && c.Request.Header.Get("Accept") == "" {
			req.Set("Accept", "text/event-stream")
		}
	}
}

const clientHeaderPlaceholderPrefix = "{client_header:"

const (
	headerPassthroughAllKey        = "*"
	headerPassthroughRegexPrefix   = "re:"
	headerPassthroughRegexPrefixV2 = "regex:"
)

var passthroughSkipHeaderNamesLower = map[string]struct{}{
	// RFC 7230 hop-by-hop headers.
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},

	"cookie": {},

	// Additional headers that should not be forwarded by name-matching passthrough rules.
	"host":            {},
	"content-length":  {},
	"accept-encoding": {},

	// Do not passthrough credentials by wildcard/regex.
	"authorization":  {},
	"x-api-key":      {},
	"x-goog-api-key": {},

	// WebSocket handshake headers are generated by the client/dialer.
	"sec-websocket-key":        {},
	"sec-websocket-version":    {},
	"sec-websocket-extensions": {},
}

var headerPassthroughRegexCache sync.Map // map[string]*regexp.Regexp

func getHeaderPassthroughRegex(pattern string) (*regexp.Regexp, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil, errors.New("empty regex pattern")
	}
	if v, ok := headerPassthroughRegexCache.Load(pattern); ok {
		if re, ok := v.(*regexp.Regexp); ok {
			return re, nil
		}
		headerPassthroughRegexCache.Delete(pattern)
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	actual, _ := headerPassthroughRegexCache.LoadOrStore(pattern, compiled)
	if re, ok := actual.(*regexp.Regexp); ok {
		return re, nil
	}
	return compiled, nil
}

func IsHeaderPassthroughRuleKey(key string) bool {
	return isHeaderPassthroughRuleKey(key)
}
func isHeaderPassthroughRuleKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	if key == headerPassthroughAllKey {
		return true
	}
	lower := strings.ToLower(key)
	return strings.HasPrefix(lower, headerPassthroughRegexPrefix) || strings.HasPrefix(lower, headerPassthroughRegexPrefixV2)
}

func shouldSkipPassthroughHeader(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	lower := strings.ToLower(name)
	if _, ok := passthroughSkipHeaderNamesLower[lower]; ok {
		return true
	}
	return false
}

func applyHeaderOverridePlaceholders(template string, c *gin.Context, apiKey string, skipClientAccept bool) (string, bool, error) {
	trimmed := strings.TrimSpace(template)
	if strings.HasPrefix(trimmed, clientHeaderPlaceholderPrefix) {
		afterPrefix := trimmed[len(clientHeaderPlaceholderPrefix):]
		end := strings.Index(afterPrefix, "}")
		if end < 0 || end != len(afterPrefix)-1 {
			return "", false, fmt.Errorf("client_header placeholder must be the full value: %q", template)
		}

		name := strings.TrimSpace(afterPrefix[:end])
		if name == "" {
			return "", false, fmt.Errorf("client_header placeholder name is empty: %q", template)
		}
		if skipClientAccept && strings.EqualFold(name, "Accept") {
			return "", false, nil
		}
		if c == nil || c.Request == nil {
			return "", false, fmt.Errorf("missing request context for client_header placeholder")
		}
		clientHeaderValue := c.Request.Header.Get(name)
		if strings.TrimSpace(clientHeaderValue) == "" {
			return "", false, nil
		}
		// Do not interpolate {api_key} inside client-supplied content.
		return clientHeaderValue, true, nil
	}

	if strings.Contains(template, "{api_key}") {
		template = strings.ReplaceAll(template, "{api_key}", apiKey)
	}
	if strings.TrimSpace(template) == "" {
		return "", false, nil
	}
	return template, true, nil
}

// processHeaderOverride applies channel header overrides, with placeholder substitution.
// Supported placeholders:
//   - {api_key}: resolved to the channel API key
//   - {client_header:<name>}: resolved to the incoming request header value
//
// Header passthrough rules (keys only; values are ignored):
//   - "*": passthrough all incoming headers by name (excluding unsafe headers)
//   - "re:<regex>" / "regex:<regex>": passthrough headers whose names match the regex (Go regexp)
//
// Passthrough rules are applied first, then normal overrides are applied, so explicit overrides win.
func processHeaderOverride(info *common.RelayInfo, c *gin.Context) (map[string]string, error) {
	headerOverride := make(map[string]string)
	if info == nil {
		return headerOverride, nil
	}

	headerOverrideSource := common.GetEffectiveHeaderOverride(info)
	hasClientRequest := !info.IsChannelTest && c != nil && c.Request != nil && !redaction.IsProtectedRequest(c.Request.Context())
	skipClientAccept := info.ChannelMeta != nil && info.ChannelType == appconstant.ChannelTypeAntigravity

	passAll := false
	var passthroughRegex []*regexp.Regexp
	if hasClientRequest {
		for k := range headerOverrideSource {
			key := strings.TrimSpace(strings.ToLower(k))
			if key == "" {
				continue
			}
			if key == headerPassthroughAllKey {
				passAll = true
				continue
			}

			var pattern string
			switch {
			case strings.HasPrefix(key, headerPassthroughRegexPrefix):
				pattern = strings.TrimSpace(key[len(headerPassthroughRegexPrefix):])
			case strings.HasPrefix(key, headerPassthroughRegexPrefixV2):
				pattern = strings.TrimSpace(key[len(headerPassthroughRegexPrefixV2):])
			default:
				continue
			}

			if pattern == "" {
				return nil, types.NewError(fmt.Errorf("header passthrough regex pattern is empty: %q", k), types.ErrorCodeChannelHeaderOverrideInvalid)
			}
			compiled, err := getHeaderPassthroughRegex(pattern)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeChannelHeaderOverrideInvalid)
			}
			passthroughRegex = append(passthroughRegex, compiled)
		}
	}

	if passAll || len(passthroughRegex) > 0 {
		for name := range c.Request.Header {
			if shouldSkipPassthroughHeader(name) || (skipClientAccept && strings.EqualFold(name, "Accept")) {
				continue
			}
			if !passAll {
				matched := false
				for _, re := range passthroughRegex {
					if re.MatchString(name) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			value := strings.TrimSpace(c.Request.Header.Get(name))
			if value == "" {
				continue
			}
			headerOverride[strings.ToLower(strings.TrimSpace(name))] = value
		}
	}

	for k, v := range headerOverrideSource {
		if isHeaderPassthroughRuleKey(k) {
			continue
		}
		key := strings.TrimSpace(strings.ToLower(k))
		if key == "" {
			continue
		}

		str, ok := v.(string)
		if !ok {
			return nil, types.NewError(nil, types.ErrorCodeChannelHeaderOverrideInvalid)
		}
		if source := info.RuntimeHeaderClientSources[key]; info.UseRuntimeHeadersOverride && source != "" && skipClientAccept && (key == "accept" || source == "accept") {
			continue
		}
		if (!hasClientRequest || (skipClientAccept && key == "accept")) && strings.HasPrefix(strings.TrimSpace(str), clientHeaderPlaceholderPrefix) {
			continue
		}

		value, include, err := applyHeaderOverridePlaceholders(str, c, info.ApiKey, skipClientAccept)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeChannelHeaderOverrideInvalid)
		}
		if !include {
			continue
		}

		headerOverride[key] = value
	}
	return headerOverride, nil
}

func ResolveHeaderOverride(info *common.RelayInfo, c *gin.Context) (map[string]string, error) {
	return processHeaderOverride(info, c)
}

// ApplyHeaderOverride applies channel overrides after the adaptor's headers.
// Without a client request, only static values and {api_key} are resolved.
func ApplyHeaderOverride(info *common.RelayInfo, c *gin.Context, req *http.Request) error {
	headers, err := processHeaderOverride(info, c)
	if err != nil {
		return err
	}
	applyHeaderOverrideToRequest(req, headers)
	return nil
}

func applyHeaderOverrideToRequest(req *http.Request, headerOverride map[string]string) {
	if req == nil {
		return
	}
	for key, value := range headerOverride {
		req.Header.Set(key, value)
		// set Host in req
		if strings.EqualFold(key, "Host") {
			req.Host = value
		}
	}
}

// DoApiRequest sends one built request to the channel. A JSON body an adaptor
// built whole passes through the channel-bound upstream_request Hook after the
// adaptor finished the request, so a script may repair a non-standard member or
// add an X-* header; credential headers the adaptor wrote are never offered to
// it. A streamed body that reports no size is sent as built.
func DoApiRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	raw, err := readHookBody(requestBody)
	if err != nil {
		return nil, fmt.Errorf("read request body failed: %w", err)
	}
	if raw == nil {
		return doApiRequest(a, c, info, requestBody, nil)
	}
	return doApiRequest(a, c, info, bytes.NewReader(raw), raw)
}

// readHookBody answers the bytes an adaptor's request body holds whole, so the
// upstream_request Hook sees every JSON body the standard adaptors build: the
// settlement storage reader, a buffer and a reader all answer their bytes. It
// answers nil for a body it cannot hold whole, which leaves the request to the
// Hook's channel binding with the bytes the Go layer built.
func readHookBody(requestBody io.Reader) ([]byte, error) {
	if sized, ok := requestBody.(interface{ Size() int64 }); ok && sized.Size() > hookjs.SyntheticBodyLimit {
		return nil, nil
	}
	if sized, ok := requestBody.(interface{ Len() int }); ok && int64(sized.Len()) > hookjs.SyntheticBodyLimit {
		return nil, nil
	}
	switch requestBody.(type) {
	case *bytes.Reader, *bytes.Buffer, common2.ReplayableBody:
	default:
		return nil, nil
	}
	return io.ReadAll(requestBody)
}

// DoApiRequestWithBody hands a built JSON body to DoApiRequest.
func DoApiRequestWithBody(a Adaptor, c *gin.Context, info *common.RelayInfo, jsonBody []byte) (*http.Response, error) {
	if len(jsonBody) == 0 {
		return nil, errors.New("upstream request body is empty")
	}
	return DoApiRequest(a, c, info, bytes.NewReader(jsonBody))
}

// doApiRequest builds the upstream request. hookBody holds the JSON bytes a
// script may rewrite; nil sends the body unchanged.
func doApiRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader, hookBody []byte) (*http.Response, error) {
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	logger.LogDebug(c, "fullRequestURL: %s", common.SanitizeURLForLog(fullRequestURL))
	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		return nil, fmt.Errorf("new request failed: %w", err)
	}
	ApplyUpstreamBodyMetadata(req, requestBody)
	body := HandOverBody(req)
	defer body.Close()
	headers := req.Header
	err = a.SetupRequestHeader(c, &headers, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	requestplugin.ApplyHeaders(c, info, req.Header)
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	if err = ApplyHeaderOverride(info, c, req); err != nil {
		return nil, err
	}
	if hookBody != nil {
		repaired, target := middleware.ApplyUpstreamRequestHook(c, req, info.ChannelId, hookBody)
		rewriteBody := len(repaired) > 0 && !bytes.Equal(repaired, hookBody)
		if rewriteBody || target != nil {
			before := service.GatewayTarget{Path: req.URL.Path, Body: hookBody}
			after := service.GatewayTarget{Path: req.URL.Path, Body: repaired}
			if target != nil {
				after.Path = target.Path
			}
			if refusal := service.GuardGatewayHookModel(c, info, before, after); refusal != nil {
				return nil, refusal
			}
			upstreamhealth.ObserveRequestModel(c, after.Model())
		}
		if rewriteBody {
			req.Body = io.NopCloser(bytes.NewReader(repaired))
			req.ContentLength = int64(len(repaired))
			req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(repaired)), nil }
		}
		if target != nil {
			req.URL = target
		}
	}
	service.ObserveGatewayHTTP(c, info, req, hookBody)
	req = attachUpstreamTrace(req)
	body.Hand()
	resp, err := doRequest(c, req, info)
	if err != nil {
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	return resp, nil
}

func DoFormRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	logger.LogDebug(c, "fullRequestURL: %s", common.SanitizeURLForLog(fullRequestURL))
	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		return nil, fmt.Errorf("new request failed: %w", err)
	}
	ApplyUpstreamBodyMetadata(req, requestBody)
	body := HandOverBody(req)
	defer body.Close()
	// set form data
	req.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	headers := req.Header
	err = a.SetupRequestHeader(c, &headers, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	if err = ApplyHeaderOverride(info, c, req); err != nil {
		return nil, err
	}
	req = attachUpstreamTrace(req)
	body.Hand()
	resp, err := doRequest(c, req, info)
	if err != nil {
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	return resp, nil
}

// DoWssRequest dials the adaptor's upstream over WebSocket for the realtime
// and Responses WebSocket relays. It honors the channel proxy, is bound to the
// request context, and reports a rejected handshake as a *types.NewAPIError
// carrying the upstream status code (types.NewError preserves it).
func DoWssRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*websocket.Conn, error) {
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	fullRequestURL = toWebSocketURL(fullRequestURL)
	if targetURL, parseErr := url.Parse(fullRequestURL); parseErr == nil {
		common2.SetContextKey(c, appconstant.ContextKeyUpstreamRequestOrigin, targetURL.Scheme+"://"+targetURL.Host)
	}
	targetHeader := http.Header{}
	err = a.SetupRequestHeader(c, &targetHeader, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	headerOverride, err := processHeaderOverride(info, c)
	if err != nil {
		return nil, err
	}
	for key, value := range headerOverride {
		targetHeader.Set(key, value)
	}
	targetHeader.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	dialer := *websocket.DefaultDialer
	if info.ChannelSetting.Proxy != "" {
		proxyURL, _, proxyErr := common2.ParseProxyURLRuntime(info.ChannelSetting.Proxy)
		if proxyErr != nil {
			return nil, proxyErr
		}
		dialer.Proxy = http.ProxyURL(proxyURL)
	}
	if info.ChannelSetting.TLSInsecureSkipVerify {
		dialer.TLSClientConfig = common2.InsecureTLSConfig
	}
	targetConn, resp, err := dialer.DialContext(c.Request.Context(), fullRequestURL, targetHeader)
	if err != nil {
		statusCode := http.StatusInternalServerError
		if resp != nil {
			statusCode = resp.StatusCode
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
		}
		return nil, types.NewErrorWithStatusCode(fmt.Errorf("dial failed to %s: %w", common.SanitizeURLForLog(fullRequestURL), err), types.ErrorCodeDoRequestFailed, statusCode)
	}
	return targetConn, nil
}

// toWebSocketURL maps an http(s) endpoint to ws(s). Realtime adaptors already
// return ws(s) URLs, which pass through unchanged.
func toWebSocketURL(raw string) string {
	switch {
	case strings.HasPrefix(raw, "https://"):
		return "wss://" + strings.TrimPrefix(raw, "https://")
	case strings.HasPrefix(raw, "http://"):
		return "ws://" + strings.TrimPrefix(raw, "http://")
	default:
		return raw
	}
}

// UpstreamErrorHook is re-exported so the relay retry loop reaches the
// channel-bound error classifier without importing the middleware package.
func UpstreamErrorHook(c *gin.Context, channelId int, status int, body []byte) (hookjs.UpstreamErrorResult, bool) {
	return middleware.UpstreamErrorHook(c, channelId, status, body)
}

func DoRequest(c *gin.Context, req *http.Request, info *common.RelayInfo) (*http.Response, error) {
	service.ObserveGatewayHTTP(c, info, req, nil)
	return doRequest(c, req, info)
}

// keepUpstreamRedirectResponse stops net/http from following redirects while
// returning the upstream 3xx response to the relay without an extra error.
func keepUpstreamRedirectResponse(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

func doRequest(c *gin.Context, req *http.Request, info *common.RelayInfo) (*http.Response, error) {
	// The body is still ours until client.Do takes it over. DoApiRequest and
	// DoFormRequest already close an attempt that never got here, and DoRequest
	// callers hand over a body they built; this gate covers the one return left
	// in this function, the proxy client that failed to build.
	body := HandOverBody(req)
	defer body.Close()
	if refusal := requestplugin.Egress(c, info, req); refusal != nil {
		return nil, refusal
	}
	if refusal := service.GuardGatewayBudgetHTTP(c, info, req); refusal != nil {
		return nil, refusal
	}
	// A handler may rewrite info.IsStream from the answer's media type once this
	// call returns (chat_completions_via_responses, gemini_handler, image_handler),
	// so the release decision below is taken on the flag the request was sent with.
	clientWantsStream := info.IsStream
	// The release below needs a response the client already reads: until a byte
	// reached it, the attempt can still fail into a retry that re-reads the body.
	// Written() is sampled here because the writer chain is replaced by the
	// keepalive and by the protocol bridge during this attempt, and only this
	// sample separates "committed by this attempt" from "committed earlier".
	committedBefore := c.Writer.Written()
	client, err := service.GetHttpClientWithProxySettingsAttempt(info.ChannelSetting.Proxy, info.ChannelSetting, info.RetryIndex)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	if err := service.CheckDubiasDispatch(c); err != nil {
		return nil, err
	}
	body.Hand()
	// Clients are cached and shared across channels, so override redirect
	// behavior on a shallow copy instead of mutating the cached client. This
	// still reuses its transport and connection pools, including HTTP/2's
	// transparent stream retries.
	relayClient := *client
	relayClient.CheckRedirect = keepUpstreamRedirectResponse
	if common2.DebugEnabled && req != nil && req.URL != nil {
		policy := service.NormalizeHTTPTransportPolicy(info.ChannelSetting)
		logger.LogDebug(c, "http transport select: host=%s protocol=%s shards=%d policy=%s",
			req.URL.Host,
			policy.Protocol,
			policy.Shards,
			policy.String())
	}

	common2.SetContextKey(c, appconstant.ContextKeyUpstreamRequestOrigin, req.URL.Scheme+"://"+req.URL.Host)
	finishDubias := service.ObserveDubiasDispatch(c, info, req)
	resp, err := relayClient.Do(req)
	if finishDubias != nil && (resp != nil || upstreamRequestBodyWritten(req)) {
		finishDubias(resp)
	}
	if err != nil {
		dubiasTimeout := finishDubias != nil && upstreamRequestBodyWritten(req) && errors.Is(c.Request.Context().Err(), context.DeadlineExceeded)
		if dubiasTimeout || errors.Is(err, context.Canceled) && errors.Is(c.Request.Context().Err(), context.Canceled) {
			info.ClientCanceledUpstream = true
		}
		logger.LogError(c, common2.LogText("do request failed: %s", err.Error()))
		return nil, types.NewError(err, types.ErrorCodeDoRequestFailed, types.ErrOptionWithHideErrMsg("upstream error: do request failed"))
	}
	if resp == nil {
		return nil, errors.New("resp is nil")
	}
	info.UpstreamHeaderTime = time.Now()
	service.ObserveGatewayHTTPResponse(c, resp)
	upstreamhealth.ObserveHTTP(c, resp)
	commitUpstreamTrace(req, info, resp.Proto)
	info.UpstreamResponseHeaders = diagnosticUpstreamHeaders(resp.Header)
	info.AutoReasoning.ObserveHTTPBody(req)
	info.ImageCompression.ObserveHTTPBody(req, info.GetFinalRequestRelayFormat())
	// The response headers are still uncommitted here, so a rejected attempt
	// reaches the client as its real status code. Only an accepted stream
	// starts the keepalive, and it is started before the first byte of the body
	// is read, so a slow prefill cannot leave the connection silent.
	if info.IsStream && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		StartRelayStreamKeepAlive(c, info)
		// The release is narrower than the keepalive. A non-200 2xx goes through
		// RelayErrorHandler (compatible_handler.go:176 accepts only 200 as a
		// stream) and may be mapped to a retryable code by status_code_mapping,
		// which needs the body again. And the response can arrive while the
		// transport is still writing a large body, so client.Do alone does not
		// prove the body was sent; the trace's WroteRequest is the only signal
		// that the transport stopped reading the original reader.
		//
		// A committed response is required as well. A 200 event stream can carry
		// an error frame whose code starts with "channel:", which
		// types.IsChannelError ranks above the frame's own skip-retry option, so
		// DecideRelayRetry retries it unless the response is committed; M18's
		// DownstreamCommitted is what turns that retry into a stop. Written() is
		// sampled once, right here, and never again: the heartbeat's own write is
		// the only thing that can commit the response before this line. With the
		// heartbeat off (ping_interval_enabled defaults to false)
		// StartRelayStreamKeepAlive writes no byte, the condition below is false,
		// and the body is kept for the request's lifetime.
		//
		// The lane check does not exclude a bridged attempt by itself. The bridge
		// rewrites RelayMode to the channel's native one (nativeRelayMode), and a
		// channel whose native format is OpenAI lands on RelayModeChatCompletions
		// with ApiType APITypeOpenAI, so streamErrorsSkipRetry holds there although
		// the client reads Responses events. ProtocolBridgeApplied is recorded
		// while the bridge converts the body and stays set through DoRequest, so
		// the empty check below keeps every bridged lane out of this block
		// whatever mode it was rewritten to.
		//
		// The rewritten body a preprocessing pass installed is not touched; it
		// belongs to that pass.
		if resp.StatusCode == http.StatusOK &&
			clientWantsStream &&
			info.RelayMode != constant.RelayModeRealtime &&
			streamErrorsSkipRetry(info) &&
			info.ProtocolBridgeApplied == "" &&
			upstreamRequestBodyWritten(req) &&
			!committedBefore &&
			c.Writer.Written() {
			common2.ReleaseRequestBodyStorage(c)
			releaseBillingRequestBody(info)
		}
	}
	if common2.DebugEnabled {
		policy := service.NormalizeHTTPTransportPolicy(info.ChannelSetting)
		logger.LogDebug(c, "http transport negotiated: host=%s protocol=%s shards=%d policy=%s negotiated=%s",
			req.URL.Host,
			policy.Protocol,
			policy.Shards,
			policy.String(),
			resp.Proto)
	}

	if upID := resp.Header.Get(common2.RequestIdKey); upID != "" {
		c.Set(common2.UpstreamRequestIdKey, upID)
	}

	// Leave req.Body to the transport. It closes the body even on an error and
	// may close it asynchronously after Do returns, so closing it here would end
	// an attempt whose write goroutine is still copying a body the upstream
	// answered before draining.
	_ = c.Request.Body.Close()
	return resp, nil
}

// releaseBillingRequestBody drops the tiered_expr billing snapshot's alias of
// the client payload, which otherwise keeps the bytes alive until settlement.
// settlement re-runs the frozen expression through TryTieredSettle, so the body
// is only dropped when the expression never reads it: `param` and `header` are
// the two probes that read RequestInput fields, and a paid tier can depend on
// either. When the expression does call one of them the alias is left in place
// and the release saves only the storage's own copy.
//
// UsedVarsByHash returns nil when the expression is empty, fails to compile, or
// is missing from the cache, and reading a nil map yields false. A nil result
// means the probes could not be enumerated, not that they are absent, so only a
// non-nil set that names neither is proof the payload can go.
func releaseBillingRequestBody(info *common.RelayInfo) {
	if info == nil || info.TieredBillingSnapshot == nil || info.BillingRequestInput == nil {
		return
	}
	snapshot := info.TieredBillingSnapshot
	usedVars := billingexpr.UsedVarsByHash(snapshot.ExprString, snapshot.ExprHash)
	if usedVars == nil || usedVars["param"] || usedVars["header"] {
		return
	}
	info.BillingRequestInput.Body = nil
}

func DoTaskApiRequest(a TaskAdaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	fullRequestURL, err := a.BuildRequestURL(info)
	if err != nil {
		return nil, err
	}
	req, err := newTaskAPIRequest(c, fullRequestURL, requestBody)
	if err != nil {
		return nil, fmt.Errorf("new request failed: %w", err)
	}
	ApplyUpstreamBodyMetadata(req, requestBody)
	body := HandOverBody(req)
	defer body.Close()
	// Do NOT wrap requestBody in a GetBody closure here: returning the same
	// (already consumed) reader would make any transport-level retry silently
	// replay an empty body. http.NewRequest already derives a correct,
	// snapshot-based GetBody for *bytes.Reader/Buffer/strings.Reader bodies
	// (which most task adaptors pass in); ApplyUpstreamBodyMetadata wires the
	// same contract for bodies that explicitly implement ReplayableBody.
	// Otherwise GetBody stays nil so the transport fails the retry instead of
	// sending a corrupted request.

	err = a.BuildRequestHeader(c, req, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	if err = ApplyHeaderOverride(info, c, req); err != nil {
		return nil, err
	}
	body.Hand()
	resp, err := doRequest(c, req, info)
	if err != nil {
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	return resp, nil
}

func newTaskAPIRequest(c *gin.Context, fullRequestURL string, requestBody io.Reader) (*http.Request, error) {
	if c == nil || c.Request == nil {
		return nil, errors.New("task client request is missing")
	}
	return http.NewRequestWithContext(c.Request.Context(), c.Request.Method, fullRequestURL, requestBody)
}
