package ir

import (
	"strings"

	"github.com/186526/new-api/relaykit/types"
)

var routes = map[string]Route{
	"/chat/completions":           {Conversation, "generate", string(types.RelayFormatOpenAI)},
	"/completions":                {Conversation, "complete", string(types.RelayFormatOpenAI)},
	"/edits":                      {Conversation, "edit", string(types.RelayFormatOpenAI)},
	"/responses":                  {Conversation, "generate", types.RelayFormatOpenAIResponses},
	"/responses/compact":          {Conversation, "compact", types.RelayFormatOpenAIResponsesCompaction},
	"/messages":                   {Conversation, "generate", types.RelayFormatClaude},
	"/images/generations":         {Image, "generate", types.RelayFormatOpenAIImage},
	"/images/edits":               {Image, "edit", types.RelayFormatOpenAIImage},
	"/audio/speech":               {Audio, "speech", types.RelayFormatOpenAIAudio},
	"/audio/transcriptions":       {Audio, "transcribe", types.RelayFormatOpenAIAudio},
	"/audio/translations":         {Audio, "translate", types.RelayFormatOpenAIAudio},
	"/embeddings":                 {Embedding, "embed", types.RelayFormatEmbedding},
	"/rerank":                     {Rerank, "rerank", types.RelayFormatRerank},
	"/moderations":                {Moderation, "moderate", string(types.RelayFormatOpenAI)},
	"/realtime":                   {Realtime, "session", types.RelayFormatOpenAIRealtime},
	"/realtime/translations":      {Realtime, "translate", types.RelayFormatOpenAIRealtime},
	"/video/generations":          {Task, "submit", types.RelayFormatTask},
	"/videos":                     {Task, "submit", types.RelayFormatTask},
	"/batches":                    {Task, "submit", types.RelayFormatTask},
	"/systemone":                  {Decision, "classify", types.RelayFormatSystemOne},
	"/systemone/v1/systemone":     {Decision, "classify", types.RelayFormatSystemOne},
	"/tools/search":               {Tool, "search", types.RelayFormatDeepSeekTools},
	"/tools/fetch":                {Tool, "fetch", types.RelayFormatDeepSeekTools},
	"/tools/safeguard":            {Tool, "safeguard", "safeguard"},
	"/moonshot.service/v1/search": {Tool, "search", types.RelayFormatMoonshotService},
	"/moonshot.service/v1/fetch":  {Tool, "fetch", types.RelayFormatMoonshotService},
	"/mcp":                        {Tool, "call", "mcp"},
	"/alpha/search":               {Tool, "search", types.RelayFormatOpenAIAlphaSearch},
}

// RouteForPath leaves unknown endpoints unclassified. In particular, a
// wildcard Gemini route also serves embedding methods.
func RouteForPath(path string) Route {
	path, _, _ = strings.Cut(path, "?")
	path = strings.TrimSuffix(path, "/")
	path = strings.TrimPrefix(path, "/pg/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	switch path {
	case "/v1/decisions", "/decisions":
		return Route{Decision, "classify", types.RelayFormatOpenAIDecisions}
	case "/v1beta/decisions":
		return Route{Decision, "classify", types.RelayFormatGeminiDecisions}
	}
	for _, prefix := range []string{"/v1beta/openai/", "/v1/", "/v1beta/"} {
		if strings.HasPrefix(path, prefix) {
			path = path[len(prefix)-1:]
			break
		}
	}
	switch {
	case strings.HasPrefix(path, "/models/"):
		_, operation, _ := strings.Cut(path, ":")
		switch operation {
		case "generateContent", "streamGenerateContent":
			return Route{Conversation, "generate", types.RelayFormatGemini}
		case "embedContent", "batchEmbedContents":
			return Route{Embedding, "embed", types.RelayFormatGemini}
		}
	case strings.HasPrefix(path, "/engines/") && strings.HasSuffix(path, "/embeddings"):
		return routes["/embeddings"]
	case strings.HasPrefix(path, "/tasks/"):
		if strings.Contains(path, "/artifacts") {
			return Route{Task, "retrieve", types.RelayFormatTask}
		}
		return Route{Task, "submit", types.RelayFormatTask}
	case strings.HasPrefix(path, "/videos/"), strings.HasPrefix(path, "/video/generations/"), strings.HasPrefix(path, "/batches/"):
		return Route{Task, "retrieve", types.RelayFormatTask}
	case strings.HasPrefix(path, "/mj/") || strings.Contains(path, "/mj/"):
		if strings.Contains(path, "/task/") {
			return Route{Task, "retrieve", types.RelayFormatMjProxy}
		}
		return Route{Task, "submit", types.RelayFormatMjProxy}
	}
	return routes[path]
}

func ModelFromPath(path string) string {
	_, suffix, found := strings.Cut(path, "/models/")
	model, _, method := strings.Cut(suffix, ":")
	if !found || !method {
		return ""
	}
	return model
}
