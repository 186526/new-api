package decision

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	kit "github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/relaykit/systemone"
	"github.com/186526/new-api/service/image_compress"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMediaRequestLimits(t *testing.T) {
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	target := kit.DecisionCapabilities{Protocol: kit.SystemOne}
	const uri = "https://images.example.com/opaque"
	budget := MediaBudget{}
	_, err := budget.Prepare(expired, testConversion(t, uri, target), false)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Zero(t, budget.downloaded)
	// Two occurrences of a cached 13 MiB image fit the raw budget but not
	// the JSON body. Neither occurrence should trigger another fetch.
	cached := mediaImage{body: make([]byte, 13<<20), mime: "image/png"}
	budget.cache = map[string]mediaImage{uri: cached}
	budget.downloaded = int64(len(cached.body))
	repeated := []byte(`{"model":"jev","state":"a b","questions":{"q":{"type":"noul","instructions":"?"}},"assets":{"a":{"type":"image","url":"https://images.example.com/opaque"},"b":{"type":"image","url":"https://images.example.com/opaque"}}}`)
	_, err = budget.Prepare(t.Context(), &kit.Conversion{Body: repeated, Target: target}, false)
	require.ErrorIs(t, err, ErrTooLarge)
	require.Equal(t, int64(len(cached.body)), budget.downloaded)
}

const pngData = "iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAIAAACQkWg2AAAAHElEQVR4nGP4TyJgoKcGBgbsaFQDfTUQB4aDBgDAen2fpitsVAAAAABJRU5ErkJggg=="

func testConversion(t *testing.T, uri string, capabilities kit.DecisionCapabilities) *kit.Conversion {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"model": "decision", "input": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_image", "image_url": uri}}}}, "questions": []any{map[string]any{"type": "predicate", "instructions": "Visible?"}}})
	require.NoError(t, err)
	request, err := kit.Parse(kit.OpenAI, raw)
	require.NoError(t, err)
	conversion, err := kit.Convert(request, capabilities)
	require.NoError(t, err)
	return conversion
}

func TestInlineImageSummaries(t *testing.T) {
	budget := MediaBudget{}
	for _, protocol := range []string{kit.OpenAI, kit.Gemini, kit.SystemOne} {
		conversion := testConversion(t, "data:image/png;base64,"+pngData, kit.DecisionCapabilities{Protocol: protocol})
		payload, err := budget.Prepare(t.Context(), conversion, false)
		require.NoError(t, err)
		require.Contains(t, string(payload.Body), pngData)
		require.NotContains(t, string(payload.JSON), pngData)
		require.Contains(t, string(payload.JSON), "byte_size")
		require.Equal(t, payload.Body, payload.Resolved)
	}
}

func TestMultipartRoundTrip(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(pngData)
	require.NoError(t, err)
	raw = append(raw, bytes.Repeat([]byte{0}, 1<<20)...)
	const uri = "https://images.example.com/image.png"
	budget := MediaBudget{cache: map[string]mediaImage{uri: {mime: "image/png", body: raw}}, downloaded: int64(len(raw))}
	conversion := testConversion(t, uri, kit.DecisionCapabilities{Protocol: kit.SystemOne, Provider: "typesafe"})
	payload, err := budget.Prepare(t.Context(), conversion, true)
	require.NoError(t, err)
	require.Contains(t, payload.ContentType, "multipart/form-data")
	require.NotContains(t, string(payload.JSON), uri)
	require.Less(t, len(payload.JSON), 1024)
	joined, problems := systemone.MultipartBody(payload.ContentType, payload.Body)
	require.Empty(t, problems)
	require.JSONEq(t, string(payload.Resolved), string(joined))
	require.Less(t, len(payload.Body), len(payload.Resolved))
	cloudflare := testConversion(t, uri, kit.DecisionCapabilities{Protocol: kit.SystemOne, Provider: "cloudflare", Model: "clef-2"})
	cf, err := budget.Prepare(t.Context(), cloudflare, false)
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(cf.Body, "images.0").Str == "data:image/png;base64,"+base64.StdEncoding.EncodeToString(raw))
	require.Equal(t, int64(len(raw)), budget.downloaded)
	conversion.Target.Media = []string{"image", "remote"}
	jsonOnly, err := budget.Prepare(t.Context(), conversion, true)
	require.NoError(t, err)
	require.Equal(t, "application/json", jsonOnly.ContentType)
	conversion.Target.Media = []string{"image", "multipart"}
	_, err = budget.Prepare(t.Context(), conversion, true)
	require.ErrorIs(t, err, image_compress.ErrRemoteImage)
}

func TestMediaBoundaries(t *testing.T) {
	capabilities := kit.DecisionCapabilities{Protocol: kit.SystemOne}
	remote := testConversion(t, "https://127.0.0.1/example.png", capabilities)
	budget := MediaBudget{}
	_, err := budget.Prepare(t.Context(), remote, false)
	require.ErrorIs(t, err, image_compress.ErrRemoteImage)
	budget.downloaded = maxDownloadBytes
	_, err = budget.Prepare(t.Context(), remote, false)
	require.ErrorIs(t, err, ErrTooLarge)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = budget.Prepare(canceled, remote, false)
	require.ErrorIs(t, err, context.Canceled)
	wrong := testConversion(t, "data:image/jpeg;base64,"+pngData, capabilities)
	_, err = budget.Prepare(t.Context(), wrong, false)
	require.ErrorIs(t, err, invalidImage)
}

func TestRemoteImageToGeminiIncludesValidatedMIME(t *testing.T) {
	const uri = "https://images.example.com/opaque"
	raw, err := base64.StdEncoding.DecodeString(pngData)
	require.NoError(t, err)
	budget := MediaBudget{cache: map[string]mediaImage{uri: {mime: "image/png", body: raw}}}
	conversion := testConversion(t, uri, kit.DecisionCapabilities{Protocol: kit.Gemini})
	payload, err := budget.Prepare(t.Context(), conversion, false)
	require.NoError(t, err)
	require.Equal(t, "image/png", gjson.GetBytes(payload.Body, "input.0.mime_type").Str)
	require.Equal(t, pngData, gjson.GetBytes(payload.Body, "input.0.data").Str)
	require.NotContains(t, string(payload.Body), uri)
	_, err = kit.Parse(kit.Gemini, payload.Body)
	require.NoError(t, err)
}

func TestPresetImageFormats(t *testing.T) {
	const uri = "https://images.example.com/opaque"
	data, err := base64.StdEncoding.DecodeString(pngData)
	require.NoError(t, err)
	budget := MediaBudget{cache: map[string]mediaImage{uri: {mime: "image/png", body: data}}}
	for provider, path := range map[string]string{
		"subq": "images.0.base64", "liquid": "images.0",
		"inception": "state.0.image_url.url", "perplexity": "state.0.image_url.url",
		"baseten": "state.messages.0.content.0.image_url.url",
	} {
		t.Run(provider, func(t *testing.T) {
			conversion := testConversion(t, uri, kit.DecisionCapabilities{Protocol: kit.SystemOne, Provider: provider})
			payload, err := budget.Prepare(t.Context(), conversion, false)
			require.NoError(t, err)
			require.Contains(t, gjson.GetBytes(payload.Body, path).Str, pngData)
			require.NotContains(t, string(payload.JSON), pngData)
			require.NotContains(t, string(payload.Body), uri)
			require.False(t, gjson.GetBytes(payload.Body, "assets").Exists())
		})
	}
}
