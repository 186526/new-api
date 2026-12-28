package controller

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	appmodel "github.com/186526/new-api/model"
	"github.com/186526/new-api/relay"
	relaychannel "github.com/186526/new-api/relay/channel"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/upstreamobject"

	"github.com/gin-gonic/gin"
)

// ProxyFiles and ProxyBatches forward one management call to the channel that
// serves it and answer with the upstream body, with every object id rewritten
// to name the channel that made it (see service/upstreamobject). The gateway
// stores none of the objects. A write is remembered so the batch settlement can
// read the batch's own input file and its output later.
func ProxyFiles(c *gin.Context) {
	proxyToUpstream(c, "files")
}

func ProxyBatches(c *gin.Context) {
	proxyToUpstream(c, "batches")
}

// ProxyAssistants answers every Assistants call with 410: the API is retired
// upstream, and a 404 would read to an SDK as an unknown route it retries.
func ProxyAssistants(c *gin.Context) {
	c.JSON(http.StatusGone, gin.H{
		"error": gin.H{
			"message": "the Assistants API has been replaced by the Responses API; use /v1/responses",
			"type":    "new_api_error",
			"code":    "assistants_api_retired",
		},
	})
}

// RetrieveResponsesObject answers GET on one stored response. An id the
// gateway wrapped for a channel goes to that upstream; every other id is a
// task plugin response (router/task-plugin-protocol-router.go).
func RetrieveResponsesObject(c *gin.Context) {
	if _, _, resolved := upstreamobject.Resolve(c.Request.URL.Path); !resolved {
		RetrieveTaskPluginResponse(c)
		return
	}
	ProxyResponsesObject(c)
}

// ProxyResponsesObject answers GET and DELETE on one stored response. It is
// forwarded only for a channel that keeps response state; any other channel
// answers the object-not-found shape OpenAI answers for an unknown id.
func ProxyResponsesObject(c *gin.Context) {
	channelID, upstreamPath, resolved := upstreamobject.Resolve(c.Request.URL.Path)
	if !resolved {
		writeResponseObjectMissing(c)
		return
	}
	channel, err := appmodel.GetChannelById(channelID, true)
	if err != nil || channel == nil {
		writeResponseObjectMissing(c)
		return
	}
	if !servesStoredResponses(channel) {
		writeResponseObjectMissing(c)
		return
	}
	upstreamResp, apiErr := sendUpstreamProxy(c, channel, c.Request.Method, upstreamPath, nil, "application/json")
	if apiErr != nil {
		writeAPIError(c, apiErr)
		return
	}
	defer service.CloseResponseBodyGracefully(upstreamResp)
	if upstreamResp.StatusCode == http.StatusNotFound {
		writeResponseObjectMissing(c)
		return
	}
	copyUpstreamAnswer(c, upstreamResp, 0)
}

// servesStoredResponses reports whether the channel keeps Responses state a
// later GET or DELETE can read: only an OpenAI-family upstream does.
func servesStoredResponses(channel *appmodel.Channel) bool {
	return channel != nil && (channel.Type == constant.ChannelTypeOpenAI || channel.Type == constant.ChannelTypeAzure)
}

func writeResponseObjectMissing(c *gin.Context) {
	if c.Request.Method == http.MethodDelete {
		c.JSON(http.StatusOK, gin.H{"object": "response.deleted", "deleted": true})
		return
	}
	c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "response not found", "type": "invalid_request_error", "code": "response_not_found"}})
}

// proxyToUpstream resolves the channel, sends the call, and copies the answer,
// recording the write that batch settlement needs.
func proxyToUpstream(c *gin.Context, surface string) {
	channelID, upstreamPath, resolved := upstreamobject.Resolve(c.Request.URL.Path)
	if !resolved {
		channelID = common.GetContextKeyInt(c, constant.ContextKeyChannelId)
		upstreamPath = c.Request.URL.Path
	}
	if channelID == 0 {
		writeUpstreamProxyError(c, http.StatusServiceUnavailable, "channel_not_found", "no channel is selected for this call")
		return
	}
	channel, err := appmodel.GetChannelById(channelID, true)
	if err != nil || channel == nil {
		writeUpstreamProxyError(c, http.StatusNotFound, "channel_not_found", "the channel that made this object no longer exists")
		return
	}
	if channel.Type != constant.ChannelTypeOpenAI && channel.Type != constant.ChannelTypeAzure {
		writeUpstreamProxyError(c, http.StatusBadRequest, "unsupported_endpoint", fmt.Sprintf("channel type %d does not serve /v1/%s", channel.Type, surface))
		return
	}
	body, readErr := readProxyBody(c)
	if readErr != nil {
		writeUpstreamProxyError(c, http.StatusBadRequest, "invalid_request_body", readErr.Error())
		return
	}
	if c.Request.Method == http.MethodPost && (c.Request.URL.Path == "/v1/batches" || c.Request.URL.Path == "/v1/files") {
		submitBatchObject(c, batchSubmission{channel: channel, info: upstreamSubmissionInfo(c), body: body})
		return
	}
	upstreamResp, apiErr := sendUpstreamProxy(c, channel, c.Request.Method, upstreamPath, body, c.Request.Header.Get("Content-Type"))
	if apiErr != nil {
		writeAPIError(c, apiErr)
		return
	}
	defer service.CloseResponseBodyGracefully(upstreamResp)
	copyUpstreamAnswer(c, upstreamResp, channel.Id)
}

// batchCreated reports whether this call submitted a new batch, which is the
// only call the settlement tracks.
func (submission batchSubmission) batchCreated(c *gin.Context, answer []byte) bool {
	return c.Request.Method == http.MethodPost && c.Request.URL.Path == "/v1/batches" && len(answer) > 0
}

// answerBatchID reads the id of a submitted batch from the answer the gateway
// already rewrote with its channel prefix.
func answerBatchID(answer []byte) string {
	var batch struct {
		ID string `json:"id"`
	}
	if err := common.Unmarshal(answer, &batch); err != nil {
		return ""
	}
	return batch.ID
}

// upstreamSubmissionInfo is the billing identity of the caller, read from the
// authenticated request.
func upstreamSubmissionInfo(c *gin.Context) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		UserId:     common.GetContextKeyInt(c, constant.ContextKeyUserId),
		TokenId:    common.GetContextKeyInt(c, constant.ContextKeyTokenId),
		TokenKey:   c.GetString("token_key"),
		UserGroup:  common.GetContextKeyString(c, constant.ContextKeyUserGroup),
		UsingGroup: cmp.Or(common.GetContextKeyString(c, constant.ContextKeyAutoGroup), common.GetContextKeyString(c, constant.ContextKeyUsingGroup), common.GetContextKeyString(c, constant.ContextKeyUserGroup)),
	}
}

func sendUpstreamProxy(c *gin.Context, channel *appmodel.Channel, method, upstreamPath string, body []byte, contentType string) (*http.Response, *types.NewAPIError) {
	info := upstreamProxyInfo(c, channel, upstreamPath)
	adaptor := relay.GetAdaptor(info.ApiType)
	if adaptor == nil {
		return nil, types.NewErrorWithStatusCode(fmt.Errorf("channel type %d has no adaptor", channel.Type), types.ErrorCodeInvalidApiType, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	original := *c.Request
	forwarded := original.Clone(original.Context())
	forwarded.Method = method
	// The gateway path named the object; the channel reads its own management
	// path, which carries no gateway prefix.
	forwarded.URL.Path = upstreamPath
	forwarded.URL.RawPath = ""
	if contentType != "" {
		forwarded.Header.Set("Content-Type", contentType)
	}
	c.Request = forwarded
	defer func() { c.Request = &original }()
	adaptor.Init(info)
	target, err := adaptor.GetRequestURL(info)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeDoRequestFailed)
	}
	service.BindBatchTransport(c, info, target, body)
	resp, err := relaychannel.DoApiRequest(adaptor, c, info, bytes.NewReader(body))
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeDoRequestFailed)
	}
	return resp, nil
}

// upstreamProxyInfo names the channel a forwarded management call goes to and
// the shape of that call. The channel is the one the object id named, not the
// one the distributor selected for the caller's model, so the request takes
// that channel's key, base URL, API type and settings.
func upstreamProxyInfo(c *gin.Context, channel *appmodel.Channel, upstreamPath string) *relaycommon.RelayInfo {
	apiType, _ := common.ChannelType2APIType(channel.Type)
	if channel.Type == constant.ChannelTypeAzure {
		c.Set("api_version", channel.Other)
	}
	return &relaycommon.RelayInfo{
		StartTime:      time.Now(),
		IsStream:       false,
		RelayMode:      relayconstant.RelayModeChatCompletions,
		RequestURLPath: upstreamPath,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    channel.Type,
			ChannelId:      channel.Id,
			ChannelBaseUrl: channel.GetBaseURL(),
			ApiType:        apiType,
			ApiKey:         selectProxyChannelKey(channel),
			ChannelSetting: channel.GetSetting(),
		},
	}
}

// selectProxyChannelKey picks the key a forwarded call authenticates with. A
// single-key channel has one; a multi-key channel rotates, so the first key
// that is not disabled serves the management call.
func selectProxyChannelKey(channel *appmodel.Channel) string {
	if key, _, apiErr := channel.GetNextEnabledKey(); apiErr == nil && key != "" {
		return key
	}
	keys := channel.GetKeys()
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

func readProxyBody(c *gin.Context) ([]byte, error) {
	if c.Request.Body == nil {
		return nil, nil
	}
	return io.ReadAll(c.Request.Body)
}

func copyUpstreamAnswer(c *gin.Context, upstream *http.Response, channelID int) []byte {
	for name, values := range upstream.Header {
		switch strings.ToLower(name) {
		case "content-length", "transfer-encoding", "connection", "content-encoding":
			// The body is read and parsed to rewrite object ids, so a
			// compressed answer would be forwarded with an encoding header
			// that no longer matches the bytes. The plain body is sent as it is.
			continue
		}
		for _, value := range values {
			c.Writer.Header().Add(name, value)
		}
	}
	c.Status(upstream.StatusCode)
	if channelID == 0 || !isJSONAnswer(upstream.Header.Get("Content-Type")) || upstream.StatusCode < 200 || upstream.StatusCode >= 300 {
		_, _ = io.Copy(c.Writer, upstream.Body)
		return nil
	}
	body, err := io.ReadAll(upstream.Body)
	if err != nil {
		writeUpstreamProxyError(c, http.StatusBadGateway, "upstream_read_failed", "the upstream answer could not be read")
		return nil
	}
	answer := rewriteUpstreamAnswer(c.Request.URL.Path, body, channelID)
	_, _ = c.Writer.Write(answer)
	return answer
}

// rewriteUpstreamAnswer wraps the object ids a forwarded answer names. A
// response created by POST /v1/responses is rewritten under the response kind,
// because a Responses object names itself with the object member "response";
// every other surface uses the file and batch members it names.
func rewriteUpstreamAnswer(path string, body []byte, channelID int) []byte {
	if isResponsesCreate(path) {
		return upstreamobject.RewriteResponses(body, channelID)
	}
	return upstreamobject.Rewrite(body, channelID)
}

// isResponsesCreate reports whether the forwarded call creates a stored
// response. Only POST /v1/responses leaves an object the client later reads by
// the id it answered with.
func isResponsesCreate(path string) bool {
	return strings.TrimSuffix(path, "/") == "/v1/responses"
}

func isJSONAnswer(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "application/json")
}

func writeUpstreamProxyError(c *gin.Context, status int, code string, message string) {
	c.JSON(status, gin.H{"error": gin.H{"message": message, "type": "new_api_error", "code": code}})
}

func writeAPIError(c *gin.Context, apiErr *types.NewAPIError) {
	c.JSON(apiErr.StatusCode, gin.H{"error": apiErr.ToOpenAIError()})
}
