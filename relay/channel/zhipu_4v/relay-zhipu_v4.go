package zhipu_4v

import (
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// stripDataURLPrefix removes the "data:image/...;base64," prefix GLM does not
// accept. It reports whether it changed the URL, because GetImageMedia builds a
// fresh MessageImageUrl for a map-shaped image_url and the caller has to write
// the result back into its own slice.
func stripDataURLPrefix(media dto.MediaContent) (dto.MediaContent, bool) {
	imageUrl := media.GetImageMedia()
	if imageUrl == nil {
		return media, false
	}
	if !strings.HasPrefix(imageUrl.Url, "data:image/") {
		return media, false
	}
	if idx := strings.Index(imageUrl.Url, ","); idx != -1 {
		imageUrl.Url = imageUrl.Url[idx+1:]
		media.ImageUrl = imageUrl
		return media, true
	}
	return media, false
}

func requestOpenAI2Zhipu(request dto.GeneralOpenAIRequest) *dto.GeneralOpenAIRequest {
	messages := make([]dto.Message, 0, len(request.Messages))
	for _, message := range request.Messages {
		if !message.IsStringContent() {
			mediaMessages := message.ParseContent()
			for j, mediaMessage := range mediaMessages {
				if mediaMessage.Type != dto.ContentTypeImageURL {
					continue
				}
				mediaMessage, changed := stripDataURLPrefix(mediaMessage)
				// GetImageMedia builds a fresh value for a map-shaped image_url,
				// so the stripped URL has to be written back into the slice.
				if changed {
					mediaMessages[j] = mediaMessage
				}
			}
			message.SetMediaContent(mediaMessages)
		}
		messages = append(messages, message)
	}
	out := &dto.GeneralOpenAIRequest{
		Model:           request.Model,
		Stream:          request.Stream,
		Messages:        messages,
		Temperature:     request.Temperature,
		TopP:            request.TopP,
		Stop:            stopSequences(request.Stop),
		Tools:           request.Tools,
		ToolChoice:      request.ToolChoice,
		THINKING:        request.THINKING,
		ReasoningEffort: request.ReasoningEffort,
	}
	if request.MaxTokens != nil || request.MaxCompletionTokens != nil {
		maxTokens := request.GetMaxTokens()
		out.MaxTokens = &maxTokens
	}
	return out
}

// stopSequences narrows the polymorphic Chat stop member to the string list
// GLM accepts. A body read from JSON yields []any, which the old type switch
// dropped entirely.
func stopSequences(stop any) []string {
	switch value := stop.(type) {
	case string:
		return []string{value}
	case []string:
		return value
	case []any:
		sequences := make([]string, 0, len(value))
		for _, item := range value {
			if sequence, ok := item.(string); ok {
				sequences = append(sequences, sequence)
			}
		}
		return sequences
	}
	return nil
}
