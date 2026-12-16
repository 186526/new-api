package dto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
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

type GeminiThinkingConfig struct {
	IncludeThoughts *bool `json:"includeThoughts,omitempty"`
	ThinkingBudget  *int  `json:"thinkingBudget,omitempty"`
	// TODO Conflict with thinkingbudget.
	ThinkingLevel          string `json:"thinkingLevel,omitempty"`
	IncludeRawThoughts     *bool  `json:"-"`
	EnableThinking         *bool  `json:"-"`
	PrefixMismatchBehavior string `json:"-"`
}

// UnmarshalJSON allows GeminiThinkingConfig to accept both snake_case and camelCase fields.
func (c *GeminiThinkingConfig) UnmarshalJSON(data []byte) error {
	type Alias GeminiThinkingConfig
	var aux struct {
		Alias
		IncludeThoughtsSnake        *bool   `json:"include_thoughts"`
		ThinkingBudgetSnake         *int    `json:"thinking_budget"`
		ThinkingLevelSnake          string  `json:"thinking_level"`
		IncludeRawThoughts          *bool   `json:"includeRawThoughts"`
		IncludeRawThoughtsSnake     *bool   `json:"include_raw_thoughts"`
		EnableThinking              *bool   `json:"enableThinking"`
		EnableThinkingSnake         *bool   `json:"enable_thinking"`
		PrefixMismatchBehavior      string  `json:"prefixMismatchBehavior"`
		PrefixMismatchBehaviorSnake *string `json:"prefix_mismatch_behavior"`
	}

	if err := kitutil.Unmarshal(data, &aux); err != nil {
		return err
	}

	*c = GeminiThinkingConfig(aux.Alias)

	if aux.IncludeThoughtsSnake != nil {
		c.IncludeThoughts = aux.IncludeThoughtsSnake
	}

	if aux.ThinkingBudgetSnake != nil {
		c.ThinkingBudget = aux.ThinkingBudgetSnake
	}

	if aux.ThinkingLevelSnake != "" {
		c.ThinkingLevel = aux.ThinkingLevelSnake
	}

	c.IncludeRawThoughts = aux.IncludeRawThoughts
	if aux.IncludeRawThoughtsSnake != nil {
		c.IncludeRawThoughts = aux.IncludeRawThoughtsSnake
	}
	c.EnableThinking = aux.EnableThinking
	if aux.EnableThinkingSnake != nil {
		c.EnableThinking = aux.EnableThinkingSnake
	}
	c.PrefixMismatchBehavior = aux.PrefixMismatchBehavior
	if aux.PrefixMismatchBehaviorSnake != nil {
		c.PrefixMismatchBehavior = *aux.PrefixMismatchBehaviorSnake
	}

	return nil
}

func (c *GeminiThinkingConfig) SetThinkingBudget(budget int) {
	c.ThinkingBudget = &budget
}

type GeminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

func (d *GeminiInlineData) ToFileSource() types.FileSource {
	if d == nil || d.Data == "" {
		return nil
	}
	return types.NewFileSourceFromData(d.Data, d.MimeType)
}

// UnmarshalJSON custom unmarshaler for GeminiInlineData to support snake_case and camelCase for MimeType
func (g *GeminiInlineData) UnmarshalJSON(data []byte) error {
	type Alias GeminiInlineData // Use type alias to avoid recursion
	var aux struct {
		Alias
		MimeTypeSnake string `json:"mime_type"`
	}

	if err := kitutil.Unmarshal(data, &aux); err != nil {
		return err
	}

	*g = GeminiInlineData(aux.Alias) // Copy other fields if any in future

	// Prioritize snake_case if present
	if aux.MimeTypeSnake != "" {
		g.MimeType = aux.MimeTypeSnake
	} else if aux.MimeType != "" { // Fallback to camelCase from Alias
		g.MimeType = aux.MimeType
	}
	// g.Data would be populated by aux.Alias.Data
	return nil
}

type FunctionCall struct {
	// ID is optional in the Gemini protocol and identifies the matching function response.
	ID           string             `json:"id,omitempty"`
	FunctionName string             `json:"name"`
	Arguments    any                `json:"args"`
	PartialArgs  []GeminiPartialArg `json:"partialArgs,omitempty"`
	WillContinue *bool              `json:"willContinue,omitempty"`
}

type GeminiPartialArg struct {
	JSONPath     string          `json:"jsonPath"`
	NumberValue  *float64        `json:"numberValue,omitempty"`
	StringValue  *string         `json:"stringValue,omitempty"`
	BoolValue    *bool           `json:"boolValue,omitempty"`
	NullValue    json.RawMessage `json:"nullValue,omitempty"`
	WillContinue *bool           `json:"willContinue,omitempty"`
}

type GeminiFunctionResponse struct {
	Name         string          `json:"name"`
	Response     map[string]any  `json:"response"`
	WillContinue json.RawMessage `json:"willContinue,omitempty"`
	Scheduling   json.RawMessage `json:"scheduling,omitempty"`
	Parts        json.RawMessage `json:"parts,omitempty"`
	ID           json.RawMessage `json:"id,omitempty"`
}

type GeminiPartExecutableCode struct {
	Language string `json:"language,omitempty"`
	Code     string `json:"code,omitempty"`
}

type GeminiPartCodeExecutionResult struct {
	Outcome string `json:"outcome,omitempty"`
	Output  string `json:"output,omitempty"`
}

type GeminiFileData struct {
	MimeType string `json:"mimeType,omitempty"`
	FileUri  string `json:"fileUri,omitempty"`
}

type GeminiPart struct {
	Text             string                  `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	InlineData       *GeminiInlineData       `json:"inlineData,omitempty"`
	FunctionCall     *FunctionCall           `json:"functionCall,omitempty"`
	ThoughtSignature json.RawMessage         `json:"thoughtSignature,omitempty"`
	FunctionResponse *GeminiFunctionResponse `json:"functionResponse,omitempty"`
	// Optional. Media resolution for the input media.
	MediaResolution     json.RawMessage                `json:"mediaResolution,omitempty"`
	MediaProcessing     json.RawMessage                `json:"mediaProcessing,omitempty"`
	VideoMetadata       json.RawMessage                `json:"videoMetadata,omitempty"`
	FileData            *GeminiFileData                `json:"fileData,omitempty"`
	ExecutableCode      *GeminiPartExecutableCode      `json:"executableCode,omitempty"`
	CodeExecutionResult *GeminiPartCodeExecutionResult `json:"codeExecutionResult,omitempty"`
}

// UnmarshalJSON accepts snake_case aliases for inline data and media processing.
func (p *GeminiPart) UnmarshalJSON(data []byte) error {
	// Alias to avoid recursion during unmarshalling
	type Alias GeminiPart
	var aux struct {
		Alias
		InlineDataSnake      *GeminiInlineData `json:"inline_data,omitempty"`
		MediaProcessingSnake json.RawMessage   `json:"media_processing,omitempty"`
	}

	if err := kitutil.Unmarshal(data, &aux); err != nil {
		return err
	}

	// Assign fields from alias
	*p = GeminiPart(aux.Alias)

	// Prioritize snake_case for InlineData if present
	if aux.InlineDataSnake != nil {
		p.InlineData = aux.InlineDataSnake
	} else if aux.InlineData != nil { // Fallback to camelCase from Alias
		p.InlineData = aux.InlineData
	}
	if aux.MediaProcessingSnake != nil {
		p.MediaProcessing = aux.MediaProcessingSnake
	}
	// Other fields like Text, FunctionCall etc. are already populated via aux.Alias

	return nil
}

type GeminiChatContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []GeminiPart `json:"parts"`
}

type GeminiChatSafetySettings struct {
	Category  string `json:"category"`
	Threshold string `json:"threshold"`
}

type GeminiChatTool struct {
	GoogleSearch          any             `json:"googleSearch,omitempty"`
	GoogleSearchRetrieval any             `json:"googleSearchRetrieval,omitempty"`
	GoogleMaps            json.RawMessage `json:"googleMaps,omitempty"`
	EnterpriseWebSearch   json.RawMessage `json:"enterpriseWebSearch,omitempty"`
	CodeExecution         any             `json:"codeExecution,omitempty"`
	FunctionDeclarations  any             `json:"functionDeclarations,omitempty"`
	URLContext            any             `json:"urlContext,omitempty"`
	FileSearch            json.RawMessage `json:"fileSearch,omitempty"`
	ComputerUse           json.RawMessage `json:"computerUse,omitempty"`
	Retrieval             json.RawMessage `json:"retrieval,omitempty"`
}

type GeminiChatGenerationConfig struct {
	Temperature                *float64              `json:"temperature,omitempty"`
	TopP                       *float64              `json:"topP,omitempty"`
	TopK                       *float64              `json:"topK,omitempty"`
	MaxOutputTokens            *uint                 `json:"maxOutputTokens,omitempty"`
	CandidateCount             *int                  `json:"candidateCount,omitempty"`
	StopSequences              []string              `json:"stopSequences,omitempty"`
	ResponseMimeType           string                `json:"responseMimeType,omitempty"`
	ResponseSchema             any                   `json:"responseSchema,omitempty"`
	RawResponseSchema          json.RawMessage       `json:"-"`
	ResponseJsonSchema         json.RawMessage       `json:"responseJsonSchema,omitempty"`
	PresencePenalty            *float32              `json:"presencePenalty,omitempty"`
	FrequencyPenalty           *float32              `json:"frequencyPenalty,omitempty"`
	ResponseLogprobs           *bool                 `json:"responseLogprobs,omitempty"`
	Logprobs                   *int32                `json:"logprobs,omitempty"`
	EnableEnhancedCivicAnswers *bool                 `json:"enableEnhancedCivicAnswers,omitempty"`
	MediaResolution            MediaResolution       `json:"mediaResolution,omitempty"`
	MediaProcessing            json.RawMessage       `json:"mediaProcessing,omitempty"`
	Seed                       *int64                `json:"seed,omitempty"`
	ResponseModalities         []string              `json:"responseModalities,omitempty"`
	ThinkingConfig             *GeminiThinkingConfig `json:"thinkingConfig,omitempty"`
	SpeechConfig               json.RawMessage       `json:"speechConfig,omitempty"` // RawMessage to allow flexible speech config
	ImageConfig                json.RawMessage       `json:"imageConfig,omitempty"`  // RawMessage to allow flexible image config
}

// UnmarshalJSON allows GeminiChatGenerationConfig to accept both snake_case and camelCase fields.
func (c *GeminiChatGenerationConfig) UnmarshalJSON(data []byte) error {
	type Alias GeminiChatGenerationConfig
	var aux struct {
		Alias
		TopPSnake                       *float64              `json:"top_p,omitempty"`
		TopKSnake                       *float64              `json:"top_k,omitempty"`
		MaxOutputTokensSnake            *uint                 `json:"max_output_tokens,omitempty"`
		CandidateCountSnake             *int                  `json:"candidate_count,omitempty"`
		StopSequencesSnake              []string              `json:"stop_sequences,omitempty"`
		ResponseMimeTypeSnake           string                `json:"response_mime_type,omitempty"`
		ResponseSchemaSnake             any                   `json:"response_schema,omitempty"`
		ResponseJsonSchemaSnake         json.RawMessage       `json:"response_json_schema,omitempty"`
		PresencePenaltySnake            *float32              `json:"presence_penalty,omitempty"`
		FrequencyPenaltySnake           *float32              `json:"frequency_penalty,omitempty"`
		ResponseLogprobsSnake           *bool                 `json:"response_logprobs,omitempty"`
		EnableEnhancedCivicAnswersSnake *bool                 `json:"enable_enhanced_civic_answers,omitempty"`
		MediaResolutionSnake            MediaResolution       `json:"media_resolution,omitempty"`
		MediaProcessingSnake            json.RawMessage       `json:"media_processing,omitempty"`
		ResponseModalitiesSnake         []string              `json:"response_modalities,omitempty"`
		ThinkingConfigSnake             *GeminiThinkingConfig `json:"thinking_config,omitempty"`
		SpeechConfigSnake               json.RawMessage       `json:"speech_config,omitempty"`
		ImageConfigSnake                json.RawMessage       `json:"image_config,omitempty"`
	}

	if err := kitutil.Unmarshal(data, &aux); err != nil {
		return err
	}

	*c = GeminiChatGenerationConfig(aux.Alias)

	// Prioritize snake_case if present
	if aux.TopPSnake != nil {
		c.TopP = aux.TopPSnake
	}
	if aux.TopKSnake != nil {
		c.TopK = aux.TopKSnake
	}
	if aux.MaxOutputTokensSnake != nil {
		c.MaxOutputTokens = aux.MaxOutputTokensSnake
	}
	if aux.CandidateCountSnake != nil {
		c.CandidateCount = aux.CandidateCountSnake
	}
	if len(aux.StopSequencesSnake) > 0 {
		c.StopSequences = aux.StopSequencesSnake
	}
	if aux.ResponseMimeTypeSnake != "" {
		c.ResponseMimeType = aux.ResponseMimeTypeSnake
	}
	if aux.ResponseSchemaSnake != nil {
		c.ResponseSchema = aux.ResponseSchemaSnake
	}
	if c.ResponseSchema != nil {
		var raw struct {
			Camel json.RawMessage `json:"responseSchema"`
			Snake json.RawMessage `json:"response_schema"`
		}
		if err := kitutil.Unmarshal(data, &raw); err != nil {
			return err
		}
		c.RawResponseSchema = raw.Camel
		if aux.ResponseSchemaSnake != nil {
			c.RawResponseSchema = raw.Snake
		}
	}
	if len(aux.ResponseJsonSchemaSnake) > 0 {
		c.ResponseJsonSchema = aux.ResponseJsonSchemaSnake
	}
	if aux.PresencePenaltySnake != nil {
		c.PresencePenalty = aux.PresencePenaltySnake
	}
	if aux.FrequencyPenaltySnake != nil {
		c.FrequencyPenalty = aux.FrequencyPenaltySnake
	}
	if aux.ResponseLogprobsSnake != nil {
		c.ResponseLogprobs = aux.ResponseLogprobsSnake
	}
	if aux.EnableEnhancedCivicAnswersSnake != nil {
		c.EnableEnhancedCivicAnswers = aux.EnableEnhancedCivicAnswersSnake
	}
	if aux.MediaResolutionSnake != "" {
		c.MediaResolution = aux.MediaResolutionSnake
	}
	if aux.MediaProcessingSnake != nil {
		c.MediaProcessing = aux.MediaProcessingSnake
	}
	if len(aux.ResponseModalitiesSnake) > 0 {
		c.ResponseModalities = aux.ResponseModalitiesSnake
	}
	if aux.ThinkingConfigSnake != nil {
		c.ThinkingConfig = aux.ThinkingConfigSnake
	}
	if len(aux.SpeechConfigSnake) > 0 {
		c.SpeechConfig = aux.SpeechConfigSnake
	}
	if len(aux.ImageConfigSnake) > 0 {
		c.ImageConfig = aux.ImageConfigSnake
	}

	return nil
}

// jsonSchemaTypeNames are the type names JSON Schema defines. Gemini's typed
// Schema spells the same names as an uppercase enum, and a JSON Schema
// consumer such as the Chat Completions json_schema member accepts only these.
var jsonSchemaTypeNames = []string{"object", "array", "string", "integer", "number", "boolean", "null"}

// schemaSubschemaMembers name the schema members whose value is a subschema, a
// list of subschemas, or a boolean standing for one. The walker descends into
// each of them, so a schema written against any draft keeps its types
// lowercase; additionalItems and contentSchema are the Draft-07 and 2019-09
// spellings, which a client may still send in either request member.
var schemaSubschemaMembers = []string{
	"items",
	"prefixItems",
	"additionalItems",
	"anyOf",
	"oneOf",
	"allOf",
	"not",
	"if",
	"then",
	"else",
	"contains",
	"propertyNames",
	"additionalProperties",
	"unevaluatedProperties",
	"unevaluatedItems",
	"contentSchema",
}

// schemaMapMembers name the schema members whose value maps client-chosen names
// to subschemas. Those names are not schema members, so each value is walked as
// a schema root of its own rather than as a member of this schema. dependencies
// is the Draft-07 spelling of dependentSchemas; its value may instead be a list
// of property names, which the walker copies through untouched.
var schemaMapMembers = []string{"properties", "$defs", "definitions", "patternProperties", "dependentSchemas", "dependencies"}

// NormalizeGeminiResponseSchemaTypes rewrites every type in a Gemini response
// schema to the lowercase spelling JSON Schema defines. Gemini's typed Schema
// uses an uppercase enum (OBJECT, STRING, NUMBER, INTEGER, BOOLEAN, ARRAY,
// NULL), and passing that spelling on to a JSON Schema consumer makes the
// upstream reject the request. Both members that carry a schema reach this
// function — responseJsonSchema, which holds a whole JSON Schema document, and
// responseSchema, which holds the typed subset — so the walker covers every
// place either grammar allows a subschema.
//
// The rewrite is done on the client's bytes: only the quoted type values are
// replaced and every other byte is copied through, so a number wider than a
// float64 keeps its digits and every object keeps the client's member order.
// The schema is never decoded into a value and re-encoded. A schema that needs
// no rewrite is returned as the bytes it arrived as.
func NormalizeGeminiResponseSchemaTypes(schema json.RawMessage) (json.RawMessage, error) {
	if len(schema) == 0 {
		return schema, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(schema))
	// The walker never reads a number as a value; UseNumber keeps it from being
	// parsed as a float64 on the way past.
	decoder.UseNumber()
	rewriter := schemaTypeRewriter{input: schema, decoder: decoder}
	if err := rewriter.rewriteRoot(); err != nil {
		return nil, err
	}
	if len(rewriter.replacements) == 0 {
		return schema, nil
	}
	return rewriter.apply(), nil
}

// replacement is one type value to overwrite, in input byte offsets.
type replacement struct {
	start int
	end   int
	value string
}

// schemaTypeRewriter walks the raw bytes of one schema. It reads tokens to
// learn where each value sits and records the type values that need the
// lowercase spelling, leaving every byte between them untouched.
type schemaTypeRewriter struct {
	input        json.RawMessage
	decoder      *json.Decoder
	replacements []replacement
}

// rewriteRoot consumes the whole schema and rejects trailing content, so a
// malformed request is reported here rather than reaching the upstream.
func (r *schemaTypeRewriter) rewriteRoot() error {
	token, err := r.decoder.Token()
	if err != nil {
		return fmt.Errorf("the schema is not valid JSON: %w", err)
	}
	if err := r.rewriteConsumed(token, ""); err != nil {
		return err
	}
	if _, err := r.decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("the schema is not valid JSON: unexpected data after the schema")
	}
	return nil
}

// apply rebuilds the schema from the input bytes with each type value swapped.
func (r *schemaTypeRewriter) apply() json.RawMessage {
	output := make([]byte, 0, len(r.input)+len(r.replacements)*8)
	copied := 0
	for _, entry := range r.replacements {
		output = append(output, r.input[copied:entry.start]...)
		output = append(output, entry.value...)
		copied = entry.end
	}
	return append(output, r.input[copied:]...)
}

// rewriteConsumed continues rewriting a value whose first token is already
// read. Only an object can carry a schema member, so a scalar is left alone.
func (r *schemaTypeRewriter) rewriteConsumed(token json.Token, path string) error {
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return nil
	}
	switch delimiter {
	case '{':
		return r.rewriteObjectMembers(path)
	case '[':
		for index := 0; ; index++ {
			element, err := r.decoder.Token()
			if err != nil {
				return fmt.Errorf("the schema is not valid JSON: %w", err)
			}
			if element == json.Delim(']') {
				return nil
			}
			if err := r.rewriteConsumed(element, joinSchemaPath(path, "["+strconv.Itoa(index)+"]")); err != nil {
				return err
			}
		}
	}
	return nil
}

// rewriteObjectMembers visits the members of one schema object. A member that
// holds a subschema is descended into; every other member is skipped, so the
// walker never mistakes a property name for a schema member.
func (r *schemaTypeRewriter) rewriteObjectMembers(path string) error {
	for {
		token, err := r.decoder.Token()
		if err != nil {
			return fmt.Errorf("the schema is not valid JSON: %w", err)
		}
		if token == json.Delim('}') {
			return nil
		}
		member, isString := token.(string)
		if !isString {
			return fmt.Errorf("the schema is not valid JSON: expected a member name at %s", responseSchemaPath(path))
		}
		switch {
		case member == "type":
			if err := r.rewriteTypeMember(path); err != nil {
				return err
			}
		case slices.Contains(schemaMapMembers, member):
			if err := r.rewriteSchemaMap(path, member); err != nil {
				return err
			}
		case slices.Contains(schemaSubschemaMembers, member):
			value, err := r.decoder.Token()
			if err != nil {
				return fmt.Errorf("the schema is not valid JSON: %w", err)
			}
			if err := r.rewriteConsumed(value, joinSchemaPath(path, member)); err != nil {
				return err
			}
		default:
			if err := r.skipValue(); err != nil {
				return err
			}
		}
	}
}

// rewriteSchemaMap walks the schemas behind a member whose value maps names to
// schemas. The names belong to the client, so a definition called "type" is a
// schema root rather than this schema's type member.
func (r *schemaTypeRewriter) rewriteSchemaMap(path string, member string) error {
	token, err := r.decoder.Token()
	if err != nil {
		return fmt.Errorf("the schema is not valid JSON: %w", err)
	}
	if token != json.Delim('{') {
		return r.skipConsumed(token)
	}
	for {
		token, err := r.decoder.Token()
		if err != nil {
			return fmt.Errorf("the schema is not valid JSON: %w", err)
		}
		if token == json.Delim('}') {
			return nil
		}
		name, isString := token.(string)
		if !isString {
			return fmt.Errorf("the schema is not valid JSON: expected a name at %s", responseSchemaPath(path))
		}
		value, err := r.decoder.Token()
		if err != nil {
			return fmt.Errorf("the schema is not valid JSON: %w", err)
		}
		if err := r.rewriteConsumed(value, joinSchemaPath(path, member+"."+name)); err != nil {
			return err
		}
	}
}

// rewriteTypeMember validates the type value and records the spelling to write.
func (r *schemaTypeRewriter) rewriteTypeMember(path string) error {
	start := r.decoder.InputOffset()
	token, err := r.decoder.Token()
	if err != nil {
		return fmt.Errorf("the schema is not valid JSON: %w", err)
	}
	end := r.decoder.InputOffset()

	if name, isString := token.(string); isString {
		return r.recordTypeValue(name, r.input[start:end], start, path)
	}
	if token != json.Delim('[') {
		return fmt.Errorf("the type at %s must be a string or a list of strings, got %s",
			responseSchemaPath(path), jsonTokenKind(token))
	}
	for index := 0; ; index++ {
		entryStart := r.decoder.InputOffset()
		entry, err := r.decoder.Token()
		if err != nil {
			return fmt.Errorf("the schema is not valid JSON: %w", err)
		}
		entryEnd := r.decoder.InputOffset()
		if entry == json.Delim(']') {
			return nil
		}
		name, isString := entry.(string)
		if !isString {
			return fmt.Errorf("the type at %s must be a list of strings, but entry %d is %s",
				responseSchemaPath(path), index, jsonTokenKind(entry))
		}
		if err := r.recordTypeValue(name, r.input[entryStart:entryEnd], entryStart, path); err != nil {
			return err
		}
	}
}

// recordTypeValue checks one type name and records the replacement when its
// spelling has to change. span is the raw bytes the token was read from, which
// still carry the colon or comma that preceded it.
func (r *schemaTypeRewriter) recordTypeValue(name string, span []byte, offset int64, path string) error {
	lowered := strings.ToLower(strings.TrimSpace(name))
	if !slices.Contains(jsonSchemaTypeNames, lowered) {
		return fmt.Errorf("the type at %s is %q, which is not one of %s",
			responseSchemaPath(path), name, strings.Join(jsonSchemaTypeNames, ", "))
	}
	if lowered == name {
		return nil
	}
	literalStart, literalEnd, found := stringLiteralSpan(span)
	if !found {
		return fmt.Errorf("the schema is not valid JSON: the type at %s is not a quoted string", responseSchemaPath(path))
	}
	r.replacements = append(r.replacements, replacement{
		start: int(offset) + literalStart,
		end:   int(offset) + literalEnd,
		value: `"` + lowered + `"`,
	})
	return nil
}

// stringLiteralSpan locates the quoted string inside a token's raw bytes. The
// token span starts at the colon or comma that preceded the value.
func stringLiteralSpan(span []byte) (int, int, bool) {
	for start := 0; start < len(span); start++ {
		if span[start] != '"' {
			continue
		}
		for end := start + 1; end < len(span); end++ {
			switch span[end] {
			case '\\':
				end++
			case '"':
				return start, end + 1, true
			}
		}
		return 0, 0, false
	}
	return 0, 0, false
}

// skipValue consumes a value this walker does not look inside.
func (r *schemaTypeRewriter) skipValue() error {
	token, err := r.decoder.Token()
	if err != nil {
		return fmt.Errorf("the schema is not valid JSON: %w", err)
	}
	return r.skipConsumed(token)
}

func (r *schemaTypeRewriter) skipConsumed(token json.Token) error {
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return nil
	}
	switch delimiter {
	case '{':
		for {
			key, err := r.decoder.Token()
			if err != nil {
				return fmt.Errorf("the schema is not valid JSON: %w", err)
			}
			if key == json.Delim('}') {
				return nil
			}
			if err := r.skipValue(); err != nil {
				return err
			}
		}
	case '[':
		for {
			element, err := r.decoder.Token()
			if err != nil {
				return fmt.Errorf("the schema is not valid JSON: %w", err)
			}
			if element == json.Delim(']') {
				return nil
			}
			if err := r.skipConsumed(element); err != nil {
				return err
			}
		}
	}
	return nil
}

func jsonTokenKind(token json.Token) string {
	switch typed := token.(type) {
	case string:
		return "a string"
	case json.Number:
		return "a number"
	case bool:
		return "a boolean"
	case nil:
		return "null"
	case json.Delim:
		switch typed {
		case '{':
			return "an object"
		case '[':
			return "a list"
		}
	}
	return "an unsupported value"
}

func joinSchemaPath(path string, member string) string {
	if path == "" {
		return member
	}
	return path + "." + member
}

func responseSchemaPath(path string) string {
	if path == "" {
		return "the schema root"
	}
	return path
}

type MediaResolution string

type GeminiChatCandidate struct {
	Content           GeminiChatContent        `json:"content"`
	FinishReason      *string                  `json:"finishReason"`
	ContinuationToken json.RawMessage          `json:"continuationToken,omitempty"`
	Index             int64                    `json:"index"`
	SafetyRatings     []GeminiChatSafetyRating `json:"safetyRatings"`
	GroundingMetadata *GeminiGroundingMetadata `json:"groundingMetadata,omitempty"`
}

type GeminiGroundingMetadata struct {
	WebSearchQueries             []string        `json:"webSearchQueries,omitempty"`
	ImageSearchQueries           []string        `json:"imageSearchQueries,omitempty"`
	RetrievalQueries             []string        `json:"retrievalQueries,omitempty"`
	GroundingChunks              json.RawMessage `json:"groundingChunks,omitempty"`
	GroundingSupports            json.RawMessage `json:"groundingSupports,omitempty"`
	SearchEntryPoint             json.RawMessage `json:"searchEntryPoint,omitempty"`
	RetrievalMetadata            json.RawMessage `json:"retrievalMetadata,omitempty"`
	SourceFlaggingUris           json.RawMessage `json:"sourceFlaggingUris,omitempty"`
	GoogleMapsWidgetContextToken string          `json:"googleMapsWidgetContextToken,omitempty"`
}

type GeminiChatSafetyRating struct {
	Category    string `json:"category"`
	Probability string `json:"probability"`
}

type GeminiChatPromptFeedback struct {
	SafetyRatings []GeminiChatSafetyRating `json:"safetyRatings"`
	BlockReason   *string                  `json:"blockReason,omitempty"`
}

type GeminiChatResponse struct {
	Candidates       []GeminiChatCandidate     `json:"candidates"`
	PromptFeedback   *GeminiChatPromptFeedback `json:"promptFeedback,omitempty"`
	UsageMetadata    GeminiUsageMetadata       `json:"usageMetadata"`
	HasUsageMetadata bool                      `json:"-"`
}

// UnmarshalJSON records whether Gemini returned usageMetadata while preserving
// the historical wire shape that always marshals the usageMetadata field.
//
// IMPORTANT: aux shadows GeminiChatResponse. Any field added to
// GeminiChatResponse must also be added to aux (and copied below), otherwise it
// is silently dropped during unmarshal.
func (r *GeminiChatResponse) UnmarshalJSON(data []byte) error {
	var aux struct {
		Candidates     []GeminiChatCandidate     `json:"candidates"`
		PromptFeedback *GeminiChatPromptFeedback `json:"promptFeedback,omitempty"`
		UsageMetadata  *GeminiUsageMetadata      `json:"usageMetadata"`
	}
	if err := kitutil.Unmarshal(data, &aux); err != nil {
		return err
	}
	r.Candidates = aux.Candidates
	r.PromptFeedback = aux.PromptFeedback
	r.HasUsageMetadata = aux.UsageMetadata != nil
	if aux.UsageMetadata != nil {
		r.UsageMetadata = *aux.UsageMetadata
	} else {
		r.UsageMetadata = GeminiUsageMetadata{}
	}
	return nil
}

func (r *GeminiChatResponse) GetUsageMetadata() *GeminiUsageMetadata {
	if r == nil {
		return nil
	}
	if r.HasUsageMetadata || HasGeminiUsageMetadataTokens(&r.UsageMetadata) {
		return &r.UsageMetadata
	}
	return nil
}

type GeminiUsageMetadata struct {
	PromptTokenCount           int                         `json:"promptTokenCount"`
	ToolUsePromptTokenCount    int                         `json:"toolUsePromptTokenCount"`
	CandidatesTokenCount       int                         `json:"candidatesTokenCount"`
	TotalTokenCount            int                         `json:"totalTokenCount"`
	ThoughtsTokenCount         int                         `json:"thoughtsTokenCount"`
	CachedContentTokenCount    int                         `json:"cachedContentTokenCount"`
	PromptTokensDetails        []GeminiPromptTokensDetails `json:"promptTokensDetails"`
	ToolUsePromptTokensDetails []GeminiPromptTokensDetails `json:"toolUsePromptTokensDetails"`
	CandidatesTokensDetails    []GeminiPromptTokensDetails `json:"candidatesTokensDetails"`
	BillingUsage               *BillingUsage               `json:"billing_usage,omitempty"`
}

type GeminiPromptTokensDetails struct {
	Modality   string `json:"modality"`
	TokenCount int    `json:"tokenCount"`
}

// Imagen related structs
type GeminiImageRequest struct {
	Instances  []GeminiImageInstance `json:"instances"`
	Parameters GeminiImageParameters `json:"parameters"`
}

type GeminiImageInstance struct {
	Prompt string `json:"prompt"`
}

type GeminiImageParameters struct {
	SampleCount      int    `json:"sampleCount,omitempty"`
	AspectRatio      string `json:"aspectRatio,omitempty"`
	PersonGeneration string `json:"personGeneration,omitempty"`
	ImageSize        string `json:"imageSize,omitempty"`
}

type GeminiImageResponse struct {
	Predictions []GeminiImagePrediction `json:"predictions"`
}

type GeminiImagePrediction struct {
	MimeType           string `json:"mimeType"`
	BytesBase64Encoded string `json:"bytesBase64Encoded"`
	RaiFilteredReason  string `json:"raiFilteredReason,omitempty"`
	SafetyAttributes   any    `json:"safetyAttributes,omitempty"`
}

// Embedding related structs
type GeminiEmbeddingRequest struct {
	Model                string            `json:"model,omitempty"`
	Content              GeminiChatContent `json:"content"`
	TaskType             string            `json:"taskType,omitempty"`
	Title                string            `json:"title,omitempty"`
	OutputDimensionality int               `json:"outputDimensionality,omitempty"`
}

func (r *GeminiEmbeddingRequest) IsStream(c *http.Request) bool {
	// Gemini embedding requests are not streamed
	return false
}

func (r *GeminiEmbeddingRequest) GetTokenCountMeta() *types.TokenCountMeta {
	var inputTexts []string
	for _, part := range r.Content.Parts {
		if part.Text != "" {
			inputTexts = append(inputTexts, part.Text)
		}
	}
	inputText := strings.Join(inputTexts, "\n")
	return &types.TokenCountMeta{
		CombineText: inputText,
	}
}

func (r *GeminiEmbeddingRequest) SetModelName(modelName string) {
	if modelName != "" {
		r.Model = modelName
	}
}

type GeminiBatchEmbeddingRequest struct {
	Requests []*GeminiEmbeddingRequest `json:"requests"`
}

func (r *GeminiBatchEmbeddingRequest) IsStream(c *http.Request) bool {
	// Gemini batch embedding requests are not streamed
	return false
}

func (r *GeminiBatchEmbeddingRequest) GetTokenCountMeta() *types.TokenCountMeta {
	var inputTexts []string
	for _, request := range r.Requests {
		meta := request.GetTokenCountMeta()
		if meta != nil && meta.CombineText != "" {
			inputTexts = append(inputTexts, meta.CombineText)
		}
	}
	inputText := strings.Join(inputTexts, "\n")
	return &types.TokenCountMeta{
		CombineText: inputText,
	}
}

func (r *GeminiBatchEmbeddingRequest) SetModelName(modelName string) {
	if modelName != "" {
		for _, req := range r.Requests {
			req.SetModelName(modelName)
		}
	}
}

type GeminiEmbeddingResponse struct {
	Embedding     ContentEmbedding              `json:"embedding"`
	UsageMetadata *GeminiEmbeddingUsageMetadata `json:"usageMetadata,omitempty"`
}

type GeminiBatchEmbeddingResponse struct {
	Embeddings    []*ContentEmbedding           `json:"embeddings"`
	UsageMetadata *GeminiEmbeddingUsageMetadata `json:"usageMetadata,omitempty"`
}

type GeminiEmbeddingUsageMetadata struct {
	PromptTokenCount   int                         `json:"promptTokenCount"`
	PromptTokenDetails []GeminiPromptTokensDetails `json:"promptTokenDetails,omitempty"`
}

func (m *GeminiEmbeddingUsageMetadata) GeminiUsageMetadata() *GeminiUsageMetadata {
	if m == nil || m.PromptTokenCount <= 0 {
		return nil
	}
	return &GeminiUsageMetadata{
		PromptTokenCount:    m.PromptTokenCount,
		TotalTokenCount:     m.PromptTokenCount,
		PromptTokensDetails: m.PromptTokenDetails,
	}
}

type ContentEmbedding struct {
	Values []float64 `json:"values"`
}
