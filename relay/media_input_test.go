package relay

import (
	"bytes"
	stdbase64 "encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func captureGeminiRequest(t *testing.T, endpoint, input string, channelPass bool) ([]byte, *types.NewAPIError) {
	t.Helper()
	received := make(chan []byte, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if assert.NoError(t, err) {
			received <- data
		}
		// Stop after observing the outbound body, before settlement.
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":{"message":"fixture upstream failure"}}`)
	}))
	t.Cleanup(upstream.Close)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/"+endpoint, strings.NewReader(input))
	c.Request.Header.Set("Content-Type", "application/json")
	model, _, _ := strings.Cut(endpoint, ":")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: channelPass})
	req, err := helper.GetAndValidateRequest(c, types.RelayFormatGemini)
	require.NoError(t, err)
	req.SetModelName(model)
	info := &relaycommon.RelayInfo{
		Request: req, OriginModelName: model, RelayFormat: types.RelayFormatGemini,
		RelayMode: relayconstant.RelayModeGemini, RequestURLPath: c.Request.URL.Path,
	}
	before, err := common.Marshal(req)
	require.NoError(t, err)
	var apiErr *types.NewAPIError
	if _, ok := req.(*dto.GeminiChatRequest); ok {
		apiErr = GeminiHelper(c, info)
	} else {
		apiErr = GeminiEmbeddingHandler(c, info)
	}
	require.NotNil(t, apiErr)
	after, err := common.Marshal(req)
	require.NoError(t, err)
	assert.JSONEq(t, string(before), string(after), "retries must see the original input")
	select {
	case data := <-received:
		require.Equal(t, http.StatusBadGateway, apiErr.StatusCode, apiErr.Error())
		return data, apiErr
	default:
		return nil, apiErr
	}
}

func TestGeminiInlineDataForwarding(t *testing.T) {
	service.InitHttpClient()
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	settings.PassThroughRequestEnabled = false
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })

	const generate = "gemini-2.5-flash:generateContent"
	// A 70x70 WebP whose standard encoding needs both + and / and padding.
	const webp = "UklGRj4AAABXRUJQVlA4TDEAAAAvRUARAP8nEEjx+8M3ARMw/xmfPgEQKW5/9SP6nz4QCZDY/H/TLSYKETEB6cf5P7gBAA=="
	imageBytes, err := stdbase64.StdEncoding.DecodeString(webp)
	require.NoError(t, err)
	urlSafe := stdbase64.RawURLEncoding.EncodeToString(imageBytes)
	body := `{"contents":[
		{"role":"user","parts":[{"text":"-_8"},{"inlineData":{"mimeType":"image/webp","data":"` + urlSafe + `"}}]},
		{"role":"model","parts":[{"inline_data":{"mime_type":"audio/wav","data":"-_8="},"thoughtSignature":"-_8"}]},
		{"role":"user","parts":[
			{"inlineData":{"mimeType":"application/pdf","data":"+/8"}},
			{"inlineData":{"mimeType":"image/webp","data":"` + webp + `"}},
			{"fileData":{"fileUri":"gs://bucket/-_8"}},
			{"functionResponse":{"name":"capture","response":{"data":"-_8"},"parts":[
				{"inlineData":{"mimeType":"image/webp","displayName":"capture","data":"` + urlSafe + `"}}
			]}}
		]}
	]}`
	t.Run("normalize each inline part", func(t *testing.T) {
		got, _ := captureGeminiRequest(t, generate, body, false)
		contents := gjson.GetBytes(got, "contents")
		assert.Equal(t, "-_8", contents.Get("0.parts.0.text").Str)
		assert.Equal(t, webp, contents.Get("0.parts.1.inlineData.data").Str)
		assert.Equal(t, "+/8=", contents.Get("1.parts.0.inlineData.data").Str)
		assert.Equal(t, "-_8", contents.Get("1.parts.0.thoughtSignature").Str)
		assert.Equal(t, "+/8=", contents.Get("2.parts.0.inlineData.data").Str)
		assert.Equal(t, webp, contents.Get("2.parts.1.inlineData.data").Str)
		assert.Equal(t, "gs://bucket/-_8", contents.Get("2.parts.2.fileData.fileUri").Str)
		response := contents.Get("2.parts.3.functionResponse")
		assert.Equal(t, "-_8", response.Get("response.data").Str)
		assert.Equal(t, webp, response.Get("parts.0.inlineData.data").Str)
		assert.Equal(t, "capture", response.Get("parts.0.inlineData.displayName").Str)
	})

	malformed := strings.Replace(body, "+/8", "a!b=", 1)
	t.Run("valid encoding with invalid image header stays local", func(t *testing.T) {
		input := strings.Replace(body, urlSafe, "bm90LWltYWdl", 1)
		got, apiErr := captureGeminiRequest(t, "gemini-3.7-flash:generateContent", input, false)
		require.Empty(t, got)
		require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		require.True(t, types.IsSkipRetryError(apiErr))
	})
	t.Run("malformed media stays local", func(t *testing.T) {
		got, apiErr := captureGeminiRequest(t, generate, malformed, false)
		assert.Nil(t, got)
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		assert.Equal(t, types.ErrorCodeConvertRequestFailed, apiErr.GetErrorCode())
		assert.True(t, types.IsSkipRetryError(apiErr))
	})

	t.Run("channel pass-through", func(t *testing.T) {
		got, _ := captureGeminiRequest(t, generate, body, true)
		assert.Equal(t, body, string(got))
	})

	t.Run("global pass-through", func(t *testing.T) {
		settings.PassThroughRequestEnabled = true
		t.Cleanup(func() { settings.PassThroughRequestEnabled = false })
		got, _ := captureGeminiRequest(t, generate, malformed, false)
		assert.Equal(t, malformed, string(got))
	})

	t.Run("batched contents and system instruction", func(t *testing.T) {
		input := `{"requests":[{
			"systemInstruction":{"parts":[{"text":"read this"},{"inlineData":{"mimeType":"text/plain","data":"YQ"}}]},
			"contents":[{"parts":[{"inlineData":{"mimeType":"text/plain","data":" YWJj\r\nZA== "}}]}]
		}]}`
		got, _ := captureGeminiRequest(t, generate, input, false)
		request := gjson.GetBytes(got, "requests.0")
		assert.Equal(t, "YQ==", request.Get("systemInstruction.parts.1.inlineData.data").Str)
		assert.Equal(t, "YWJjZA==", request.Get("contents.0.parts.0.inlineData.data").Str)
	})

	t.Run("embeddings", func(t *testing.T) {
		input := `{"content":{"parts":[{"inlineData":{"mimeType":"image/webp","data":"data:image/webp;base64,` + urlSafe + `"}}]}}`
		got, _ := captureGeminiRequest(t, "gemini-embedding-2:embedContent", input, false)
		assert.Equal(t, webp, gjson.GetBytes(got, "content.parts.0.inlineData.data").Str)
		got, _ = captureGeminiRequest(t, "gemini-embedding-2:batchEmbedContents", `{"requests":[`+input+`]}`, false)
		assert.Equal(t, webp, gjson.GetBytes(got, "requests.0.content.parts.0.inlineData.data").Str)
		got, _ = captureGeminiRequest(t, "gemini-embedding-2:embedContent", input, true)
		assert.Equal(t, "data:image/webp;base64,"+urlSafe, gjson.GetBytes(got, "content.parts.0.inlineData.data").Str)
	})
}

func TestStandardBase64NormalizationRetainsPayload(t *testing.T) {
	data := strings.Repeat("+/8A", 1<<18)
	allocations := testing.AllocsPerRun(10, func() {
		normalized, err := service.NormalizeBase64Data(data)
		if err != nil || normalized != data {
			t.Fatal("standard Base64 must pass unchanged")
		}
	})
	require.Zero(t, allocations)
}

func TestBase64MediaVariantsAndClientErrorClassification(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 5, 4))
	for y := range 4 {
		for x := range 5 {
			img.SetNRGBA(x, y, color.NRGBA{
				R: byte(255 - x*17),
				G: byte(250 - y*23),
				B: byte(248 - (x+y)*19),
				A: 255,
			})
		}
	}
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, img))
	pngBytes := pngBuf.Bytes()
	stdB64 := stdbase64.StdEncoding.EncodeToString(pngBytes)
	urlB64 := stdbase64.URLEncoding.EncodeToString(pngBytes)
	require.Contains(t, urlB64, "-", "fixture must exercise URL-safe alphabet")
	require.Contains(t, urlB64, "_", "fixture must exercise URL-safe alphabet")
	require.True(t, strings.HasSuffix(stdB64, "="), "fixture must exercise padding removal")

	t.Run("accepts RFC 4648 base64 variants and normalizes cached payload", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			data string
		}{
			{name: "standard padded", data: stdB64},
			{name: "standard unpadded", data: stdbase64.RawStdEncoding.EncodeToString(pngBytes)},
			{name: "url-safe padded", data: urlB64},
			{name: "url-safe unpadded", data: stdbase64.RawURLEncoding.EncodeToString(pngBytes)},
			{name: "data url with surrounding whitespace", data: "  data:image/png;base64, " + urlB64 + "\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				source := types.NewBase64FileSource(tc.data, "image/png")

				cfg, format, err := service.GetImageConfig(c, source)
				require.NoError(t, err)
				assert.Equal(t, 5, cfg.Width)
				assert.Equal(t, 4, cfg.Height)
				assert.Equal(t, "png", format)

				normalized, mimeType, err := service.GetBase64Data(c, source)
				require.NoError(t, err)
				assert.Equal(t, "image/png", mimeType)
				assert.Equal(t, stdB64, normalized)

				imgCfg, imgFmt, clean, err := service.DecodeBase64ImageData(tc.data)
				require.NoError(t, err)
				assert.Equal(t, 5, imgCfg.Width)
				assert.Equal(t, 4, imgCfg.Height)
				assert.Equal(t, "png", imgFmt)
				assert.Equal(t, stdB64, clean)
			})
		}
	})

	t.Run("invalid base64 and unsupported image return non-retryable 400", func(t *testing.T) {
		prevCountToken := constant.CountToken
		prevGetMediaToken := constant.GetMediaToken
		prevGetMediaTokenNotStream := constant.GetMediaTokenNotStream
		constant.CountToken = true
		constant.GetMediaToken = true
		constant.GetMediaTokenNotStream = true
		t.Cleanup(func() {
			constant.CountToken = prevCountToken
			constant.GetMediaToken = prevGetMediaToken
			constant.GetMediaTokenNotStream = prevGetMediaTokenNotStream
		})

		corruptB64 := strings.Repeat("A", 75) + "!" + strings.Repeat("A", 20)
		nonImageB64 := stdbase64.StdEncoding.EncodeToString([]byte("not a valid image payload"))
		wantOffset := stdbase64.CorruptInputError(75)

		for _, tc := range []struct {
			name        string
			data        string
			wantCorrupt *stdbase64.CorruptInputError
		}{
			{
				name:        "corrupt base64 at byte 75",
				data:        corruptB64,
				wantCorrupt: &wantOffset,
			},
			{
				name: "valid base64 with unsupported image bytes",
				data: nonImageB64,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-sonnet-4-5")
				req := &dto.ClaudeRequest{
					Model: "claude-sonnet-4-5",
					Messages: []dto.ClaudeMessage{{
						Role: "user",
						Content: []any{map[string]any{
							"type": "image",
							"source": map[string]any{
								"type":       "base64",
								"media_type": "image/webp",
								"data":       tc.data,
							},
						}},
					}},
				}
				info := &relaycommon.RelayInfo{
					RelayFormat:     types.RelayFormatClaude,
					OriginModelName: "claude-sonnet-4-5",
					Request:         req,
				}

				apiErr := PrepareRequestBilling(c, info)
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.Equal(t, types.ErrorCodeCountTokenFailed, apiErr.GetErrorCode())
				assert.True(t, types.IsSkipRetryError(apiErr))
				if tc.wantCorrupt != nil {
					var corruptErr stdbase64.CorruptInputError
					require.ErrorAs(t, apiErr, &corruptErr)
					assert.Equal(t, *tc.wantCorrupt, corruptErr)
				}
			})
		}

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		_, _, loadErr := service.GetImageConfig(c, types.NewBase64FileSource(corruptB64, "image/webp"))
		require.Error(t, loadErr)
		convErr := newConvertRequestFailedError(c, &relaycommon.RelayInfo{}, loadErr)
		assert.Equal(t, http.StatusBadRequest, convErr.StatusCode)
		assert.Equal(t, types.ErrorCodeConvertRequestFailed, convErr.GetErrorCode())
		assert.True(t, types.IsSkipRetryError(convErr))
	})
}
