package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// fetchConfig 按 experience 的 name 建表：同一个 modelId 的多个档位互不覆盖。
func TestParseAntigravityFetchConfigKeysByExperienceName(t *testing.T) {
	body := []byte(`{
	  "experimentConfig": {"enabledExperimentIds": [1, 2]},
	  "availableExperiences": [
	    {"name": "gemini-3.8-flash-high", "model": {"modelId": "gemini-3.8-flash", "displayName": "Gemini 3.8 Flash (High)"},
	     "surfaceConfig": {"clientModelEnumName": "MODEL_PLACEHOLDER_M318"}},
	    {"name": "gemini-3.8-flash-medium", "model": {"modelId": "gemini-3.8-flash", "displayName": "Gemini 3.8 Flash (Medium)"},
	     "surfaceConfig": {"clientModelEnumName": "MODEL_PLACEHOLDER_M319"}},
	    {"name": "gemini-3.8-flash-low", "model": {"modelId": "gemini-3.8-flash", "displayName": "Gemini 3.8 Flash (Low)"},
	     "surfaceConfig": {"clientModelEnumName": "MODEL_PLACEHOLDER_M320"}},
	    {"name": "gemini-3.8-flash-tiered", "model": {"modelId": "gemini-3.8-flash", "displayName": null},
	     "surfaceConfig": {"clientModelEnumName": "MODEL_PLACEHOLDER_M322"}},
	    {"name": "gemini-4-carbon-disabled", "model": {"modelId": null, "displayName": "Gemini 4 Carbon"},
	     "surfaceConfig": {"clientModelEnumName": "MODEL_PLACEHOLDER_M670", "disabled": true}}
	  ],
	  "agySurfaceConfig": {"agentExperiences": {"experienceNames": ["gemini-3.8-flash-high"]}}
	}`)

	entries := parseAntigravityFetchConfig(body)
	// surfaceConfig.disabled 的条目与 fetchAvailableModels 的 disabled 记录同口径丢弃：
	// agentExperiences 会列出不可用的 gemini-4-carbon-disabled，被 surface 引用不代表可用。
	if _, found := entries["gemini-4-carbon-disabled"]; found {
		t.Errorf("disabled experience kept: %v", entries["gemini-4-carbon-disabled"])
	}
	want := map[string]AntigravityModelEntry{
		"gemini-3.8-flash-high":   {Enum: "MODEL_PLACEHOLDER_M318", DisplayName: "Gemini 3.8 Flash (High)"},
		"gemini-3.8-flash-medium": {Enum: "MODEL_PLACEHOLDER_M319", DisplayName: "Gemini 3.8 Flash (Medium)"},
		"gemini-3.8-flash-low":    {Enum: "MODEL_PLACEHOLDER_M320", DisplayName: "Gemini 3.8 Flash (Low)"},
		"gemini-3.8-flash-tiered": {Enum: "MODEL_PLACEHOLDER_M322"},
	}
	if len(entries) != len(want) {
		t.Fatalf("entries = %v, want %v", entries, want)
	}
	for name, entry := range want {
		if got := entries[name]; got != entry {
			t.Errorf("%s = %+v, want %+v", name, got, entry)
		}
	}
	// modelId 重复时不能拿它做键：三条 gemini-3.8-flash 档位各自保留自己的枚举。
	if entries["gemini-3.8-flash"].Enum != "" {
		t.Errorf("table keyed by modelId: %v", entries)
	}
}

// 解析失败、字段缺失、空响应一律返回 nil，调用方据此静默省略 model_enum。
func TestParseAntigravityFetchConfigToleratesBadInput(t *testing.T) {
	cases := map[string][]byte{
		"empty":           nil,
		"invalid json":    []byte(`{"availableExperiences": [`),
		"no experiences":  []byte(`{"experimentConfig": {"enabledExperimentIds": [1]}}`),
		"missing name":    []byte(`{"availableExperiences": [{"surfaceConfig": {"clientModelEnumName": "M1"}}]}`),
		"missing enum":    []byte(`{"availableExperiences": [{"name": "gemini-4-neon-high"}]}`),
		"empty enum":      []byte(`{"availableExperiences": [{"name": "x", "surfaceConfig": {"clientModelEnumName": "  "}}]}`),
		"camel case only": []byte(`{"availableExperiences": [{"name": "x", "surfaceConfig": {"client_model_enum_name": "MODEL_PLACEHOLDER_M7"}}]}`),
	}
	for name, body := range cases {
		entries := parseAntigravityFetchConfig(body)
		switch name {
		case "camel case only":
			if got := entries["x"].Enum; got != "MODEL_PLACEHOLDER_M7" {
				t.Errorf("%s: enum = %q, want MODEL_PLACEHOLDER_M7", name, got)
			}
		default:
			if entries != nil {
				t.Errorf("%s: entries = %v, want nil", name, entries)
			}
		}
	}
}

// 非 200 与连接失败都不让调用方失败：只返回 nil。
func TestFetchAntigravityFetchConfigEntriesIsSilentOnFailure(t *testing.T) {
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(fail.Close)

	if entries := fetchAntigravityFetchConfigEntries(t.Context(), fail.Client(),
		&AntigravityCredential{BaseURL: fail.URL, AccessToken: "token"}); entries != nil {
		t.Errorf("non-200 entries = %v, want nil", entries)
	}

	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closed.Close()
	if entries := fetchAntigravityFetchConfigEntries(t.Context(), closed.Client(),
		&AntigravityCredential{BaseURL: closed.URL, AccessToken: "token"}); entries != nil {
		t.Errorf("unreachable entries = %v, want nil", entries)
	}

	// 缺凭据时直接返回 nil，不发请求。
	if entries := fetchAntigravityFetchConfigEntries(t.Context(), nil, nil); entries != nil {
		t.Errorf("nil credential entries = %v, want nil", entries)
	}
}

// fetchConfig 只在 fetchAvailableModels 没给某个名字时补齐：
// 真实请求的 model_enum 来自后者的 model 字段，它的编号必须保留。
func TestFetchConfigEntriesDoNotOverrideDiscoveredRecords(t *testing.T) {
	discovered := map[string]AntigravityModelEntry{
		"claude-opus-5-5-high": {Enum: "MODEL_PLACEHOLDER_M402", DisplayName: "Claude Opus 5.5 (High)"},
	}
	fallback := map[string]AntigravityModelEntry{
		"claude-opus-5-5-high": {Enum: "MODEL_PLACEHOLDER_M999"},
		"claude-opus-5-5-low":  {Enum: "MODEL_PLACEHOLDER_M400", DisplayName: "Claude Opus 5.5 (Low)"},
	}
	merged := mergeAntigravityCatalogEntries(discovered, fallback)

	if got := merged["claude-opus-5-5-high"].Enum; got != "MODEL_PLACEHOLDER_M402" {
		t.Errorf("discovered record overwritten: %q", got)
	}
	if got := merged["claude-opus-5-5-low"].Enum; got != "MODEL_PLACEHOLDER_M400" {
		t.Errorf("missing record not filled: %q", got)
	}
	if _, exists := discovered["claude-opus-5-5-low"]; exists {
		t.Error("merge mutated the discovered table in place")
	}
}

func TestAntigravityFetchConfigURLFollowsTheChannelHost(t *testing.T) {
	cases := map[string]string{
		"https://daily-cloudcode-pa.googleapis.com":            "https://aicode.googleapis.com/v1alpha:fetchConfig",
		"https://daily-cloudcode-pa.googleapis.com/":           "https://aicode.googleapis.com/v1alpha:fetchConfig",
		"https://autopush-cloudcode-pa.sandbox.googleapis.com": "https://autopush-aicode.sandbox.googleapis.com/v1alpha:fetchConfig",
		"https://antigravity.example.com":                      "https://antigravity.example.com/v1alpha:fetchConfig",
	}
	for base, want := range cases {
		if got := antigravityFetchConfigURL(base); got != want {
			t.Errorf("antigravityFetchConfigURL(%q) = %q, want %q", base, got, want)
		}
	}
}

// agySurfaceConfig 是同一批 experience name 的反向索引，不引入新的键，也不能当
// 可用性过滤器用：抓包里 agentExperiences 列出已 disabled 的 gemini-4-carbon-disabled，
// audioTranscriptionExperiences 指向 availableExperiences 里不存在的
// models/proactive-observer-v10，而 5 条真实 experience（gemini-3.1-flash-lite、
// gemini-2.5-flash、gemini-2.5-flash-lite、gemini-3-flash、gemini-2.5-flash-thinking）
// 不出现在任何 surface 列表里。因此按 availableExperiences 建表，本用例记录该结论。
func TestParseAntigravityFetchConfigSurfaceListsAreOnlyAReverseIndex(t *testing.T) {
	body := []byte(`{
	  "availableExperiences": [
	    {"name": "gemini-3.8-flash-high", "surfaceConfig": {"clientModelEnumName": "MODEL_PLACEHOLDER_M318"}},
	    {"name": "gemini-3.1-flash-lite", "surfaceConfig": {"clientModelEnumName": "MODEL_PLACEHOLDER_M50"}},
	    {"name": "gemini-4-carbon-disabled", "surfaceConfig": {"clientModelEnumName": "MODEL_PLACEHOLDER_M670", "disabled": true}}
	  ],
	  "agySurfaceConfig": {
	    "agentExperiences": {"experienceNames": ["gemini-3.8-flash-high", "gemini-4-carbon-disabled"]},
	    "audioTranscriptionExperiences": {"experienceNames": ["models/proactive-observer-v10"]}
	  }
	}`)

	entries := parseAntigravityFetchConfig(body)
	if _, ok := entries["gemini-3.8-flash-high"]; !ok {
		t.Errorf("agent experience missing: %v", entries)
	}
	// 只被 audioTranscription 引用、不在 availableExperiences 里的名字不产生条目。
	if _, ok := entries["models/proactive-observer-v10"]; ok {
		t.Errorf("dangling surface name produced an entry: %v", entries)
	}
	// 未被任何 surface 引用的 experience 仍然是有效键。
	if _, ok := entries["gemini-3.1-flash-lite"]; !ok {
		t.Errorf("unreferenced experience dropped: %v", entries)
	}
}
