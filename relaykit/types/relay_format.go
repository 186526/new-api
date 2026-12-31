package types

type RelayFormat string

const (
	RelayFormatOpenAI                    RelayFormat = "openai"
	RelayFormatClaude                                = "claude"
	RelayFormatGemini                                = "gemini"
	RelayFormatOpenAIResponses                       = "openai_responses"
	RelayFormatOpenAIResponsesCompaction             = "openai_responses_compaction"
	RelayFormatOpenAIAlphaSearch                     = "openai_alpha_search"
	RelayFormatDeepSeekTools                         = "deepseek_tools"
	RelayFormatOpenAIAudio                           = "openai_audio"
	RelayFormatOpenAIImage                           = "openai_image"
	RelayFormatOpenAIRealtime                        = "openai_realtime"
	RelayFormatRerank                                = "rerank"
	RelayFormatEmbedding                             = "embedding"
	RelayFormatOpenAIDecisions                       = "openai_decisions"
	RelayFormatGeminiDecisions                       = "gemini_decisions"
	RelayFormatSystemOne                             = "systemone"
	RelayFormatMoonshotService                       = "moonshot_service"

	RelayFormatTask    = "task"
	RelayFormatMjProxy = "mj_proxy"
)
