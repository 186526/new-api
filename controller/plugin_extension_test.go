package controller

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func extensionPost(t *testing.T, handler gin.HandlerFunc, payload any, success bool) {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.Request = httptest.NewRequest("POST", "/", bytes.NewReader(raw))
	handler(ctx)
	var result struct{ Success bool }
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
	require.Equal(t, success, result.Success, response.Body.String())
}

func TestExtensionInstallRequiresPinnedIdentity(t *testing.T) {
	setupTaskPluginControllerTest(t)
	release := releaseRequest{Key: "lifecycle-only", Kind: "task", Version: "1.0.0", Source: lifecyclePluginSource, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(lifecyclePluginSource)))}
	extensionPost(t, InstallExtension, release, false)
	release.Confirmed = true
	extensionPost(t, InstallExtension, release, true)
	stored, err := model.GetTaskPluginVersion(release.Key, release.Version)
	require.NoError(t, err)
	require.False(t, stored.Enabled)
	require.NoError(t, model.SetTaskPluginEnabled(release.Key, true))
	extensionPost(t, InstallExtension, release, true)
	stored, err = model.GetTaskPluginVersion(release.Key, release.Version)
	require.NoError(t, err)
	require.True(t, stored.Enabled)
	release.Version = "2.0.0"
	extensionPost(t, InstallExtension, release, false)
	release.Source += " "
	extensionPost(t, InstallExtension, release, false)
}

func TestTaskExtensionSyncVerifiesStoredSource(t *testing.T) {
	setupTaskPluginControllerTest(t)
	const key = "tampered-source"
	cleanupTaskPluginControllerRuntime(t, key)
	source := taskPluginControllerTestSource(key, "1.0.0")
	require.NoError(t, model.SaveTaskPlugin(&model.TaskPlugin{
		Key: key, APIVersion: 1, Version: "1.0.0", Source: model.LongText(source + " "), SourceHash: fixtureTaskDigest(source), Enabled: true,
	}))
	require.NoError(t, syncTaskPluginsOnce())
	_, found := jsplugin.DefaultRegistry.Get(key)
	require.False(t, found)
	taskPluginSyncState.Lock()
	defer taskPluginSyncState.Unlock()
	require.Contains(t, taskPluginSyncState.errors[key], "integrity")
}

func TestProviderExtensionSample(t *testing.T) {
	setupTaskPluginControllerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.PluginRelease{}))
	const source = `export const meta = {apiVersion:1,key:"sample-provider",name:"Preview",version:"1.0.0",author:{name:"Test"},
		relay:[{incoming_path:"/v1/chat/completions",upstream_path:"/vendor/chat",converter:"plugin"}]};
	export function convertRequest(ctx, req) {
		if (ctx.apiKey || ctx.token) throw new Error("credentials");
		if (req.stream) return {body:{...req.body,model:"changed"}};
		return {body:{...req.body,temperature:0.45},state:"internal-only"};
	}
	export function convertStreamEvent() { return {events:[]}; }
	export function convertResponse(ctx, resp) { return {body:resp.body}; }`
	release := releaseRequest{Key: "sample-provider", Kind: "provider", Version: "1.0.0", Source: source, Digest: fixtureTaskDigest(source), Confirmed: true}
	extensionPost(t, InstallExtension, release, true)
	preview := func(body string) string {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"release_id":1,"config":{},"body":`+body+"}"))
		TestExtensionSample(ctx)
		return recorder.Body.String()
	}
	require.Contains(t, preview("{}"), "incoming_path")
	result := preview(`{"model":"demo"}`)
	require.Contains(t, result, `"temperature":0.45`)
	require.NotContains(t, result, "internal-only")
	require.NotContains(t, result, "/vendor/chat")
	for _, body := range []string{`{"model":"demo","stream":true}`, `{"messages":[]}`, `[]`, `{"model":1}`} {
		require.Contains(t, preview(body), `"success":false`)
	}
}

func TestExtensionGenerationIsPinned(t *testing.T) {
	setupTaskPluginControllerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.PluginRelease{}, &model.PluginBinding{}, &model.SystemInstance{}))
	prior := jsplugin.CurrentExtensions()
	t.Cleanup(func() { jsplugin.PublishExtensions(prior) })
	jsplugin.PublishExtensions(&jsplugin.Extensions{})
	for _, version := range []string{"1.0.0", "1.0.1"} {
		source := fmt.Sprintf(`export const meta = {apiVersion:1,key:"review-filter",name:"Filter",version:%q,author:{name:"Test"}};
        export function ingress(){return {action:"continue"}}`, version)
		release := releaseRequest{Key: "review-filter", Kind: "request", Version: version, Source: source, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(source))), Confirmed: true}
		extensionPost(t, InstallExtension, release, true)
	}
	require.Empty(t, jsplugin.CurrentExtensions().Instances)
	active := true
	binding := bindingRequest{Name: "filter", ReleaseID: 1, Model: "chat", Enabled: &active, Confirmed: true}
	extensionPost(t, BindExtension, binding, true)
	pinned := jsplugin.CurrentExtensions()
	require.Len(t, pinned.Instances, 1)
	binding.ID, binding.ReleaseID = 1, 2
	extensionPost(t, BindExtension, binding, true)
	require.Equal(t, "1.0.0", pinned.Instances[0].Plugin.Meta.Version)
	require.Equal(t, "1.0.1", jsplugin.CurrentExtensions().Instances[0].Plugin.Meta.Version)
	binding.ReleaseID = 1
	extensionPost(t, BindExtension, binding, true)
	require.Equal(t, pinned.Revision, jsplugin.CurrentExtensions().Revision)
	// A warm engine must not mask a changed release on the next sync.
	require.NoError(t, model.DB.Model(&model.PluginRelease{}).Where("id = ?", 1).Update("source", "changed").Error)
	require.ErrorContains(t, syncExtensions(), "integrity")
	require.Equal(t, pinned.Revision, jsplugin.CurrentExtensions().Revision)
	active = false
	extensionPost(t, BindExtension, binding, true)
	require.Empty(t, jsplugin.CurrentExtensions().Instances)
}
