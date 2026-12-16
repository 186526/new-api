package jsplugin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
)

func (a *TaskAdaptor) FetchBatchTasks(baseURL, key string, tasks []*model.Task, proxy string) (*http.Response, error) {
	taskContexts := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		taskCtx, err := a.queryContext(task, key, baseURL, proxy)
		if err != nil {
			return nil, err
		}
		taskContexts = append(taskContexts, taskCtx)
	}
	ctx, err := a.batchQueryContext(key, baseURL, proxy, taskContexts)
	if err != nil {
		return nil, err
	}
	descriptor, err := a.requestDescriptor(pluginruntime.WithFetcher(context.Background(), a.hookFetcher(baseURL, proxy)), "buildBatchQueryRequest", ctx, taskContexts)
	if err != nil {
		return nil, err
	}
	return a.doFetchDescriptor(baseURL, key, proxy, descriptor)
}

func (a *TaskAdaptor) FetchTask(baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	if task != nil && task.PrivateData.Key != "" {
		key = task.PrivateData.Key
	}
	ctx, err := a.queryContext(task, key, baseURL, proxy)
	if err != nil {
		return nil, err
	}
	descriptor, err := a.requestDescriptor(pluginruntime.WithFetcher(context.Background(), a.hookFetcher(baseURL, proxy)), "buildQueryRequest", ctx)
	if err != nil {
		return nil, err
	}
	return a.doFetchDescriptor(baseURL, key, proxy, descriptor)
}

// hookFetcher sends a driver hook's utils.fetch requests to the hosts its
// request descriptors may use, through the channel's proxy like poll requests.
func (a *TaskAdaptor) hookFetcher(baseURL, proxy string) pluginruntime.Fetcher {
	return func(ctx context.Context, request pluginruntime.FetchRequest) (pluginruntime.FetchResponse, error) {
		if err := pluginruntime.ValidateRequestURL(request.URL, baseURL, a.plugin.Meta.AllowedHosts); err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		client, err := service.GetHttpClientWithProxySettings(proxy, a.channelSetting())
		if err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		// A redirect reaches the plugin as it is; fetching its location is a
		// new request, checked and counted again.
		noRedirects := *client
		noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		req, err := http.NewRequestWithContext(ctx, request.Method, request.URL, nil)
		if err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		for name, value := range request.Headers {
			req.Header.Set(name, value)
		}
		started := time.Now()
		resp, err := noRedirects.Do(req)
		if err != nil {
			logger.LogDebug(ctx, "task_plugin subsystem=fetch event=failed plugin=%q hook=%q method=%q host=%q reason=transport_error elapsed_ms=%d",
				a.plugin.Meta.Key, request.Hook, request.Method, req.URL.Host, time.Since(started).Milliseconds())
			return pluginruntime.FetchResponse{}, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, pluginruntime.MaxFetchBodyBytes+1))
		if err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		headers := make(map[string]string, len(resp.Header))
		for name, values := range resp.Header {
			if len(values) > 0 {
				headers[name] = values[0]
			}
		}
		logger.LogDebug(ctx, "task_plugin subsystem=fetch event=done plugin=%q hook=%q method=%q host=%q status=%d bytes=%d elapsed_ms=%d",
			a.plugin.Meta.Key, request.Hook, request.Method, req.URL.Host, resp.StatusCode, len(body), time.Since(started).Milliseconds())
		return pluginruntime.FetchResponse{Status: resp.StatusCode, Headers: headers, Body: body}, nil
	}
}

func (a *TaskAdaptor) doFetchDescriptor(baseURL, key, proxy string, descriptor requestDescriptor) (*http.Response, error) {
	if err := pluginruntime.ValidateRequestURL(descriptor.URL, baseURL, a.plugin.Meta.AllowedHosts); err != nil {
		return nil, err
	}
	var requestBody io.Reader
	if descriptor.Body != nil {
		if bodyText, ok := descriptor.Body.(string); ok {
			requestBody = strings.NewReader(bodyText)
		} else if descriptor.BodyText != nil {
			requestBody = bytes.NewReader(descriptor.BodyText)
		} else {
			encoded, marshalErr := common.Marshal(descriptor.Body)
			if marshalErr != nil {
				return nil, marshalErr
			}
			requestBody = bytes.NewReader(encoded)
		}
	}
	method := strings.ToUpper(strings.TrimSpace(descriptor.Method))
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequest(method, descriptor.URL, requestBody)
	if err != nil {
		return nil, err
	}
	for name, value := range descriptor.Headers {
		req.Header.Set(name, value)
	}
	if err := channel.ApplyHeaderOverride(a.headerOverrideInfo(key), nil, req); err != nil {
		return nil, err
	}
	client, err := service.GetHttpClientWithProxySettings(proxy, a.channelSetting())
	if err != nil {
		return nil, err
	}
	// Clients are cached across channels. Keep the redirect policy and its
	// credential state local to this query, while reusing the transport.
	queryClient := *client
	credentialsStripped := false
	var redirectPolicyErr error
	queryClient.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(next.URL.Scheme, "https") {
			redirectPolicyErr = fmt.Errorf("task query redirect cannot downgrade HTTPS")
			return redirectPolicyErr
		}
		// Redirects use the same credential recipients as direct plugin
		// requests: the channel base host and the plugin's allowedHosts.
		if pluginruntime.ValidateRequestURL(next.URL.String(), baseURL, a.plugin.Meta.AllowedHosts) != nil {
			credentialsStripped = true
		}
		if credentialsStripped {
			// A 307/308 can replay credentials or private task data in the
			// body even after the credential headers have been removed.
			if next.Body != nil && next.Body != http.NoBody {
				redirectPolicyErr = fmt.Errorf("task query redirect cannot replay a body to an origin without credential authorization")
				return redirectPolicyErr
			}
			// Plugin and channel headers can use arbitrary credential names.
			// Keep only representation preferences, and do this on every
			// later hop: net/http copies headers from the initial request.
			for name := range next.Header {
				switch http.CanonicalHeaderKey(name) {
				case "Accept", "Accept-Language":
				default:
					delete(next.Header, name)
				}
			}
			next.Host = ""
			next.URL.User = nil
		} else {
			// net/http may have already removed standard credentials for a
			// different domain. Restore them only along an authorized chain;
			// crossing an untrusted origin can never restore credentials later.
			for _, name := range []string{"Authorization", "Www-Authenticate", "Cookie", "Cookie2", "Proxy-Authorization", "Proxy-Authenticate"} {
				if values, ok := req.Header[name]; ok {
					next.Header[name] = slices.Clone(values)
				}
			}
		}
		if client.CheckRedirect != nil {
			if err := client.CheckRedirect(next, via); err != nil {
				if err == http.ErrUseLastResponse {
					return err
				}
				// The shared SSRF policy includes the target URL in errors.
				// Keep its diagnostic reason without exposing signed URLs.
				redirectPolicyErr = errors.New(strings.ReplaceAll(err.Error(), next.URL.String(), next.URL.Scheme+"://"+next.URL.Host))
				return redirectPolicyErr
			}
			return nil
		}
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		return service.ValidateSSRFProtectedFetchURL(next.URL.String())
	}
	started := time.Now()
	resp, err := queryClient.Do(req)
	if err != nil {
		logger.LogDebug(
			context.Background(),
			"task_plugin subsystem=adaptor event=query_request_failed plugin=%q method=%q reason=transport_error elapsed_ms=%d",
			a.plugin.Meta.Key,
			method,
			time.Since(started).Milliseconds(),
		)
		if redirectPolicyErr != nil {
			// net/http wraps redirect errors with the Location URL, which
			// may contain credentials. Polling logs only the policy reason.
			return nil, redirectPolicyErr
		}
		return nil, err
	}
	logger.LogDebug(
		context.Background(),
		"task_plugin subsystem=adaptor event=query_response_received plugin=%q method=%q status=%d elapsed_ms=%d",
		a.plugin.Meta.Key,
		method,
		resp.StatusCode,
		time.Since(started).Milliseconds(),
	)
	return resp, nil
}

func (a *TaskAdaptor) ParseBatchResult(tasks []*model.Task, resp *http.Response, body []byte) (map[string]*service.BatchTaskResult, error) {
	started := time.Now()
	input := any(string(body))
	var decoded any
	if common.Unmarshal(body, &decoded) == nil {
		input = decoded
	}
	key, baseURL, proxy := a.queryCredentials()
	taskContexts := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		taskCtx, err := a.queryContext(task, key, baseURL, proxy)
		if err != nil {
			return nil, err
		}
		taskContexts = append(taskContexts, taskCtx)
	}
	ctx, err := a.batchQueryContext(key, baseURL, proxy, taskContexts)
	if err != nil {
		return nil, err
	}
	var parsed []struct {
		TaskID     string `json:"taskId"`
		Action     string `json:"action"`
		Status     string `json:"status"`
		Progress   string `json:"progress"`
		Reason     string `json:"reason"`
		URL        string `json:"url"`
		SubmitTime int64  `json:"submitTime"`
		StartTime  int64  `json:"startTime"`
		FinishTime int64  `json:"finishTime"`
		Data       any    `json:"data"`
		State      any    `json:"state"`
	}
	if err = a.plugin.Engine.CallInto(pluginruntime.WithFetcher(context.Background(), a.hookFetcher(baseURL, proxy)), &parsed, "parseBatchResult", ctx, input, hookHTTPResponse(resp)); err != nil {
		reason := "hook_failed"
		var invalid *pluginruntime.ResultError
		if errors.As(err, &invalid) {
			reason = "invalid_result"
		}
		logger.LogDebug(context.Background(), "task_plugin subsystem=adaptor event=parse_batch_failed plugin=%q reason=%s body_bytes=%d elapsed_ms=%d", a.plugin.Meta.Key, reason, len(body), time.Since(started).Milliseconds())
		return nil, err
	}
	results := make(map[string]*service.BatchTaskResult, len(parsed))
	hasCompletionUsage := a.hasHook(context.Background(), "extractUsageOnComplete")
	for _, item := range parsed {
		if strings.TrimSpace(item.TaskID) == "" {
			continue
		}
		info := relaycommon.TaskInfo{TaskID: item.TaskID, Status: item.Status, Progress: item.Progress, Reason: item.Reason, Url: item.URL}
		if item.State != nil {
			pluginState, marshalErr := common.Marshal(item.State)
			if marshalErr != nil || len(pluginState) > maxTaskPluginPersistedJSONBytes {
				logger.LogWarn(context.Background(), common.LogText("task plugin %s rejected invalid or oversized poll state", a.plugin.Meta.Key))
			} else {
				info.PluginState = pluginState
			}
		}
		if hasCompletionUsage {
			usageBody := item.Data
			if usageBody == nil {
				usageBody = jsonValue(item)
			}
			itemCtx := ctx
			for _, taskCtx := range taskContexts {
				if fmt.Sprint(taskCtx["taskId"]) == item.TaskID {
					itemCtx = taskCtx
					break
				}
			}
			facts, hookErr := a.plugin.Engine.Call(context.Background(), "extractUsageOnComplete", itemCtx, jsonValue(&info), usageBody)
			if hookErr == nil {
				upstreamModel, _ := itemCtx["upstreamModel"].(string)
				originModel, _ := itemCtx["model"].(string)
				a.applyCompletionUsageFacts(&info, facts, upstreamModel, originModel)
			}
		}
		results[item.TaskID] = &service.BatchTaskResult{TaskInfo: info, Action: item.Action, SubmitTime: item.SubmitTime, StartTime: item.StartTime, FinishTime: item.FinishTime, Data: item.Data}
	}
	logger.LogDebug(
		context.Background(),
		"task_plugin subsystem=adaptor event=parse_batch_complete plugin=%q body_bytes=%d results=%d completion_usage_hook=%t elapsed_ms=%d",
		a.plugin.Meta.Key,
		len(body),
		len(results),
		hasCompletionUsage,
		time.Since(started).Milliseconds(),
	)
	return results, nil
}

func (a *TaskAdaptor) ParseTaskResult(task *model.Task, resp *http.Response, body []byte) (*relaycommon.TaskInfo, error) {
	started := time.Now()
	input := any(string(body))
	var decoded any
	if common.Unmarshal(body, &decoded) == nil {
		input = decoded
	}
	key, baseURL, proxy := a.queryCredentials()
	if task != nil && task.PrivateData.Key != "" {
		key = task.PrivateData.Key
	}
	ctx, err := a.queryContext(task, key, baseURL, proxy)
	if err != nil {
		return nil, err
	}
	value, err := a.plugin.Engine.Call(pluginruntime.WithFetcher(context.Background(), a.hookFetcher(baseURL, proxy)), "parseTaskResult", ctx, input, hookHTTPResponse(resp))
	if err != nil {
		logger.LogDebug(context.Background(), "task_plugin subsystem=adaptor event=parse_task_failed plugin=%q reason=hook_failed body_bytes=%d elapsed_ms=%d", a.plugin.Meta.Key, len(body), time.Since(started).Milliseconds())
		return nil, err
	}
	var parsed taskResult
	if err = convert(value, &parsed); err != nil {
		logger.LogDebug(context.Background(), "task_plugin subsystem=adaptor event=parse_task_failed plugin=%q reason=invalid_result body_bytes=%d elapsed_ms=%d", a.plugin.Meta.Key, len(body), time.Since(started).Milliseconds())
		return nil, err
	}
	result := &relaycommon.TaskInfo{
		Code:             parsed.Code,
		TaskID:           parsed.TaskID,
		Status:           parsed.Status,
		Progress:         parsed.Progress,
		Reason:           parsed.Reason,
		Url:              parsed.URL,
		RemoteUrl:        parsed.RemoteURL,
		CompletionTokens: positiveInt(parsed.CompletionTokens),
		TotalTokens:      positiveInt(parsed.TotalTokens),
	}
	if pluginState, present := encodeReturnedPluginState(value); present {
		if len(pluginState) > maxTaskPluginPersistedJSONBytes {
			logger.LogWarn(context.Background(), common.LogText("task plugin %s rejected oversized poll state (%d bytes)", a.plugin.Meta.Key, len(pluginState)))
		} else {
			result.PluginState = pluginState
		}
	}
	// The raw polling response only exists at this boundary. Capture upstream
	// units here so the host settlement path can consume them from TaskInfo.
	if a.hasHook(context.Background(), "extractUsageOnComplete") {
		facts, hookErr := a.plugin.Engine.Call(context.Background(), "extractUsageOnComplete", ctx, jsonValue(result), input)
		if hookErr == nil {
			upstreamModel, _ := ctx["upstreamModel"].(string)
			originModel, _ := ctx["model"].(string)
			a.applyCompletionUsageFacts(result, facts, upstreamModel, originModel)
		}
	}
	taskStatus := model.TaskStatus(result.Status)
	logger.LogDebug(
		context.Background(),
		"task_plugin subsystem=adaptor event=parse_task_complete plugin=%q terminal=%t body_bytes=%d elapsed_ms=%d",
		a.plugin.Meta.Key,
		taskStatus == model.TaskStatusSuccess || taskStatus == model.TaskStatusFailure,
		len(body),
		time.Since(started).Milliseconds(),
	)
	return result, nil
}
