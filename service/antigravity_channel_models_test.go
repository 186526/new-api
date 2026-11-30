package service

import (
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

// resetAntigravityModelCatalogForTest drops the process-wide reader's memo. It
// is a test helper; production invalidation happens by expiry only.
func resetAntigravityModelCatalogForTest() {
	antigravityCatalog.mu.Lock()
	antigravityCatalog.memo = map[int]antigravityCatalogMemo{}
	antigravityCatalog.mu.Unlock()
}

// antigravityMemoryStore stands in for the channel setting column so two readers
// can share it the way the admin and proxy processes share the channels table.
type antigravityMemoryStore struct {
	mu    sync.Mutex
	byKey map[int]antigravityModelCatalog
	saves int
}

func newAntigravityMemoryStore() *antigravityMemoryStore {
	return &antigravityMemoryStore{byKey: map[int]antigravityModelCatalog{}}
}

func (store *antigravityMemoryStore) Load(channelID int) (antigravityModelCatalog, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	catalog, ok := store.byKey[channelID]
	return catalog, ok
}

func (store *antigravityMemoryStore) Save(channelID int, catalog antigravityModelCatalog) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.saves++
	store.byKey[channelID] = catalog
	return nil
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

// 真实请求的 model_enum 来自每条记录的 model 字段（fetchAvailableModels 抓包里
// client_model_enum_name 出现 0 次），所以 model 必须优先于 client_model_enum_name。
func TestUsableAntigravityModelsKeepsModelFieldRecord(t *testing.T) {
	raw := map[string]any{
		"gemini-4-neon-high": map[string]any{
			"model":       "MODEL_PLACEHOLDER_M532",
			"displayName": "Gemini 4 Neon (High)",
		},
		"gemini-4-neon-low": map[string]any{
			"model":                  "MODEL_PLACEHOLDER_M534",
			"client_model_enum_name": "MODEL_PLACEHOLDER_M99",
		},
		"gemini-4-argon-high": map[string]any{
			"client_model_enum_name": "",
		},
		"gemini-4-carbon-high": map[string]any{"disabled": true, "model": "MODEL_PLACEHOLDER_M437"},
		"gemini-4-hydrogen-low": map[string]any{
			"clientModelEnumName": " MODEL_PLACEHOLDER_M470 ",
			"model":               "not-an-enum",
		},
	}

	_, entries := usableAntigravityModels(raw)
	want := map[string]AntigravityModelEntry{
		"gemini-4-neon-high":    {Enum: "MODEL_PLACEHOLDER_M532", DisplayName: "Gemini 4 Neon (High)"},
		"gemini-4-neon-low":     {Enum: "MODEL_PLACEHOLDER_M534"},
		"gemini-4-hydrogen-low": {Enum: "MODEL_PLACEHOLDER_M470"},
	}
	if !reflect.DeepEqual(entries, want) {
		t.Errorf("entries = %v, want %v", entries, want)
	}
}

func TestAntigravityModelEnumReadsStoredCatalog(t *testing.T) {
	resetAntigravityModelCatalogForTest()
	t.Cleanup(resetAntigravityModelCatalogForTest)

	StoreAntigravityModelCatalog(7, map[string]AntigravityModelEntry{
		"gemini-4-neon-high": {Enum: "MODEL_PLACEHOLDER_M532"},
		"gemini-4-neon":      {Enum: "MODEL_PLACEHOLDER_M465"},
	})

	if got := AntigravityModelEnum(7, "gemini-4-neon-high"); got != "MODEL_PLACEHOLDER_M532" {
		t.Errorf("cached exact match = %q, want MODEL_PLACEHOLDER_M532", got)
	}
	// 上游只给基础名下发了枚举时，带档位的上游模型名要回落到基础名查询。
	if got := AntigravityModelEnum(7, "gemini-4-neon-medium"); got != "MODEL_PLACEHOLDER_M465" {
		t.Errorf("cached base-name fallback = %q, want MODEL_PLACEHOLDER_M465", got)
	}
	// 目录按渠道 ID 键控，另一个渠道查不到。
	if got := AntigravityModelEnum(8, "gemini-4-neon-high"); got != "" {
		t.Errorf("other channel = %q, want empty", got)
	}
}

// 共享存储跨进程可见：两个 reader（模拟 admin 与 proxy 两个进程）共用同一个
// 后端存储，写入方填充后读取方不共享内存也能读到。
func TestAntigravityCatalogIsVisibleAcrossReaders(t *testing.T) {
	store := newAntigravityMemoryStore()
	adminReader := newAntigravityCatalogReader(store)
	proxyReader := newAntigravityCatalogReader(store)

	adminReader.storeCatalog(11, antigravityModelCatalog{
		UpdatedAt: time.Now().Unix(),
		Entries: map[string]AntigravityModelEntry{
			"gemini-4-neon-medium": {Enum: "MODEL_PLACEHOLDER_M533", DisplayName: "Gemini 4 Neon (Medium)"},
		},
	})

	if got := proxyReader.entry(11, "gemini-4-neon-medium").Enum; got != "MODEL_PLACEHOLDER_M533" {
		t.Errorf("proxy enum = %q, want MODEL_PLACEHOLDER_M533", got)
	}
	if got := proxyReader.entry(11, "gemini-4-neon-medium").DisplayName; got != "Gemini 4 Neon (Medium)" {
		t.Errorf("proxy display name = %q, want Gemini 4 Neon (Medium)", got)
	}
	if got := proxyReader.entry(11, "gemini-4-neon-medium").Enum; got != "MODEL_PLACEHOLDER_M533" {
		t.Errorf("second proxy read = %q, want the memoized value", got)
	}
	if store.saves != 1 {
		t.Errorf("saves = %d, want one write", store.saves)
	}
}

// 目录过期后 reader 不再返回条目，即使共享存储里仍然留着旧值。
func TestAntigravityCatalogExpires(t *testing.T) {
	store := newAntigravityMemoryStore()
	reader := newAntigravityCatalogReader(store)
	store.byKey[7] = antigravityModelCatalog{
		UpdatedAt: time.Now().Add(-antigravityModelEnumTTL - time.Minute).Unix(),
		Entries:   map[string]AntigravityModelEntry{"gemini-4-neon-high": {Enum: "MODEL_PLACEHOLDER_M532"}},
	}

	if got := reader.entry(7, "gemini-4-neon-high").Enum; got != "" {
		t.Errorf("expired catalog = %q, want empty", got)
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

	// 目录缺失、渠道设置里也没有手写编号时返回空字符串，调用方据此省略该键。
	if got := AntigravityModelEnum(7, "gemini-4-neon-high"); got != "" {
		t.Errorf("missing enum = %q, want empty", got)
	}
}

// 显示名缺失时返回空字符串，由 encoder 回落到线上模型 id。
func TestAntigravityModelDisplayNameFallsBackToEmpty(t *testing.T) {
	resetAntigravityModelCatalogForTest()
	t.Cleanup(resetAntigravityModelCatalogForTest)

	StoreAntigravityModelCatalog(7, map[string]AntigravityModelEntry{
		"gemini-4-neon-medium": {Enum: "MODEL_PLACEHOLDER_M533"},
	})

	if got := AntigravityModelDisplayName(7, "gemini-4-neon-medium"); got != "" {
		t.Errorf("display name without a catalog entry = %q, want empty", got)
	}
	if got := AntigravityModelDisplayName(7, ""); got != "" {
		t.Errorf("empty model = %q, want empty", got)
	}
}

// 写进 channels.setting 时不能覆盖管理员已有的其它设置项，读回时目录完整。
func TestAntigravityChannelSettingStorePreservesOtherSettings(t *testing.T) {
	previousCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })

	setting := `{"system_prompt":"keep me","proxy":"http://127.0.0.1:1080"}`
	channel := &model.Channel{
		Id:      43001,
		Type:    constant.ChannelTypeAntigravity,
		Key:     "key",
		Name:    "antigravity catalog store test",
		Setting: &setting,
	}
	if err := model.DB.Create(channel).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { model.DB.Exec("DELETE FROM channels WHERE id = ?", channel.Id) })

	store := antigravityChannelSettingStore{}
	catalog := antigravityModelCatalog{
		UpdatedAt: time.Now().Unix(),
		Entries: map[string]AntigravityModelEntry{
			"gemini-4-neon-medium": {Enum: "MODEL_PLACEHOLDER_M533", DisplayName: "Gemini 4 Neon (Medium)"},
		},
	}
	if err := store.Save(channel.Id, catalog); err != nil {
		t.Fatal(err)
	}

	loaded, ok := store.Load(channel.Id)
	if !ok {
		t.Fatal("catalog not readable after save")
	}
	if got := loaded.Entries["gemini-4-neon-medium"]; got != catalog.Entries["gemini-4-neon-medium"] {
		t.Errorf("entry = %+v, want %+v", got, catalog.Entries["gemini-4-neon-medium"])
	}

	reloaded, err := model.GetChannelById(channel.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*reloaded.Setting), &root); err != nil {
		t.Fatalf("setting is not JSON: %v", err)
	}
	if string(root["system_prompt"]) != `"keep me"` || string(root["proxy"]) != `"http://127.0.0.1:1080"` {
		t.Errorf("existing settings were dropped: %s", *reloaded.Setting)
	}
	if _, ok := root[antigravityModelCatalogSettingKey]; !ok {
		t.Errorf("catalog member missing: %s", *reloaded.Setting)
	}
}
