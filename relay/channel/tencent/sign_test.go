package tencent

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tc3Signature recomputes the TC3 signature of the Tencent Cloud signing
// procedure, independently of getTencentSign, so a test can prove which bytes
// and which host a signature covers.
func tc3Signature(secretID, secretKey, action string, timestamp int64, host, path, contentType string, body []byte) string {
	hash := func(value string) string {
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:])
	}
	mac := func(key, message string) string {
		h := hmac.New(sha256.New, []byte(key))
		h.Write([]byte(message))
		return string(h.Sum(nil))
	}

	canonicalRequest := fmt.Sprintf("POST\n%s\n\ncontent-type:%s\nhost:%s\nx-tc-action:%s\n\ncontent-type;host;x-tc-action\n%s",
		path, contentType, host, strings.ToLower(action), hash(string(body)))
	date := time.Unix(timestamp, 0).UTC().Format("2006-01-02")
	scope := fmt.Sprintf("%s/%s/tc3_request", date, tencentService)
	stringToSign := fmt.Sprintf("TC3-HMAC-SHA256\n%d\n%s\n%s", timestamp, scope, hash(canonicalRequest))
	signingKey := mac(mac(mac("TC3"+secretKey, date), tencentService), "tc3_request")
	return fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=content-type;host;x-tc-action, Signature=%s",
		secretID, scope, hex.EncodeToString([]byte(mac(signingKey, stringToSign))))
}

// TestSignMatchesTheTencentDocumentedExample pins the whole signing procedure to
// a value computed outside this package from the TC3 specification. It fails if
// any input starts going through a different step of the procedure.
func TestSignMatchesTheTencentDocumentedExample(t *testing.T) {
	const (
		secretID  = "AKIDexampleSecretId"
		secretKey = "exampleSecretKey"
		body      = `{"Model":"hunyuan-pro","Stream":false}`
		timestamp = int64(1700000000)
		// Computed with python3 from the TC3 procedure, not from this package.
		want = "TC3-HMAC-SHA256 Credential=AKIDexampleSecretId/2023-11-14/hunyuan/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=639cda50f0e5fd688f73563495af7e5b66f805aa2ca28bc974fa81c678847a35"
	)
	adaptor := &Adaptor{SecretId: secretID, SecretKey: secretKey, Action: "ChatCompletions", Timestamp: timestamp}

	got := getTencentSign(sha256hex(body), adaptor, "https://example.com/proxy/", "application/json")

	assert.Equal(t, want, got)
	assert.Equal(t, want, tc3Signature(secretID, secretKey, "ChatCompletions", timestamp, "example.com", "/proxy/", "application/json", []byte(body)),
		"the independent helper must reproduce the same value")
}

// TestSignFollowsTheRequestURL signs the same body against two hosts. The
// signature used to name "hunyuan.tencentcloudapi.com" and POST / regardless of
// the channel base URL, so a proxy signed for the wrong target.
func TestSignFollowsTheRequestURL(t *testing.T) {
	const (
		secretID  = "AKIDexampleSecretId"
		secretKey = "exampleSecretKey"
		body      = `{"Model":"hunyuan-pro"}`
	)
	adaptor := &Adaptor{SecretId: secretID, SecretKey: secretKey, Action: "ChatCompletions", Timestamp: 1700000000}

	official := getTencentSign(sha256hex(body), adaptor, "https://hunyuan.tencentcloudapi.com/", "application/json")
	custom := getTencentSign(sha256hex(body), adaptor, "https://example.com/tencent/", "application/json")

	assert.Equal(t, tc3Signature(secretID, secretKey, "ChatCompletions", 1700000000, "hunyuan.tencentcloudapi.com", "/", "application/json", []byte(body)), official)
	assert.Equal(t, tc3Signature(secretID, secretKey, "ChatCompletions", 1700000000, "example.com", "/tencent/", "application/json", []byte(body)), custom)
	assert.NotEqual(t, official, custom, "a different upstream must not reuse the official host's signature")
}

// TestDoRequestSignsTheBytesItSends runs the conversion, the body rewrites that
// follow it and the request itself, then recomputes the signature from what the
// upstream received. The signature used to be computed in ConvertOpenAIRequest,
// so it covered the body before RemoveDisabledFields and the parameter override
// rewrote it, and the upstream rejected the request.
//
// The content type is not a constant either: SetupApiRequestHeader forwards the
// client's header and a header override can replace it, so the signature has to
// cover whatever value the request actually carries.
func TestDoRequestSignsTheBytesItSends(t *testing.T) {
	const (
		secretID  = "AKIDexampleSecretId"
		secretKey = "exampleSecretKey"
	)
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	type received struct {
		authorization string
		action        string
		timestamp     string
		contentType   string
		body          []byte
		host          string
		path          string
	}

	for _, tt := range []struct {
		name            string
		clientType      string
		headerOverride  map[string]any
		wantContentType string
	}{
		{name: "plain json", clientType: "application/json", wantContentType: "application/json"},
		{name: "client charset", clientType: "application/json; charset=utf-8", wantContentType: "application/json; charset=utf-8"},
		{
			name:            "channel override",
			clientType:      "application/json; charset=utf-8",
			headerOverride:  map[string]any{"content-type": "application/json; charset=gbk"},
			wantContentType: "application/json; charset=gbk",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			receivedCh := make(chan received, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				receivedCh <- received{
					authorization: r.Header.Get("Authorization"),
					action:        r.Header.Get("X-TC-Action"),
					timestamp:     r.Header.Get("X-TC-Timestamp"),
					contentType:   r.Header.Get("Content-Type"),
					body:          body,
					host:          r.Host,
					path:          r.URL.Path,
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"Response":{"Id":"chatcmpl-1","Choices":[]}}`)
			}))
			defer server.Close()

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Request.Header.Set("Content-Type", tt.clientType)
			common.SetContextKey(c, constant.ContextKeyChannelKey, fmt.Sprintf("1300000000|%s|%s", secretID, secretKey))

			// The override rewrites the body after ConvertOpenAIRequest returned,
			// which is the rewrite the old signature never saw.
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:     constant.ChannelTypeTencent,
				ApiKey:          fmt.Sprintf("1300000000|%s|%s", secretID, secretKey),
				ChannelBaseUrl:  server.URL,
				ParamOverride:   map[string]any{"temperature": 0.25},
				HeadersOverride: tt.headerOverride,
			}}

			adaptor := &Adaptor{}
			adaptor.Init(info)
			request := &dto.GeneralOpenAIRequest{Model: "hunyuan-pro", Messages: []dto.Message{{Role: "user", Content: "hi"}}}
			converted, err := adaptor.ConvertOpenAIRequest(c, info, request)
			require.NoError(t, err)

			jsonData, err := common.Marshal(converted)
			require.NoError(t, err)
			jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, false, dto.TargetRequestFields{})
			require.NoError(t, err)
			jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
			require.NoError(t, err)
			require.Contains(t, string(jsonData), `"temperature":0.25`, "the override must change the body the request carries")

			body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
			require.NoError(t, err)
			defer closer.Close()

			response, err := adaptor.DoRequest(c, info, body)
			require.NoError(t, err)
			httpResponse, ok := response.(*http.Response)
			require.True(t, ok, "DoRequest must hand back the upstream response")
			defer httpResponse.Body.Close()

			got := <-receivedCh
			require.Contains(t, string(got.body), `"temperature":0.25`)
			require.Equal(t, tt.wantContentType, got.contentType, "the request must carry the value this case names")
			signedAt, err := strconv.ParseInt(got.timestamp, 10, 64)
			require.NoError(t, err, "X-TC-Timestamp must carry the timestamp the signature was built from")
			want := tc3Signature(secretID, secretKey, got.action, signedAt, got.host, got.path, got.contentType, got.body)
			assert.Equal(t, want, got.authorization, "the signature must cover the bytes and headers the upstream received")
		})
	}
}

// TestUnreadableKeyLeavesTheAdaptorUntouched asks for a conversion with keys
// that do not parse. The converter used to assign AppID before checking the
// error, so a rejected key left the adaptor holding the app id it had parsed
// out of it. A digit string past the int64 range is the case that shows the
// partial value: ParseInt answers both a clamped number and an error.
func TestUnreadableKeyLeavesTheAdaptorUntouched(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name   string
		apiKey string
	}{
		{name: "not three segments", apiKey: "1300000000|only-two-parts"},
		{name: "app id past the int64 range", apiKey: "9223372036854775808|AKIDexampleSecretId|exampleSecretKey"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			common.SetContextKey(c, constant.ContextKeyChannelKey, tt.apiKey)

			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:    constant.ChannelTypeTencent,
				ChannelBaseUrl: constant.ChannelBaseURLs[constant.ChannelTypeTencent],
			}}

			adaptor := &Adaptor{}
			adaptor.Init(info)
			converted, err := adaptor.ConvertOpenAIRequest(c, info, &dto.GeneralOpenAIRequest{Model: "hunyuan-pro"})

			require.Error(t, err)
			assert.Nil(t, converted)
			assert.Zero(t, adaptor.AppID, "a rejected key must not be stored")
			assert.Empty(t, adaptor.SecretId)
			assert.Empty(t, adaptor.SecretKey)
		})
	}
}
