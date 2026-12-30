//go:build hookjs_wasi

package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pkg/hookjs"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/setting/image_compression_setting"
	"github.com/stretchr/testify/require"
)

func installImagePolicy(t *testing.T, name, script string) {
	t.Helper()
	source, err := json.Marshal(script)
	require.NoError(t, err)
	raw := fmt.Sprintf(`{"size":1,"fields":[{"key":"policy","mode":%q,"script":%s}],"lifecycle":{%q:{"hook_script_key":"policy","hook_on_error":"reject"}}}`, name, source, name)
	scripts, err := hookjs.ParseScripts(raw)
	require.NoError(t, err)
	require.NoError(t, hookjs.LoadSetting(raw, scripts))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(nil)) })
	require.True(t, hookjs.Enabled(name))
}

func TestHookEvictionRetainsArbitraryImagesAndRetriesFromOriginal(t *testing.T) {
	evictionSettings(t, true, 1)
	installImagePolicy(t, "imageEviction", `imageEviction.on().addHook(ctx => ({
 action:"apply",keep:[ctx.images[ctx.channelId - 1].id],placeholder:"removed"
 }))`)
	request, raw := evictionChatBody(t, 3, "")
	ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 2})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()
	for _, channel := range []int{1, 2, 2} {
		common.SetContextKey(ctx, constant.ContextKeyChannelId, channel)
		restore, err := processing.ApplyForAttempt(ctx, info)
		require.Nil(t, err)
		require.Equal(t, 1, relaycommon.RequestImageCount(info.RelayFormat, info.Request))
		parts := info.Request.(*dto.GeneralOpenAIRequest).Messages[0].ParseContent()
		require.Equal(t, imageData(fmt.Sprint(channel-1)), parts[channel-1].GetImageMedia().Url)
		require.Equal(t, "removed", parts[2].Text)
		restore()
		require.Same(t, request, info.Request)
	}
	records, _ := ctx.Get(hookjs.LifecycleLogKey)
	require.Len(t, records, 2)
}

func TestHookEvictionCannotExceedCeiling(t *testing.T) {
	for _, script := range []string{
		`imageEviction.on().addHook(ctx=>({action:"skip"}))`,
		`imageEviction.on().addHook(ctx=>({action:"apply",keep:ctx.images.map(item=>item.id)}))`,
		`imageEviction.on().addHook(ctx=>({action:"apply",keep:["unknown"]}))`,
	} {
		t.Run(script, func(t *testing.T) {
			evictionSettings(t, true, 1)
			installImagePolicy(t, "imageEviction", script)
			request, raw := evictionChatBody(t, 3, "")
			ctx := evictionContext(t, raw, dto.ChannelSettings{MaxImagesPerRequest: 2})
			info := evictionInfo(request)
			processing := NewRequestPreprocessing(info)
			defer processing.Close()
			restore, err := processing.ApplyForAttempt(ctx, info)
			defer restore()
			require.NotNil(t, err)
			require.True(t, types.IsSkipRetryError(err))
		})
	}
}

func TestHookCompressionBatchesImagesAndSeparatesEncodingParameters(t *testing.T) {
	settings := image_compression_setting.Defaults()
	previous := image_compression_setting.Get()
	t.Cleanup(func() { image_compression_setting.Publish(previous) })
	settings.Enabled = true
	// Race instrumentation makes running two resizers slower than the production budget.
	settings.BudgetMS = 20000
	settings.FailurePolicy = "reject_request"
	image_compression_setting.Publish(settings)
	installImagePolicy(t, "imageCompression", `imageCompression.on().addHook(ctx => {
 if(ctx.images.length!==2||ctx.images[1].turnIndex!==1||ctx.images[1].source!=="tool_result"||
    ctx.images[0].bytes<1024*1024||ctx.images[0].width!==640||JSON.stringify(ctx).length>4096) return {action:"reject"}
 return ctx.images.map((image,index)=>({id:image.id,action:"compress",format:"png",maxDimension:index?384:256}))
 })`)
	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	require.NoError(t, encoder.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 640, 512))))
	raw := strings.ReplaceAll(`{"model":"gpt-5","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"IMAGE"}}]},{"role":"tool","tool_call_id":"call","content":[{"type":"image_url","image_url":{"url":"IMAGE"}}]}]}`, "IMAGE", "data:image/png;base64,"+base64.StdEncoding.EncodeToString(buf.Bytes()))
	request := new(dto.GeneralOpenAIRequest)
	require.NoError(t, json.Unmarshal([]byte(raw), request))
	ctx := evictionContext(t, raw, dto.ChannelSettings{})
	info := evictionInfo(request)
	processing := NewRequestPreprocessing(info)
	defer processing.Close()
	restore, err := processing.ApplyForAttempt(ctx, info)
	defer restore()
	require.Nil(t, err)
	require.Equal(t, 2, info.ImageCompression.Processed)
	for index, message := range info.Request.(*dto.GeneralOpenAIRequest).Messages {
		url := message.ParseContent()[0].GetImageMedia().Url
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/png;base64,"))
		require.NoError(t, err)
		header, err := png.DecodeConfig(bytes.NewReader(raw))
		require.NoError(t, err)
		require.Equal(t, 256+index*128, header.Width)
	}
	records, _ := ctx.Get(hookjs.LifecycleLogKey)
	require.Len(t, records, 1)
}
