package constant

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPlaygroundAPIPathMapsEveryConsoleNamespace(t *testing.T) {
	cases := map[string]string{
		"/pg/responses": "/v1/responses",
		"/pg/messages":  "/v1/messages",
		"/pg/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse": "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse",
		"/pg/chat/completions":           "/v1/chat/completions",
		"/pg/chat/completions?trace=1":   "/v1/chat/completions?trace=1",
		"/pg/tools/search":               "/v1/tools/search",
		"/pg/tools/fetch":                "/v1/tools/fetch",
		"/pg/alpha/search":               "/v1/alpha/search",
		"/pg/moonshot.service/v1/search": "/moonshot.service/v1/search",
		"/pg/moonshot.service/v1/fetch":  "/moonshot.service/v1/fetch",
		"/pg/systemone/v1/models":        "/systemone/v1/models",
		"/pg/systemone/v1/systemone":     "/systemone/v1/systemone",
		"/pg/v1/embeddings":              "/v1/embeddings",
		"/v1/chat/completions":           "/v1/chat/completions",
		"/moonshot.service/v1/search":    "/moonshot.service/v1/search",
		"/systemone/v1/systemone":        "/systemone/v1/systemone",
		"/pgx/chat/completions":          "/pgx/chat/completions",
		"/api/status":                    "/api/status",
		"":                               "",
		"/pg":                            "/",
	}
	for input, expected := range cases {
		assert.Equal(t, expected, PlaygroundAPIPath(input), input)
	}
}

// The gateway reaches its own handlers through these helpers, so a console path
// must answer exactly like the API path it relays to.
func TestPlaygroundPathsAnswerLikeTheirAPIPath(t *testing.T) {
	for consolePath, apiPath := range map[string]string{
		"/pg/chat/completions":           "/v1/chat/completions",
		"/pg/tools/search":               "/v1/tools/search",
		"/pg/tools/fetch":                "/v1/tools/fetch",
		"/pg/alpha/search":               "/v1/alpha/search",
		"/pg/moonshot.service/v1/search": "/moonshot.service/v1/search",
		"/pg/moonshot.service/v1/fetch":  "/moonshot.service/v1/fetch",
		"/pg/systemone/v1/systemone":     "/systemone/v1/systemone",
	} {
		assert.Equal(t, Path2RelayMode(apiPath), Path2RelayMode(consolePath), consolePath)
		assert.Equal(t, IsSystemOnePath(apiPath), IsSystemOnePath(consolePath), consolePath)
	}
}

func TestConsolePlaygroundPathsResolveTheirRelayMode(t *testing.T) {
	cases := map[string]int{
		"/pg/chat/completions":           RelayModeChatCompletions,
		"/pg/tools/search":               RelayModeToolsSearch,
		"/pg/tools/fetch":                RelayModeToolsFetch,
		"/pg/alpha/search":               RelayModeAlphaSearch,
		"/pg/moonshot.service/v1/search": RelayModeMoonshotSearch,
		"/pg/moonshot.service/v1/fetch":  RelayModeMoonshotFetch,
		"/pg/systemone/v1/systemone":     RelayModeSystemOne,
	}
	for path, expected := range cases {
		assert.Equal(t, expected, Path2RelayMode(path), path)
	}
}

func TestIsSystemOnePathAcceptsTheConsoleNamespace(t *testing.T) {
	assert.True(t, IsSystemOnePath("/pg/systemone/v1/systemone"))
	assert.True(t, IsSystemOnePath("/pg/systemone/v1/models"))
	assert.False(t, IsSystemOnePath("/pg/chat/completions"))
}
