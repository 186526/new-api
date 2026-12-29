// Package modelpath finds and rewrites the model a relay path names in its URL.
package modelpath

import (
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/gin-gonic/gin"
)

const (
	geminiModelsPrefix = "/v1beta/models/"
	openAIModelsPrefix = "/v1/models/"
	enginesPrefix      = "/v1/engines/"
)

// ModelPath answers the model a relay path names and the half-open range it
// occupies. The Gemini native routes name it before the action
// (/v1beta/models/{model}:{action}), the Gemini compatible routes name it after
// the action (/v1/models/{model}:{action}), and the legacy engines routes name
// it as a path segment. /v1beta/openai names no model.
func ModelPath(path string) (model string, start, end int, ok bool) {
	if strings.HasPrefix(path, "/pg/v1beta/models/") {
		model, start, end, ok = ModelPath(path[len("/pg"):])
		return model, start + len("/pg"), end + len("/pg"), ok
	}
	switch {
	case strings.HasPrefix(path, geminiModelsPrefix):
		start = len(geminiModelsPrefix)
		end = GeminiActionIndex(path[start:])
		if end < 0 {
			end = len(path) - start
		}
		end += start
	case strings.HasPrefix(path, openAIModelsPrefix):
		start = len(openAIModelsPrefix)
		end = GeminiActionIndex(path[start:])
		if end < 0 {
			return "", 0, 0, false
		}
		end += start
	case strings.HasPrefix(path, enginesPrefix):
		start = len(enginesPrefix)
		next := strings.IndexByte(path[start:], '/')
		if next <= 0 || next == len(path)-start-1 {
			return "", 0, 0, false
		}
		end = start + next
	default:
		return "", 0, 0, false
	}
	model = path[start:end]
	if model == "" {
		return "", 0, 0, false
	}
	return model, start, end, true
}

// Apply replaces the model in the request path when the request Hook rewrote
// it. The distributor reads the rewritten name from the context, so without
// this the Gemini native route would still relay the model the client asked
// for. It answers true when the path changed.
func Apply(c *gin.Context) bool {
	requested := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	if requested == "" || c.Request == nil || c.Request.URL == nil {
		return false
	}
	model, start, end, ok := ModelPath(c.Request.URL.Path)
	if !ok || model == requested {
		return false
	}
	path := c.Request.URL.Path
	prefix := path[:start]
	path = prefix + requested + path[end:]
	c.Request.URL.Path = path
	c.Request.URL.RawPath = ""
	for index := range c.Params {
		switch c.Params[index].Key {
		case "model":
			c.Params[index].Value = requested
		case "path":
			c.Params[index].Value = "/" + path[strings.LastIndexByte(prefix, '/')+1:]
		}
	}
	return true
}

// RewriteGeminiPath is Apply as a Gin handler for the /v1beta group, whose
// controller reads the model from the request path after the distributor runs.
func RewriteGeminiPath(c *gin.Context) {
	Apply(c)
}

// GeminiActionIndex preserves colons that are part of an upstream model ID.
func GeminiActionIndex(path string) int {
	path, _, _ = strings.Cut(path, "?")
	index := strings.LastIndexByte(path, ':')
	if index < 0 {
		return -1
	}
	switch path[index+1:] {
	case "generateContent", "streamGenerateContent", "predict", "predictLongRunning", "embedContent", "batchEmbedContents", "countTokens", "cachedContents", "batchGenerateContent", "generateText", "embedText":
		return index
	}
	return -1
}
