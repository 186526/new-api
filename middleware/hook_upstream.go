package middleware

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/hookjs"

	"github.com/gin-gonic/gin"
)

const (
	// upstreamHookTimeout bounds the channel-bound request repair. A repair
	// that runs late is skipped, so the attempt is sent as built.
	upstreamHookTimeout = 200 * time.Millisecond
	// upstreamErrorBodyLimit bounds what an upstream_error script reads.
	upstreamErrorBodyLimit = 8 << 10
)

// ApplyUpstreamRequestHook offers a built outbound request to the
// administrator's kind=="upstream_request" script bound to its channel. It
// answers the body to send and the address the script chose; target is nil when
// the script kept the address. The script never sees a credential header and
// may add only X-* ones.
func ApplyUpstreamRequestHook(c *gin.Context, request *http.Request, channelId int, body []byte) (repaired []byte, target *url.URL) {
	if c == nil || request == nil || len(body) == 0 {
		return body, nil
	}
	input := hookjs.UpstreamRequestInput{
		Info: hookjs.HookInfo{
			Path:   request.URL.Path,
			Method: request.Method,
			Model:  requestModel(c),
			Group:  c.GetString(string(constant.ContextKeyUserGroup)),
		},
		TargetMap:   upstreamTargetMap(request),
		HeaderNames: hookHeaderNames(request),
		Body:        body,
	}
	ctx, cancel := context.WithTimeout(request.Context(), upstreamHookTimeout)
	defer cancel()
	hookResult, called := hookjs.RunUpstreamRequest(ctx, channelId, input)
	if !called || hookResult.Action != hookjs.RequestActionRewrite {
		return body, nil
	}
	for name, values := range hookResult.Headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	repaired = body
	if len(hookResult.Body) > 0 {
		repaired = hookResult.Body
	}
	if rewritten := rewrittenTarget(request.URL, hookResult.TargetMap); rewritten != nil {
		target = rewritten
	}
	return repaired, target
}

// rewrittenTarget reads the address a script asked for. A script may change
// the host, path and query of the request it was shown; the scheme and every
// credential header stay as the Go layer created them.
func rewrittenTarget(current *url.URL, targetMap map[string]string) *url.URL {
	if len(targetMap) == 0 || current == nil {
		return nil
	}
	rewritten := *current
	changed := false
	for key, value := range targetMap {
		switch key {
		case "host":
			if value != "" && value != current.Host {
				rewritten.Host = value
				changed = true
			}
		case "path":
			if value != "" && value != current.Path {
				rewritten.Path = value
				rewritten.RawPath = ""
				changed = true
			}
		case "query":
			if value != current.RawQuery {
				rewritten.RawQuery = value
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	return &rewritten
}

func hookHeaderNames(request *http.Request) []string {
	names := make([]string, 0, len(request.Header))
	for name := range request.Header {
		if !hookjs.IsCredentialHeader(name) {
			names = append(names, name)
		}
	}
	return names
}

func upstreamTargetMap(request *http.Request) map[string]string {
	if request == nil || request.URL == nil {
		return nil
	}
	return map[string]string{
		"host":   request.URL.Host,
		"path":   request.URL.Path,
		"query":  request.URL.RawQuery,
		"method": request.Method,
	}
}

// UpstreamErrorHook offers a failed upstream answer to the administrator's
// kind=="upstream_error" script bound to its channel and answers its verdict.
func UpstreamErrorHook(c *gin.Context, channelId int, status int, body []byte) (hookjs.UpstreamErrorResult, bool) {
	if c == nil {
		return hookjs.UpstreamErrorResult{}, false
	}
	if len(body) > upstreamErrorBodyLimit {
		body = body[:upstreamErrorBodyLimit]
	}
	input := hookjs.UpstreamErrorInput{
		Info: hookjs.HookInfo{
			Path:   c.Request.URL.Path,
			Method: c.Request.Method,
			Model:  requestModel(c),
			Group:  c.GetString(string(constant.ContextKeyUserGroup)),
		},
		ChannelId:  channelId,
		Upstream:   c.Request.URL.Path,
		StatusCode: status,
		Body:       string(body),
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), hookCallTimeout)
	defer cancel()
	result, called := hookjs.RunUpstreamError(ctx, channelId, input)
	if !called {
		return hookjs.UpstreamErrorResult{}, false
	}
	if result.Action == hookjs.UpstreamErrorFail && result.Message == "" {
		return hookjs.UpstreamErrorResult{Action: hookjs.UpstreamErrorFail, Message: fmt.Sprintf("upstream answered %d", status)}, true
	}
	return result, true
}
