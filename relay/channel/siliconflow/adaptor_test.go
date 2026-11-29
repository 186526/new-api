package siliconflow

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeImageRequest(t *testing.T, body string) dto.ImageRequest {
	t.Helper()
	request := dto.ImageRequest{}
	require.NoError(t, json.Unmarshal([]byte(body), &request))
	return request
}

// SFImageRequest is the body sent to SiliconFlow, so it has to carry every
// image field the client set. request.Extra only holds the members the shared
// ImageRequest does not declare, which is why a declared member such as image
// (an image-to-image input) never reached the upstream.
func TestConvertImageRequestKeepsDeclaredImageFields(t *testing.T) {
	request := decodeImageRequest(t, `{
		"model": "Qwen/Qwen-Image-Edit",
		"prompt": "make it night",
		"image": "data:image/png;base64,QUJD",
		"n": 2
	}`)

	converted, err := (&Adaptor{}).ConvertImageRequest(nil, nil, request)
	require.NoError(t, err)

	body, err := common.Marshal(converted)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model": "Qwen/Qwen-Image-Edit",
		"prompt": "make it night",
		"image": "data:image/png;base64,QUJD",
		"batch_size": 2
	}`, string(body))
}

// SiliconFlow has no response_format member: it always answers with URLs. A
// client asking for b64_json therefore cannot be served, and silently
// returning URLs would contradict the request, so the conversion refuses
// rather than pretending.
func TestConvertImageRequestRejectsB64JSON(t *testing.T) {
	request := decodeImageRequest(t, `{
		"model": "Kwai-Kolors/Kolors",
		"prompt": "a cat",
		"response_format": "b64_json"
	}`)

	_, err := (&Adaptor{}).ConvertImageRequest(nil, nil, request)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "response_format")
}

// A client that leaves response_format alone, or asks for url, gets the URL
// answer SiliconFlow provides.
func TestConvertImageRequestAcceptsURLResponseFormat(t *testing.T) {
	for _, format := range []string{"", "url"} {
		t.Run("format="+format, func(t *testing.T) {
			request := decodeImageRequest(t, `{
				"model": "Kwai-Kolors/Kolors",
				"prompt": "a cat",
				"response_format": "`+format+`"
			}`)

			_, err := (&Adaptor{}).ConvertImageRequest(nil, nil, request)

			assert.NoError(t, err)
		})
	}
}

// image_size and batch_size are SiliconFlow names; when the client sends the
// OpenAI size/n instead, they have to be translated.
func TestConvertImageRequestTranslatesSizeAndCount(t *testing.T) {
	request := decodeImageRequest(t, `{
		"model": "Kwai-Kolors/Kolors",
		"prompt": "a cat",
		"size": "1024x1024",
		"n": 3
	}`)

	converted, err := (&Adaptor{}).ConvertImageRequest(nil, nil, request)
	require.NoError(t, err)

	body, err := common.Marshal(converted)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model": "Kwai-Kolors/Kolors",
		"prompt": "a cat",
		"image_size": "1024x1024",
		"batch_size": 3
	}`, string(body))
}

// The refusal is the caller's mistake, so it must land as a 400 the relay does
// not retry, not as a retryable 500 from a bare error.
func TestConvertImageRequestRefusalIsTyped(t *testing.T) {
	request := decodeImageRequest(t, `{
		"model": "Kwai-Kolors/Kolors",
		"prompt": "a cat",
		"response_format": "b64_json"
	}`)

	_, err := (&Adaptor{}).ConvertImageRequest(nil, nil, request)

	var apiErr *types.NewAPIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.True(t, types.IsSkipRetryError(apiErr))
}
