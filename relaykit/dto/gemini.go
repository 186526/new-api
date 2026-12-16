package dto

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type GeminiChatRequest struct {
	Requests           []GeminiChatRequest        `json:"requests,omitempty"` // For batch requests
	Contents           []GeminiChatContent        `json:"contents"`
	SafetySettings     []GeminiChatSafetySettings `json:"safetySettings,omitempty"`
	GenerationConfig   GeminiChatGenerationConfig `json:"generationConfig"`
	Tools              json.RawMessage            `json:"tools,omitempty"`
	RawToolSchemas     []GeminiRawToolSchema      `json:"-"`
	ToolConfig         *ToolConfig                `json:"toolConfig,omitempty"`
	SystemInstructions *GeminiChatContent         `json:"systemInstruction,omitempty"`
	CachedContent      string                     `json:"cachedContent,omitempty"`
	ContinuationToken  json.RawMessage            `json:"continuationToken,omitempty"`
}

type GeminiRawToolSchema struct {
	ToolIndex        int
	DeclarationIndex int
	Parameters       json.RawMessage
}

// UnmarshalJSON allows GeminiChatRequest to accept both snake_case and camelCase fields.
func (r *GeminiChatRequest) UnmarshalJSON(data []byte) error {
	type Alias GeminiChatRequest
	var aux struct {
		Alias
		SystemInstructionSnake *GeminiChatContent `json:"system_instruction,omitempty"`
		ContinuationTokenSnake json.RawMessage    `json:"continuation_token,omitempty"`
	}

	if err := kitutil.Unmarshal(data, &aux); err != nil {
		return err
	}

	*r = GeminiChatRequest(aux.Alias)

	if aux.SystemInstructionSnake != nil {
		r.SystemInstructions = aux.SystemInstructionSnake
	}
	if aux.ContinuationTokenSnake != nil {
		r.ContinuationToken = aux.ContinuationTokenSnake
	}

	return nil
}

type ToolConfig struct {
	FunctionCallingConfig            *FunctionCallingConfig `json:"functionCallingConfig,omitempty"`
	RetrievalConfig                  *RetrievalConfig       `json:"retrievalConfig,omitempty"`
	IncludeServerSideToolInvocations *bool                  `json:"includeServerSideToolInvocations,omitempty"`
}

type FunctionCallingConfig struct {
	Mode                        FunctionCallingConfigMode `json:"mode,omitempty"`
	AllowedFunctionNames        []string                  `json:"allowedFunctionNames,omitempty"`
	StreamFunctionCallArguments *bool                     `json:"streamFunctionCallArguments,omitempty"`
}

type FunctionCallingConfigMode string

type RetrievalConfig struct {
	LatLng       *LatLng `json:"latLng,omitempty"`
	LanguageCode string  `json:"languageCode,omitempty"`
}

type LatLng struct {
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
}

func (r *GeminiChatRequest) GetTokenCountMeta() *types.TokenCountMeta {
	var files []*types.FileMeta = make([]*types.FileMeta, 0)

	var maxTokens int

	if r.GenerationConfig.MaxOutputTokens != nil && *r.GenerationConfig.MaxOutputTokens > 0 {
		maxTokens = int(*r.GenerationConfig.MaxOutputTokens)
	}

	var inputTexts []string
	if r.SystemInstructions != nil {
		for _, part := range r.SystemInstructions.Parts {
			if part.Text != "" {
				inputTexts = append(inputTexts, part.Text)
			}
		}
	}
	for _, content := range r.Contents {
		for _, part := range content.Parts {
			if part.Text != "" {
				inputTexts = append(inputTexts, part.Text)
			}
			// Function calls and responses replayed in agent loops are part of the prompt.
			if part.FunctionCall != nil {
				args, _ := kitutil.Marshal(part.FunctionCall.Arguments)
				inputTexts = append(inputTexts, part.FunctionCall.FunctionName, string(args))
			}
			mediaParts := []GeminiPart{part}
			if part.FunctionResponse != nil {
				inputTexts = append(inputTexts, part.FunctionResponse.Name)
				// Count tool output as the text the model reads, not JSON-escaped.
				for _, key := range slices.Sorted(maps.Keys(part.FunctionResponse.Response)) {
					if text, ok := part.FunctionResponse.Response[key].(string); ok {
						inputTexts = append(inputTexts, text)
						continue
					}
					value, _ := kitutil.Marshal(part.FunctionResponse.Response[key])
					inputTexts = append(inputTexts, string(value))
				}
				// Multimodal function responses carry media such as agent screenshots.
				var responseParts []GeminiPart
				if kitutil.Unmarshal(part.FunctionResponse.Parts, &responseParts) == nil {
					mediaParts = append(mediaParts, responseParts...)
				}
			}
			for _, media := range mediaParts {
				source := media.InlineData.ToFileSource()
				if source == nil {
					continue
				}
				mimeType := media.InlineData.MimeType
				var fileType types.FileType
				if strings.HasPrefix(mimeType, "image/") {
					fileType = types.FileTypeImage
				} else if strings.HasPrefix(mimeType, "audio/") {
					fileType = types.FileTypeAudio
				} else if strings.HasPrefix(mimeType, "video/") {
					fileType = types.FileTypeVideo
				} else {
					fileType = types.FileTypeFile
				}
				// Image cost depends on the media resolution; a part's own level
				// overrides the request-wide one.
				detail := string(r.GenerationConfig.MediaResolution)
				var partResolution struct {
					Level string `json:"level"`
				}
				if kitutil.Unmarshal(media.MediaResolution, &partResolution) == nil && partResolution.Level != "" {
					detail = partResolution.Level
				}
				files = append(files, &types.FileMeta{
					FileType: fileType,
					Source:   source,
					Detail:   detail,
				})
			}
		}
	}
	if len(r.Tools) > 0 {
		inputTexts = append(inputTexts, string(r.Tools))
	}

	inputText := strings.Join(inputTexts, "\n")
	return &types.TokenCountMeta{
		CombineText: inputText,
		Files:       files,
		MaxTokens:   maxTokens,
	}
}

func (r *GeminiChatRequest) IsStream(c *http.Request) bool {
	if c == nil {
		return false
	}
	if c.URL.Query().Get("alt") == "sse" {
		return true
	}
	// Native Gemini API uses URL action to indicate streaming:
	// /v1beta/models/{model}:streamGenerateContent
	if strings.Contains(c.URL.Path, "streamGenerateContent") {
		return true
	}
	return false
}

func (r *GeminiChatRequest) SetModelName(modelName string) {
	// GeminiChatRequest does not have a model field, so this method does nothing.
}

func (r *GeminiChatRequest) GetTools() []GeminiChatTool {
	var tools []GeminiChatTool
	if strings.HasPrefix(string(r.Tools), "[") {
		// is array
		if err := kitutil.Unmarshal(r.Tools, &tools); err != nil {
			kitutil.LogError("error_unmarshalling_tools: " + err.Error())
			return nil
		}
	} else if strings.HasPrefix(string(r.Tools), "{") {
		// is object
		singleTool := GeminiChatTool{}
		if err := kitutil.Unmarshal(r.Tools, &singleTool); err != nil {
			kitutil.LogError("error_unmarshalling_single_tool: " + err.Error())
			return nil
		}
		tools = []GeminiChatTool{singleTool}
	}
	return tools
}

func (r *GeminiChatRequest) SetTools(tools []GeminiChatTool) {
	if len(tools) == 0 {
		r.Tools = json.RawMessage("[]")
		return
	}

	// Marshal the tools to JSON
	data, err := kitutil.Marshal(tools)
	if err != nil {
		kitutil.LogError("error_marshalling_tools: " + err.Error())
		return
	}
	r.Tools = data
}
