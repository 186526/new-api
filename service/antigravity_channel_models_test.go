package service

import (
	"reflect"
	"testing"
	"time"
)

func resetAntigravityModelCatalogForTest() {
	antigravityModelCatalogMu.Lock()
	antigravityModelCatalogByChannel = map[int]*antigravityModelCatalog{}
	antigravityModelCatalogMu.Unlock()
}

func TestUsableAntigravityModelsCollapsesEffortVariants(t *testing.T) {
	raw := map[string]any{
		"gemini-4-argon-high":   map[string]any{},
		"gemini-4-argon-low":    map[string]any{},
		"gemini-4-argon-medium": map[string]any{},
		"gemini-3-flash":        map[string]any{},
		"chat_20706":            map[string]any{},
		"  ":                    map[string]any{},
	}

	want := []string{"gemini-3-flash", "gemini-4-argon"}
	models, _ := usableAntigravityModels(raw)
	if !reflect.DeepEqual(models, want) {
		t.Errorf("usableAntigravityModels = %v, want %v", models, want)
	}
}

func TestUsableAntigravityModelsDropsDisabledModels(t *testing.T) {
	raw := map[string]any{
		"gemini-4-carbon-disabled": map[string]any{"displayName": "Gemini 4 Carbon", "disabled": true},
		"gemini-4-neon-high":       map[string]any{"displayName": "Gemini 4 Neon (High)"},
		"gemini-4-neon-xhigh":      map[string]any{"displayName": "Gemini 4 Neon (XHigh)", "disabled": false},
		"gemini-4-hydrogen-sonar":  map[string]any{"disabled": "false"},
		"claude-opus-5-5-medium":   "not-an-object",
		"gemini-2.5-pro":           map[string]any{"disabled": false},
	}

	want := []string{"claude-opus-5-5", "gemini-4-hydrogen-sonar", "gemini-4-neon"}
	models, _ := usableAntigravityModels(raw)
	if !reflect.DeepEqual(models, want) {
		t.Errorf("usableAntigravityModels = %v, want %v", models, want)
	}
}

func TestUsableAntigravityModelsKeepsClientModelEnumName(t *testing.T) {
	raw := map[string]any{
		"gemini-4-neon-high": map[string]any{"client_model_enum_name": "MODEL_PLACEHOLDER_M532"},
		"gemini-4-neon-low":  map[string]any{"clientModelEnumName": " MODEL_PLACEHOLDER_M534 "},
		"gemini-4-argon-high": map[string]any{
			"client_model_enum_name": "",
		},
		"gemini-4-carbon-high": map[string]any{"disabled": true, "client_model_enum_name": "MODEL_PLACEHOLDER_M437"},
	}

	_, enums := usableAntigravityModels(raw)
	want := map[string]string{
		"gemini-4-neon-high": "MODEL_PLACEHOLDER_M532",
		"gemini-4-neon-low":  "MODEL_PLACEHOLDER_M534",
	}
	if !reflect.DeepEqual(enums, want) {
		t.Errorf("enums = %v, want %v", enums, want)
	}
}

func TestAntigravityModelEnumReadsCachedUpstreamValue(t *testing.T) {
	resetAntigravityModelCatalogForTest()
	t.Cleanup(resetAntigravityModelCatalogForTest)

	StoreAntigravityModelEnums(7, map[string]string{
		"gemini-4-neon-high": "MODEL_PLACEHOLDER_M532",
		"gemini-4-neon":      "MODEL_PLACEHOLDER_M465",
	})

	if got := AntigravityModelEnum(7, "gemini-4-neon-high"); got != "MODEL_PLACEHOLDER_M532" {
		t.Errorf("cached exact match = %q, want MODEL_PLACEHOLDER_M532", got)
	}
	// 上游只给基础名下发了枚举时，带档位的上游模型名要回落到基础名查询。
	if got := AntigravityModelEnum(7, "gemini-4-neon-medium"); got != "MODEL_PLACEHOLDER_M465" {
		t.Errorf("cached base-name fallback = %q, want MODEL_PLACEHOLDER_M465", got)
	}
	// 缓存按渠道 ID 键控，另一个渠道查不到。
	if got := AntigravityModelEnum(8, "gemini-4-neon-high"); got != "" {
		t.Errorf("other channel = %q, want empty", got)
	}
}

func TestAntigravityModelEnumExpires(t *testing.T) {
	resetAntigravityModelCatalogForTest()
	t.Cleanup(resetAntigravityModelCatalogForTest)

	antigravityModelCatalogMu.Lock()
	antigravityModelCatalogByChannel[7] = &antigravityModelCatalog{
		enums:     map[string]string{"gemini-4-neon-high": "MODEL_PLACEHOLDER_M532"},
		expiresAt: time.Now().Add(-time.Second),
	}
	antigravityModelCatalogMu.Unlock()

	if got := AntigravityModelEnum(7, "gemini-4-neon-high"); got != "" {
		t.Errorf("expired cache = %q, want empty", got)
	}
}

func TestAntigravityModelEnumFallsBackToHandwrittenNumber(t *testing.T) {
	resetAntigravityModelCatalogForTest()
	t.Cleanup(resetAntigravityModelCatalogForTest)

	cases := []struct {
		model string
		want  string
	}{
		{model: "M532", want: "MODEL_PLACEHOLDER_M532"},
		{model: "M73", want: "MODEL_PLACEHOLDER_M73"},
		{model: "MODEL_PLACEHOLDER_M532", want: "MODEL_PLACEHOLDER_M532"},
		{model: "gemini-4-neon-high", want: ""},
		{model: "M", want: ""},
		{model: "m532", want: ""},
		{model: "", want: ""},
	}
	for _, tc := range cases {
		if got := AntigravityModelEnum(7, tc.model); got != tc.want {
			t.Errorf("AntigravityModelEnum(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
}

func TestAntigravityModelEnumOmitsUnknownModel(t *testing.T) {
	resetAntigravityModelCatalogForTest()
	t.Cleanup(resetAntigravityModelCatalogForTest)

	// 缓存缺失、渠道设置里也没有手写编号时返回空字符串，调用方据此省略该键。
	if got := AntigravityModelEnum(7, "gemini-4-neon-high"); got != "" {
		t.Errorf("missing enum = %q, want empty", got)
	}
}
