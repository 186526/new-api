package middleware

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/relaykit/ir"
	"github.com/186526/new-api/setting/user_hook"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func testModelHook(model string) []hookScope {
	return []hookScope{{run: func(input hookjs.RequestHookInput) (hookjs.RequestHookResult, bool) {
		return hookjs.RequestHookResult{Action: hookjs.RequestActionRewrite, Model: model}, true
	}}}
}

func TestHookModelAfterLargeInput(t *testing.T) {
	body := `{"input":"` + strings.Repeat("x", 1<<20) + `","model":"large"}`
	ctx := hookTestContext(t, body)
	resolveInitialHookModel(ctx)
	require.Equal(t, "large", requestModel(ctx))
	raw, err := io.ReadAll(ctx.Request.Body)
	require.NoError(t, err)
	require.Equal(t, body, string(raw))
}

func TestHookPassIgnoresPayloadChanges(t *testing.T) {
	body := []byte(`{"model":"large"}`)
	ctx := hookTestContext(t, string(body))
	item := hookScope{run: func(input hookjs.RequestHookInput) (hookjs.RequestHookResult, bool) {
		return hookjs.RequestHookResult{Action: hookjs.RequestActionPass, Body: []byte(`{"model":"other"}`)}, true
	}}
	reject, _, next := runOneRequestHook(ctx, item, body)
	require.Nil(t, reject)
	require.Equal(t, body, next)
}

func TestHookMultipartKeepsFilesAndReleasesOldBody(t *testing.T) {
	var raw bytes.Buffer
	form := multipart.NewWriter(&raw)
	require.NoError(t, form.WriteField("model", "large"))
	part, err := form.CreateFormFile("file", "voice.wav")
	require.NoError(t, err)
	data := []byte{0, 1, 2, 3, 128, 255}
	_, err = part.Write(data)
	require.NoError(t, err)
	require.NoError(t, form.Close())
	c := hookTestContext(t, raw.String())
	defer common.CleanupBodyStorage(c)
	c.Request.URL.Path = "/v1/audio/transcriptions"
	c.Request.Header.Set("Content-Type", form.FormDataContentType())
	old, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	prepareHookTransport(c)
	require.JSONEq(t, `{"model":"large"}`, string(transportOf(c).document))
	reject, _ := runRequestChain(c, testModelHook("large"))
	require.Nil(t, reject)
	untouched, err := old.Bytes()
	require.NoError(t, err)
	require.Equal(t, raw.Bytes(), untouched)
	reject, _ = runRequestChain(c, testModelHook("small"))
	require.Nil(t, reject)
	_, err = old.Bytes()
	require.ErrorIs(t, err, common.ErrStorageClosed)
	require.NoError(t, c.Request.ParseMultipartForm(1<<20))
	defer c.Request.MultipartForm.RemoveAll()
	require.Equal(t, "small", c.Request.FormValue("model"))
	file, _, err := c.Request.FormFile("file")
	require.NoError(t, err)
	defer file.Close()
	contents, err := io.ReadAll(file)
	require.NoError(t, err)
	require.Equal(t, data, contents)
}

func TestHookRealtimeAndTaskRoutes(t *testing.T) {
	c := hookTestContext(t, "")
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime?model=large&voice=test", nil)
	prepareHookTransport(c)
	require.False(t, respondAllowedOnTransport(c))
	reject, _ := runRequestChain(c, testModelHook("small"))
	require.Nil(t, reject)
	require.Equal(t, "small", c.Request.URL.Query().Get("model"))
	require.Equal(t, "test", c.Request.URL.Query().Get("voice"))
	require.Equal(t, ir.Task, ir.RouteForPath("/v1/video/generations").Family)
	c.Request = httptest.NewRequest(http.MethodPost, "/native/text2video", nil)
	c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{Route: jsplugin.Route{Type: jsplugin.RouteTypeSubmit}})
	require.Equal(t, ir.Task, hookRoute(c).Family)
	require.Equal(t, "submit", hookRoute(c).Operation)
}

func TestHookWrappedResponseCreate(t *testing.T) {
	c := hookTestContext(t, `{"type":"response.create","stream_id":"s","event_id":"e","response":{"model":"large","input":"abc","ext":42}}`)
	defer common.CleanupBodyStorage(c)
	MarkResponsesWSFrame(c)
	c.Request.URL.Path = "/v1/responses"
	prepareHookTransport(c)
	require.Equal(t, "large", requestModel(c))
	reject, _ := runRequestChain(c, testModelHook("small"))
	require.Nil(t, reject)
	raw, err := io.ReadAll(c.Request.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"response.create","stream_id":"s","event_id":"e","response":{"model":"small","input":"abc","ext":42}}`, string(raw))
}

func TestHookModelPermissionIncludesReplacementAndHints(t *testing.T) {
	c := hookTestContext(t, `{"model":"original"}`)
	defer common.CleanupBodyStorage(c)
	c.Set("original_model", "original")
	result := hookjs.RequestHookResult{Body: []byte(`{"model":"other","temperature":0.5}`), PreferModel: "other"}
	next := applyHookRewrite(c, hookScope{user: true}, []byte(`{"model":"original"}`), result, hookCapabilities{})
	require.Equal(t, "original", gjson.GetBytes(next, "model").String())
	require.Equal(t, 0.5, gjson.GetBytes(next, "temperature").Float())
	require.Equal(t, "original", requestModel(c))
}

func TestHookToolPermissionsAreIndependent(t *testing.T) {
	for _, name := range []string{"fetch", "search", "safeguard", "decide"} {
		require.False(t, hookToolAllowed(true, user_hook.Setting{}, name))
		require.True(t, hookToolAllowed(false, user_hook.Setting{}, name))
		require.Equal(t, name == "fetch", hookToolAllowed(true, user_hook.Setting{AllowFetch: true}, name))
	}
	require.True(t, hookToolAllowed(true, user_hook.Setting{AllowDecide: true}, "decide"))
	require.False(t, hookToolAllowed(false, user_hook.Setting{}, "other"))
}

func TestDecisionHookMultipartReadsCurrentDocument(t *testing.T) {
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	document := `{"model":"jev-latest","state":"photo","assets":{"photo":{"type":"image","part":"img"}},"questions":{"q":{"type":"noul","instructions":"visible?"}}}`
	require.NoError(t, writer.WriteField("request", document))
	file, err := writer.CreateFormFile("img", "photo.png")
	require.NoError(t, err)
	png := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), make([]byte, 1<<20)...)
	_, err = file.Write(png)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	ctx := hookTestContext(t, buffer.String())
	defer common.CleanupBodyStorage(ctx)
	ctx.Request.URL.Path = "/v1/systemone"
	ctx.Request.Header.Set("Content-Type", writer.FormDataContentType())
	_, problems, err := common.ReadSystemOneMultipart(ctx)
	require.NoError(t, err)
	require.Empty(t, problems)
	prepareHookTransport(ctx)
	transport := transportOf(ctx)
	require.NotNil(t, transport)
	view, err := ir.HookView(hookRoute(ctx), transport.document)
	require.NoError(t, err)
	require.Equal(t, int64(len(png)), gjson.GetBytes(view, "assets.photo.byte_size").Int())
	require.NotContains(t, string(view), "data_base64")
	changed := bytes.Replace(view, []byte("visible?"), []byte("changed?"), 1)
	transport.document, err = ir.ApplyHookView(hookRoute(ctx), transport.document, changed)
	require.NoError(t, err)
	require.NoError(t, transport.commit(ctx))
	require.Equal(t, "application/json", ctx.ContentType())
	updated, err := io.ReadAll(ctx.Request.Body)
	require.NoError(t, err)
	require.Equal(t, "changed?", gjson.GetBytes(updated, "questions.q.instructions").Str)
	require.True(t, len(gjson.GetBytes(updated, "assets.photo.data_base64").Str) > 1<<20)
}
