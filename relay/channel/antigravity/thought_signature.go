package antigravity

import (
	"fmt"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func restoreConfiguredThoughtSignatures(body []byte, contents []dto.GeminiChatContent) ([]byte, error) {
	for contentIndex, content := range contents {
		for partIndex, part := range content.Parts {
			if gjson.ParseBytes(part.ThoughtSignature).String() != relayconvert.AntigravityThoughtSignatureMarker {
				continue
			}
			path := fmt.Sprintf("request.contents.%d.parts.%d.thoughtSignature", contentIndex, partIndex)
			var err error
			body, err = sjson.SetBytes(body, path, relayconvert.AntigravityThoughtSignatureMarker)
			if err != nil {
				return nil, fmt.Errorf("antigravity: preserve configured thoughtSignature: %w", err)
			}
		}
	}
	return body, nil
}
