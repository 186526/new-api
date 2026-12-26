package relay

import (
	"cmp"
	"fmt"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/service"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func normalizeGeminiInlineData(request *dto.GeminiChatRequest) error {
	if request.SystemInstructions != nil {
		if err := normalizeGeminiParts(request.SystemInstructions.Parts); err != nil {
			return fmt.Errorf("systemInstruction: %w", err)
		}
	}
	for i, content := range request.Contents {
		if err := normalizeGeminiParts(content.Parts); err != nil {
			return fmt.Errorf("contents[%d]: %w", i, err)
		}
	}
	for i := range request.Requests {
		if err := normalizeGeminiInlineData(&request.Requests[i]); err != nil {
			return fmt.Errorf("requests[%d]: %w", i, err)
		}
	}
	return nil
}

func normalizeGeminiParts(parts []dto.GeminiPart) error {
	for i, part := range parts {
		if inline := part.InlineData; inline != nil {
			data, err := service.NormalizeInlineMedia(inline.Data, inline.MimeType)
			if err != nil {
				return fmt.Errorf("parts[%d].inlineData.data: %w", i, err)
			}
			inline.Data = data
		}
		if response := part.FunctionResponse; response != nil && len(response.Parts) > 0 {
			if err := normalizeGeminiFunctionMedia(response); err != nil {
				return fmt.Errorf("parts[%d].functionResponse: %w", i, err)
			}
		}
	}
	return nil
}

// Function response parts are raw JSON. Edit only the media field so provider
// metadata and arbitrary tool output survive the round trip.
func normalizeGeminiFunctionMedia(response *dto.GeminiFunctionResponse) error {
	parts := gjson.ParseBytes(response.Parts)
	if !parts.IsArray() {
		return nil
	}
	for index, part := range parts.Array() {
		for _, prefix := range []string{"inlineData", "inline_data"} {
			inline := part.Get(prefix)
			value := inline.Get("data")
			if value.Type != gjson.String {
				continue
			}
			key := prefix + ".data"
			mime := cmp.Or(inline.Get("mimeType").Str, inline.Get("mime_type").Str)
			data, err := service.NormalizeInlineMedia(value.Str, mime)
			if err != nil {
				return fmt.Errorf("parts[%d].%s: %w", index, key, err)
			}
			if data != value.Str {
				response.Parts, err = sjson.SetBytes(response.Parts, fmt.Sprintf("%d.%s", index, key), data)
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}
