package geminicache

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
)

const maxBodyBytes = 1 << 20

type createRequest struct {
	Model             string                  `json:"model"`
	Contents          []dto.GeminiChatContent `json:"contents"`
	SystemInstruction *dto.GeminiChatContent  `json:"systemInstruction,omitempty"`
	TTL               string                  `json:"ttl"`
}

type cacheResponse struct {
	Name       string `json:"name"`
	ExpireTime string `json:"expireTime"`
}

type requestPayload interface {
	createRequest | map[string]string
}

type cacheDeleteResponse struct {
	Name string `json:"name"`
}

// Create creates one explicit cachedContents resource and returns its record.
func Create(ctx context.Context, config Config, request dto.GeminiChatRequest) (*Resource, error) {
	payload := createRequest{
		Model:             modelResourceName(config.Model),
		Contents:          request.Contents,
		SystemInstruction: request.SystemInstructions,
		TTL:               cacheTTLString(),
	}
	answer, err := doJSON(ctx, config, http.MethodPost, "/cachedContents", &payload)
	if err != nil {
		return nil, err
	}
	var response cacheResponse
	if err := json.Unmarshal(answer, &response); err != nil {
		return nil, fmt.Errorf("decode Gemini cache create response: %w", err)
	}
	if strings.TrimSpace(response.Name) == "" {
		return nil, errors.New("Gemini cache create response has no name")
	}
	now := time.Now().UTC()
	expireTime, err := parseExpireTime(response.ExpireTime, now)
	if err != nil {
		return nil, err
	}
	resource := &Resource{
		Name:       response.Name,
		Model:      config.Model,
		ExpireTime: expireTime,
		CreatedAt:  now,
		LastUsedAt: now,
		ChannelID:  config.ChannelID,
	}
	key := PrefixKeyWithInstruction(config.ChannelID, config.Model, request.SystemInstructions, request.Contents)
	if err := writeResource(ctx, key, *resource, recordTTL); err != nil {
		return nil, fmt.Errorf("store Gemini cache resource: %w", err)
	}
	return resource, nil
}

// Delete removes a resource. A resource already gone at the provider is success.
func Delete(ctx context.Context, config Config, name string) error {
	answer, err := doJSON[createRequest](ctx, config, http.MethodDelete, resourcePath(name), nil)
	if isNotFound(err) {
		return deleteStoredResource(ctx, name)
	}
	if err != nil {
		return err
	}
	var response cacheDeleteResponse
	if len(answer) > 0 && json.Unmarshal(answer, &response) == nil && strings.TrimSpace(response.Name) != "" {
		return deleteStoredResource(ctx, response.Name)
	}
	return deleteStoredResource(ctx, name)
}

// Renew sets the provider-side lifetime back to one hour.
func Renew(ctx context.Context, config Config, resource Resource) error {
	payload := map[string]string{"ttl": cacheTTLString()}
	_, err := doJSON(ctx, config, http.MethodPatch, resourcePath(resource.Name), &payload)
	return err
}

func deleteStoredResource(ctx context.Context, name string) error {
	if common.RDB == nil {
		return nil
	}
	keys, err := cacheRecordKeys(ctx)
	if err != nil {
		return err
	}
	for _, key := range keys {
		resource, readErr := readResource(ctx, key)
		if readErr == nil && resource.Name == name {
			if err := common.RDB.Del(ctx, key).Err(); err != nil {
				return err
			}
			return nil
		}
	}
	return nil
}

func doJSON[T requestPayload](ctx context.Context, config Config, method, path string, payload *T) ([]byte, error) {
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = defaultCacheTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := service.GetHttpClientWithProxySettings(config.Proxy, dto.ChannelSettings{Proxy: config.Proxy})
	if err != nil {
		return nil, fmt.Errorf("build Gemini cache HTTP client: %w", err)
	}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(*payload)
		if err != nil {
			return nil, fmt.Errorf("encode Gemini cache request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(callCtx, method, endpoint(config, path), body)
	if err != nil {
		return nil, fmt.Errorf("build Gemini cache request: %w", err)
	}
	request.Header.Set("x-goog-api-key", config.APIKey)
	request.Header.Set("User-Agent", "new-api/geminicache")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("call Gemini cache endpoint: %w", err)
	}
	defer response.Body.Close()
	answer, readErr := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes))
	if readErr != nil {
		return nil, fmt.Errorf("read Gemini cache response: %w", readErr)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, &httpStatusError{status: response.StatusCode, body: strings.TrimSpace(string(answer))}
	}
	return answer, nil
}

type httpStatusError struct {
	status int
	body   string
}

func (err *httpStatusError) Error() string {
	return fmt.Sprintf("Gemini cache endpoint returned status=%d body=%s", err.status, err.body)
}

func isNotFound(err error) bool {
	statusErr, ok := err.(*httpStatusError)
	return ok && statusErr.status == http.StatusNotFound
}

func resourcePath(name string) string {
	return "/" + strings.TrimPrefix(strings.TrimSpace(name), "/")
}

func endpoint(config Config, path string) string {
	return strings.TrimRight(config.BaseURL, "/") + "/" + strings.Trim(config.APIVersion, "/") + "/" + strings.TrimPrefix(path, "/")
}

func modelResourceName(modelName string) string {
	return "models/" + strings.TrimPrefix(strings.TrimSpace(modelName), "models/")
}

func parseExpireTime(value string, now time.Time) (time.Time, error) {
	if strings.TrimSpace(value) == "" {
		return now.Add(cacheTTL(Config{})), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse Gemini cache expireTime: %w", err)
	}
	return parsed.UTC(), nil
}
