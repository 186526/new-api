package dubias

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/186526/new-api/service/image_compress"
	settings "github.com/186526/new-api/setting/image_compression_setting"
	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/stretchr/testify/require"
)

func TestRenderPrompt(t *testing.T) {
	// Each template language must have glyph coverage, including all accented letters.
	text := "选取 332 个整数。 Choose 332 integers. 個選んでください。 332개를 고르세요.\n" +
		"entiers compris, целых чисел, Zahlen einschließlich, números enteros, números inteiros, " +
		"numeri interi, số nguyên từ 1 đến 355, bao gồm hai đầu mút."
	data, err := RenderPrompt(text)
	require.NoError(t, err)
	again, err := RenderPrompt(text)
	require.NoError(t, err)
	require.Equal(t, data, again)
	assertReadable(t, data)
	config := settings.Defaults()
	config.ThresholdEnabled = false
	config.MaxDimension = 560
	preview, err := image_compress.Preview(t.Context(), config, data)
	require.NoError(t, err)
	require.Equal(t, "compressed", preview.Outcome)
	assertReadable(t, preview.Image)
}

func assertReadable(t *testing.T, data []byte) {
	t.Helper()
	picture, _, err := image.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	bounds := picture.Bounds()
	require.LessOrEqual(t, bounds.Dx(), 1024)
	require.LessOrEqual(t, bounds.Dy(), 2048)
	require.LessOrEqual(t, len(data), 512<<10)
	ink := 0
	for row := range bounds.Dy() {
		for col := range bounds.Dx() {
			value, _, _, _ := picture.At(col, row).RGBA()
			if value < 0x4000 {
				ink++
			}
		}
	}
	require.Greater(t, ink, 500)
}

func TestRenderChallenge(t *testing.T) {
	challenges, err := lmfpd.GenerateChallenges(3)
	require.NoError(t, err)
	for _, challenge := range challenges {
		data, err := RenderPrompt(challenge.Prompt)
		require.NoError(t, err)
		_, err = png.DecodeConfig(bytes.NewReader(data))
		require.NoError(t, err)
	}
}

func TestNoSilentImageTruncation(t *testing.T) {
	for _, text := range []string{"", "\U0001f440", strings.Repeat("W", 8192), strings.Repeat("1\n", 80)} {
		data, err := RenderPrompt(text)
		require.Error(t, err)
		require.Empty(t, data)
	}
}
