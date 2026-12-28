package relay

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/186526/new-api/constant"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/setting/system_setting"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const fetchScript = "#!/usr/bin/env bash\n# 说明\nlaunch() {\n  echo ready\n}\n"

func localScriptViewer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	initLegacyWebsearchTest(t)
	settings := system_setting.GetFetchSetting()
	previous := settings.EnableSSRFProtection
	settings.EnableSSRFProtection = false
	t.Cleanup(func() { settings.EnableSSRFProtection = previous })

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		switch req.URL.Path {
		case "/view/launch":
			writer.Header().Set("Content-Type", "text/html")
			fmt.Fprint(writer, `<main><a href="/raw/launch">Raw</a><pre data-truncated="true">Loading...</pre></main>`)
		case "/raw/launch":
			writer.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(writer, fetchScript)
		default:
			t.Errorf("unexpected target %s", req.URL)
			http.NotFound(writer, req)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL + "/view/launch", &calls
}

func TestMoonshotFetchViewerBillsOnceAndOffsetsIncludeTitle(t *testing.T) {
	target, calls := localScriptViewer(t)
	read := func(address string) string {
		t.Helper()
		recorder, settlement, apiErr := runMoonshotServiceHelper(t, relayconstant.MoonshotFetchPath, `{"url":"`+address+`"}`, "", constant.ChannelTypeAntigravity)
		require.Nil(t, apiErr)
		require.Equal(t, []int{1000}, settlement.settled)
		require.False(t, settlement.refunded)
		return recorder.Body.String()
	}
	body := read(target)
	require.Equal(t, int32(2), calls.Load())
	require.Contains(t, body, "# launch\n\n"+fetchScript)
	require.Contains(t, body, "Code outline (shell,")
	offset, length := outlineRangeOf(t, body, "function launch")
	require.Equal(t, "launch() {\n  echo ready\n}\n", read(fmt.Sprintf("%s#offset=%d&max_chars=%d", target, offset, length)))
	require.Equal(t, int32(2), calls.Load())
}

func TestFetchSummaryUsesViewerLanguage(t *testing.T) {
	target, calls := localScriptViewer(t)
	recorder, settlement, _, _, apiErr := runDeepSeekToolsHelper(t, toolsFetchPath, `{"url":"`+target+`","summary":true}`, 200, "", constant.ChannelTypeAntigravity)
	require.Nil(t, apiErr)
	require.Equal(t, "fallback", gjson.GetBytes(recorder.Body.Bytes(), "summary").String())
	require.Contains(t, gjson.GetBytes(recorder.Body.Bytes(), "content").String(), "Code outline (shell,")
	require.Equal(t, []int{1000}, settlement.settled)
	require.Equal(t, int32(2), calls.Load())
}
