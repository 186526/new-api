package hookjs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

func decodeRequestResult(encoded []byte) (RequestHookResult, error) {
	result, err := decodeScriptResult(encoded)
	if err != nil {
		return RequestHookResult{}, err
	}
	if result.Action == "rewrite" && len(result.Body) == 0 && result.Model == "" && len(result.Headers) == 0 {
		return RequestHookResult{}, fmt.Errorf("%w: request rewrite has no changes", ErrInvalidResult)
	}
	return RequestHookResult{
		Action:          RequestAction(result.Action),
		Body:            result.Body,
		Model:           result.Model,
		Headers:         result.Headers,
		Status:          result.Status,
		Message:         result.Message,
		PreferModel:     strings.TrimSpace(result.PreferModel),
		PreferGroup:     strings.TrimSpace(result.PreferGroup),
		ChannelTags:     normalizeRoutingTags(result.ChannelTags),
		ExcludeChannels: normalizeExcludeChannels(result.ExcludeChannels),
		Policy:          normalizePolicyOverride(result.Policy),
	}, nil
}

func decodeResponseResult(encoded []byte) (ResponseHookResult, error) {
	result, err := decodeScriptResult(encoded)
	if err != nil {
		return ResponseHookResult{}, err
	}
	switch result.Action {
	case "reject":
		if result.Status < 400 || result.Status > 499 {
			return ResponseHookResult{}, fmt.Errorf("%w: a response rejection answers 4xx, got %d", ErrInvalidResult, result.Status)
		}
	case "respond", "annotate":
		return ResponseHookResult{}, fmt.Errorf("%w: a response hook cannot answer %q", ErrInvalidResult, result.Action)
	default:
		if result.Action == "rewrite" && len(result.Body) == 0 && result.Model == "" && len(result.Headers) == 0 {
			return ResponseHookResult{}, fmt.Errorf("%w: response rewrite has no changes", ErrInvalidResult)
		}
	}
	return ResponseHookResult{
		Action:  ResponseAction(result.Action),
		Body:    result.Body,
		Model:   result.Model,
		Headers: result.Headers,
		Status:  result.Status,
		Message: result.Message,
	}, nil
}

// decodeRedactResult reads a redaction answer. The script may only report
// spans: a rewrite, rejection, header or status is refused, so nothing a script
// returns can change the text, the request body or the request headers.
func decodeRedactResult(encoded []byte) ([]RedactMatch, error) {
	trimmed := bytes.TrimSpace(repairWTF8Surrogates(encoded))
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty output", ErrInvalidResult)
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: output is not JSON", ErrInvalidResult)
	}
	var result ScriptResult
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return nil, fmt.Errorf("%w: multiple JSON values", ErrInvalidResult)
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	if result.Action != "" || carriesBody(result.Body) || result.Model != "" || len(result.Headers) > 0 || result.Status != 0 || result.Message != "" || result.Note != "" || len(result.Tags) > 0 || result.PreferModel != "" || result.PreferGroup != "" || len(result.ChannelTags) > 0 || len(result.ExcludeChannels) > 0 || result.Policy != nil {
		return nil, fmt.Errorf("%w: a redaction script may only answer matches", ErrInvalidResult)
	}
	return result.Matches, nil
}

// decodeUpstreamRequestResult reads an upstream_request answer. Only the body
// and appended X-* headers are ever applied, so any other member is refused
// rather than half honoured.
func decodeUpstreamRequestResult(encoded []byte) (UpstreamRequestResult, error) {
	result, err := decodeScriptResult(encoded)
	if err != nil {
		return UpstreamRequestResult{}, err
	}
	switch result.Action {
	case "pass":
		return UpstreamRequestResult{Action: RequestActionPass}, nil
	case "rewrite":
	default:
		return UpstreamRequestResult{}, fmt.Errorf("%w: an upstream request hook may only pass or rewrite, got %q", ErrInvalidResult, result.Action)
	}
	if result.Model != "" || result.Status != 0 || result.Message != "" || result.Note != "" || len(result.Tags) > 0 || result.PreferModel != "" || result.PreferGroup != "" || len(result.ChannelTags) > 0 || len(result.ExcludeChannels) > 0 || result.Policy != nil {
		return UpstreamRequestResult{}, fmt.Errorf("%w: an upstream request hook may change only body, X-* headers and target", ErrInvalidResult)
	}
	target, err := upstreamTarget(result.TargetMap)
	if err != nil {
		return UpstreamRequestResult{}, err
	}
	if !carriesBody(result.Body) && len(result.Headers) == 0 && len(target) == 0 {
		return UpstreamRequestResult{}, fmt.Errorf("%w: upstream request rewrite has no changes", ErrInvalidResult)
	}
	headers := make(map[string][]string, len(result.Headers))
	for name, values := range result.Headers {
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "x-") || isCredentialHeader(name) {
			return UpstreamRequestResult{}, fmt.Errorf("%w: upstream request header %q is not an X-* header", ErrInvalidResult, name)
		}
		headers[name] = values
	}
	body := result.Body
	if carriesBody(body) && len(body) > SyntheticBodyLimit {
		return UpstreamRequestResult{}, fmt.Errorf("%w: upstream request body exceeds 1 MiB", ErrInvalidResult)
	}
	return UpstreamRequestResult{Action: RequestActionRewrite, Body: body, Headers: headers, TargetMap: target}, nil
}

// upstreamTarget keeps the address members a script may change. The scheme,
// host and method are the Go layer's, because the request already carries the
// channel's credentials and must reach the host that issued them.
func upstreamTarget(target map[string]string) (map[string]string, error) {
	if len(target) == 0 {
		return nil, nil
	}
	kept := make(map[string]string, len(target))
	for key, value := range target {
		switch key {
		case "path", "query":
			kept[key] = value
		default:
			return nil, fmt.Errorf("%w: an upstream request target may change only path and query, got %q", ErrInvalidResult, key)
		}
	}
	return kept, nil
}

// credentialHeaderPrefixes names the headers the Go layer keeps and a script
// never changes: sending them from a script would let a channel binding
// impersonate the gateway's own credentials.
var credentialHeaderPrefixes = []string{"authorization", "x-api-key", "api-key", "proxy-authorization", "x-forwarded-", "x-real-ip", "host", "cookie"}

func isCredentialHeader(name string) bool {
	lowered := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range credentialHeaderPrefixes {
		if strings.HasPrefix(lowered, prefix) {
			return true
		}
	}
	return false
}

// IsCredentialHeader reports whether the Go layer owns a header, so the
// upstream_request input omits its value.
func IsCredentialHeader(name string) bool {
	return isCredentialHeader(name)
}

// decodeUpstreamErrorResult reads an upstream_error answer.
func decodeUpstreamErrorResult(encoded []byte) (UpstreamErrorResult, error) {
	var result struct {
		Action  string `json:"action,omitempty"`
		Message string `json:"message,omitempty"`
	}
	trimmed := bytes.TrimSpace(repairWTF8Surrogates(encoded))
	if len(trimmed) == 0 {
		return UpstreamErrorResult{}, fmt.Errorf("%w: empty output", ErrInvalidResult)
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return UpstreamErrorResult{}, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	switch result.Action {
	case "", "pass":
		return UpstreamErrorResult{Action: UpstreamErrorPass}, nil
	case "retry":
		return UpstreamErrorResult{Action: UpstreamErrorRetry}, nil
	case "fail":
		message := strings.TrimSpace(result.Message)
		if message == "" || len([]rune(message)) > 512 {
			return UpstreamErrorResult{}, fmt.Errorf("%w: an upstream error fail needs a message of at most 512 characters", ErrInvalidResult)
		}
		return UpstreamErrorResult{Action: UpstreamErrorFail, Message: message}, nil
	default:
		return UpstreamErrorResult{}, fmt.Errorf("%w: unknown upstream error action %q", ErrInvalidResult, result.Action)
	}
}

func carriesBody(body json.RawMessage) bool {
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && string(trimmed) != "null"
}

func decodeScriptResult(encoded []byte) (ScriptResult, error) {
	// The output is JSON regardless of how its text is encoded, and the decoder
	// reads member values as characters. A build without TextDecoder emits the
	// halves of a surrogate pair as WTF-8, so decoding before the parser keeps
	// an emoji and a plain Arabic letter apart.
	trimmed := bytes.TrimSpace(repairWTF8Surrogates(encoded))
	if len(trimmed) == 0 {
		return ScriptResult{}, fmt.Errorf("%w: empty output", ErrInvalidResult)
	}
	if !json.Valid(trimmed) {
		return ScriptResult{}, fmt.Errorf("%w: output is not JSON", ErrInvalidResult)
	}
	var result ScriptResult
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return ScriptResult{}, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return ScriptResult{}, fmt.Errorf("%w: multiple JSON values", ErrInvalidResult)
	} else if !errors.Is(err, io.EOF) {
		return ScriptResult{}, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	if result.Action == "" {
		result.Action = "pass"
	}
	switch result.Action {
	case "pass", "rewrite", "reject", "respond", "annotate":
	default:
		return ScriptResult{}, fmt.Errorf("%w: unknown action %q", ErrInvalidResult, result.Action)
	}
	if result.Action == "respond" && !carriesBody(result.Body) {
		return ScriptResult{}, fmt.Errorf("%w: respond carries no body", ErrInvalidResult)
	}
	if result.Action == "respond" && result.Status != 0 && result.Status != 200 {
		return ScriptResult{}, fmt.Errorf("%w: respond answers only 200, got %d", ErrInvalidResult, result.Status)
	}
	if result.Action == "reject" && (result.Status < 0 || result.Status > 599) {
		return ScriptResult{}, fmt.Errorf("%w: invalid rejection status %d", ErrInvalidResult, result.Status)
	}
	if err := validateJSONValue(result.Body); err != nil {
		return ScriptResult{}, fmt.Errorf("%w: result body: %v", ErrInvalidResult, err)
	}
	return result, nil
}

// decodeObserveResult reads an observation's answer. Only pass and annotate are
// accepted: the bytes have already reached the client, so a rewrite or a
// rejection cannot be honoured and is refused rather than silently ignored.
func decodeObserveResult(encoded []byte) (ObserveResult, error) {
	result, err := decodeScriptResult(encoded)
	if err != nil {
		return ObserveResult{}, err
	}
	switch result.Action {
	case "pass":
		return ObserveResult{Action: ResponseActionPass}, nil
	case "annotate":
		carriesBody := len(result.Body) > 0 && string(bytes.TrimSpace(result.Body)) != "null"
		if carriesBody || result.Model != "" || len(result.Headers) > 0 || result.Status != 0 {
			return ObserveResult{}, fmt.Errorf("%w: annotate carries no rewrite", ErrInvalidResult)
		}
		return ObserveResult{
			Action: ResponseActionAnnotate,
			Note:   strings.TrimSpace(result.Note),
			Tags:   decodeObserveTags(result.Tags),
		}, nil
	default:
		return ObserveResult{}, fmt.Errorf("%w: an observation may only pass or annotate, got %q", ErrInvalidResult, result.Action)
	}
}

// observe tag bounds. decodeObserveTags clamps instead of failing because an
// observation runs after the answer was delivered: a malformed tag may only
// be dropped, never turned into an error that loses the whole annotation.
const (
	observeTagLimit      = 16
	observeTagKeyLimit   = 64
	observeTagValueLimit = 256
)

var observeTagKeyPattern = regexp.MustCompile(`^[a-z0-9_.-]+$`)

func decodeObserveTags(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	tags := make(map[string]string, min(len(keys), observeTagLimit))
	for _, raw := range keys {
		if len(tags) == observeTagLimit {
			break
		}
		key := strings.TrimSpace(raw)
		if !validObserveTagKey(key) {
			continue
		}
		value := []rune(strings.TrimSpace(values[raw]))
		if len(value) == 0 {
			continue
		}
		tags[key] = clampTagValue(value, observeTagValueLimit)
	}
	if len(tags) == 0 {
		return nil
	}
	return tags
}

// clampTagValue keeps at most limit UTF-8 bytes of value without splitting a
// rune.
func clampTagValue(value []rune, limit int) string {
	size := 0
	for index, char := range value {
		size += utf8.RuneLen(char)
		if size > limit {
			return string(value[:index])
		}
	}
	return string(value)
}

func validObserveTagKey(key string) bool {
	if len(key) == 0 || len(key) > observeTagKeyLimit {
		return false
	}
	return observeTagKeyPattern.MatchString(key)
}
