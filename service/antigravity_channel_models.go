package service

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/antigravity/modelname"
)

const antigravityModelsTimeout = 30 * time.Second

const (
	// antigravityModelEnumTTL bounds how long a catalog read from the shared
	// store is trusted. The server assigns these numbers per account and can
	// renumber a model without a CLI update, so the catalog expires instead of
	// living forever.
	antigravityModelEnumTTL = 30 * time.Minute
	// antigravityModelCatalogRefreshInterval is how long a process may serve the
	// catalog it read last. It bounds the delay between the admin process
	// storing a new catalog and the proxy process reading it; the read itself is
	// an in-memory channel-cache lookup.
	antigravityModelCatalogRefreshInterval = 5 * time.Minute
)

const antigravityModelEnumPrefix = "MODEL_PLACEHOLDER_"

// antigravityModelCatalogSettingKey is the channels.setting member the catalog
// is persisted under. It sits beside the administrator's other channel
// settings, so the table travels with the channel row: the admin process writes
// it and the proxy process reads it, which a process-local map cannot do.
const antigravityModelCatalogSettingKey = "antigravity_model_catalog"

// antigravityModelEnumName 匹配渠道 models 字段里管理员手写的 M 编号。
var antigravityModelEnumName = regexp.MustCompile(`^(?:MODEL_PLACEHOLDER_)?M\d{2,4}$`)

// antigravityInternalModels 是 fetchAvailableModels 返回的内部模型，
// 它们不能作为对话模型使用，拉取模型列表时丢弃。
var antigravityInternalModels = map[string]struct{}{
	"chat_20706":                  {},
	"chat_23310":                  {},
	"tab_flash_lite_preview":      {},
	"tab_jump_flash_lite_preview": {},
	"gemini-2.5-flash-thinking":   {},
	"gemini-2.5-pro":              {},
}

// AntigravityModelEntry is the catalog record of one experience or upstream
// model: the enum label the server assigned it and, when the upstream reports
// one, the human display name the client names in its settings-change envelope.
type AntigravityModelEntry struct {
	Enum        string `json:"enum,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
}

func (entry AntigravityModelEntry) empty() bool {
	return entry.Enum == "" && entry.DisplayName == ""
}

// antigravityModelCatalog is the table one channel publishes. UpdatedAt is the
// unix second the writing process stored it, which is how a reader decides
// whether the table still stands.
type antigravityModelCatalog struct {
	UpdatedAt int64                            `json:"updated_at"`
	Entries   map[string]AntigravityModelEntry `json:"entries"`
}

func (catalog antigravityModelCatalog) fresh(now time.Time) bool {
	if len(catalog.Entries) == 0 || catalog.UpdatedAt <= 0 {
		return false
	}
	return now.Sub(time.Unix(catalog.UpdatedAt, 0)) < antigravityModelEnumTTL
}

// lookup resolves an upstream model name, falling back to the effort-collapsed
// base name: the upstream may publish the enum either per tier or once for the
// base model. Keying by the name keeps tiers apart, because one upstream model
// id serves several experiences with different enums.
func (catalog antigravityModelCatalog) lookup(name string) AntigravityModelEntry {
	if len(catalog.Entries) == 0 {
		return AntigravityModelEntry{}
	}
	if entry, ok := catalog.Entries[name]; ok && !entry.empty() {
		return entry
	}
	return catalog.Entries[modelname.Collapse(name)]
}

// antigravityCatalogStore is the process-crossing half of the catalog. The
// production implementation persists to the channel's setting column; tests
// substitute an in-memory store to model two processes sharing one database.
type antigravityCatalogStore interface {
	Load(channelID int) (antigravityModelCatalog, bool)
	Save(channelID int, catalog antigravityModelCatalog) error
}

// antigravityCatalogReader is one process's view of the shared store. It memoizes
// the last read so the relay hot path does not touch the store per request.
type antigravityCatalogReader struct {
	store antigravityCatalogStore
	mu    sync.RWMutex
	memo  map[int]antigravityCatalogMemo
}

type antigravityCatalogMemo struct {
	catalog   antigravityModelCatalog
	expiresAt time.Time
}

func newAntigravityCatalogReader(store antigravityCatalogStore) *antigravityCatalogReader {
	return &antigravityCatalogReader{store: store, memo: map[int]antigravityCatalogMemo{}}
}

func (reader *antigravityCatalogReader) catalog(channelID int) antigravityModelCatalog {
	if channelID <= 0 {
		return antigravityModelCatalog{}
	}
	now := time.Now()
	reader.mu.RLock()
	memo, cached := reader.memo[channelID]
	reader.mu.RUnlock()
	if cached && now.Before(memo.expiresAt) {
		return memo.catalog
	}
	catalog, _ := reader.store.Load(channelID)
	if !catalog.fresh(now) {
		catalog = antigravityModelCatalog{}
	}
	reader.memoize(channelID, catalog, now)
	return catalog
}

func (reader *antigravityCatalogReader) entry(channelID int, upstreamModel string) AntigravityModelEntry {
	return reader.catalog(channelID).lookup(upstreamModel)
}

// store writes the catalog process-wide and into the shared store. The memo is
// filled first: the writing process must see its own value even when the store
// is unavailable, which is the case in unit tests without a database.
func (reader *antigravityCatalogReader) storeCatalog(channelID int, catalog antigravityModelCatalog) {
	if channelID <= 0 || len(catalog.Entries) == 0 {
		return
	}
	reader.memoize(channelID, catalog, time.Now())
	_ = reader.store.Save(channelID, catalog)
}

func (reader *antigravityCatalogReader) memoize(channelID int, catalog antigravityModelCatalog, now time.Time) {
	reader.mu.Lock()
	reader.memo[channelID] = antigravityCatalogMemo{
		catalog:   catalog,
		expiresAt: now.Add(antigravityModelCatalogRefreshInterval),
	}
	reader.mu.Unlock()
}

func (reader *antigravityCatalogReader) reset(channelID int) {
	reader.mu.Lock()
	delete(reader.memo, channelID)
	reader.mu.Unlock()
}

var antigravityCatalog = newAntigravityCatalogReader(antigravityChannelSettingStore{})

// ResetAntigravityModelCatalog 丢弃某个渠道在当前进程内的目录缓存。
// 它目前只在测试里调用：写路径每次成功拉取都会整表替换，读路径按
// antigravityModelCatalogRefreshInterval 自行过期，生产路径没有其它调用点。
func ResetAntigravityModelCatalog(channelID int) {
	antigravityCatalog.reset(channelID)
}

// AntigravityModelEnum 返回 model_enum label 的取值，查不到时返回空字符串，
// 由调用方省略该键。查询顺序：
//  1. 该渠道的模型目录（共享存储，admin 进程写入、proxy 进程读取）里
//     上游模型名对应的枚举；
//  2. 管理员在渠道 models 字段里直接写的 M 编号，原样透传；
//  3. 都查不到时返回空字符串。
func AntigravityModelEnum(channelID int, upstreamModel string) string {
	upstreamModel = strings.TrimSpace(upstreamModel)
	if upstreamModel == "" {
		return ""
	}
	if enum := antigravityCatalog.entry(channelID, upstreamModel).Enum; enum != "" {
		return enum
	}
	if antigravityModelEnumName.MatchString(upstreamModel) {
		if strings.HasPrefix(upstreamModel, antigravityModelEnumPrefix) {
			return upstreamModel
		}
		return antigravityModelEnumPrefix + upstreamModel
	}
	return ""
}

// AntigravityModelDisplayName 返回上游为该模型下发的人类可读名（例如
// "Gemini 4 Neon (Medium)"），查不到时返回空字符串，由调用方回落到线上模型 id。
func AntigravityModelDisplayName(channelID int, upstreamModel string) string {
	upstreamModel = strings.TrimSpace(upstreamModel)
	if upstreamModel == "" {
		return ""
	}
	return antigravityCatalog.entry(channelID, upstreamModel).DisplayName
}

// StoreAntigravityModelCatalog records a channel's catalog in the shared store.
// FetchAntigravityChannelModels calls it after each successful fetch.
func StoreAntigravityModelCatalog(channelID int, entries map[string]AntigravityModelEntry) {
	if len(entries) == 0 || channelID <= 0 {
		return
	}
	catalog := antigravityModelCatalog{UpdatedAt: time.Now().Unix(), Entries: make(map[string]AntigravityModelEntry, len(entries))}
	for name, entry := range entries {
		if name == "" || entry.empty() {
			continue
		}
		catalog.Entries[name] = entry
	}
	antigravityCatalog.storeCatalog(channelID, catalog)
}

// StoreAntigravityModelEnums records enum labels without display names. It is the
// narrower entry point for callers that only have the enum.
func StoreAntigravityModelEnums(channelID int, enums map[string]string) {
	entries := make(map[string]AntigravityModelEntry, len(enums))
	for name, enum := range enums {
		entries[name] = AntigravityModelEntry{Enum: enum}
	}
	StoreAntigravityModelCatalog(channelID, entries)
}

// FetchAntigravityChannelModels 调上游 fetchAvailableModels 拿到该账号可用的模型名，
// 同时记下每条模型下发的枚举与显示名；fetchConfig 只在 fetchAvailableModels
// 没给某个 experience 时补齐，因为真实请求的 model_enum 来自前者。
func FetchAntigravityChannelModels(ch *model.Channel) ([]string, error) {
	if ch == nil {
		return nil, fmt.Errorf("channel is nil")
	}
	settings := ch.GetSetting()
	baseURL := strings.TrimSpace(ch.GetBaseURL())
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(constant.ChannelTypeAntigravity)
	}

	ctx, cancel := context.WithTimeout(context.Background(), antigravityModelsTimeout)
	defer cancel()

	credential, err := EnsureAntigravityCredential(ctx, ch.Id, ch.Key, baseURL, settings)
	if err != nil {
		return nil, err
	}

	client, err := GetHttpClientWithProxySettings(settings.Proxy, settings)
	if err != nil {
		return nil, err
	}
	body, status, err := antigravityPost(ctx, client, credential.BaseURL, ":fetchAvailableModels", credential.AccessToken,
		map[string]any{"project": credential.ProjectID})
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("antigravity fetchAvailableModels failed: status=%d body=%s", status, truncateForLog(body))
	}

	var payload struct {
		Models map[string]any `json:"models"`
	}
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	models, entries := usableAntigravityModels(payload.Models)
	if len(models) == 0 {
		return nil, fmt.Errorf("antigravity fetchAvailableModels returned no usable model")
	}
	entries = mergeAntigravityCatalogEntries(entries, fetchAntigravityFetchConfigEntries(ctx, client, credential))
	StoreAntigravityModelCatalog(ch.Id, entries)
	return models, nil
}

// mergeAntigravityCatalogEntries returns discovered records with the fetchConfig
// fallback filling only the names it does not already know. The discovered
// records win because the server labels real requests with their `model` value:
// the capture carries MODEL_PLACEHOLDER_M402 for claude-opus-5-5-high, while
// fetchConfig's table lists a different numbering entirely.
func mergeAntigravityCatalogEntries(discovered, fallback map[string]AntigravityModelEntry) map[string]AntigravityModelEntry {
	merged := make(map[string]AntigravityModelEntry, len(discovered)+len(fallback))
	for name, entry := range discovered {
		merged[name] = entry
	}
	for name, entry := range fallback {
		if _, exists := merged[name]; !exists {
			merged[name] = entry
		}
	}
	return merged
}

// usableAntigravityModels 丢掉内部模型和上游标记为不可用的模型，
// 把带档位后缀的模型名折回基础名后去重排序；同时返回每个可用上游模型名
// 下发的目录条目。
// 不可用的模型（例如只对 Ultra 订阅开放的 gemini-4-carbon）在 payload 里带 disabled: true，
// 是否可用只看 payload 的 disabled 标记，不看名字。
func usableAntigravityModels(raw map[string]any) ([]string, map[string]AntigravityModelEntry) {
	seen := make(map[string]struct{}, len(raw))
	models := make([]string, 0, len(raw))
	entries := make(map[string]AntigravityModelEntry, len(raw))
	for name, entry := range raw {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		if _, internal := antigravityInternalModels[trimmed]; internal {
			continue
		}
		if antigravityModelDisabled(entry) {
			continue
		}
		if catalogEntry := antigravityModelEntryOf(entry); !catalogEntry.empty() {
			entries[trimmed] = catalogEntry
		}
		collapsed := modelname.Collapse(trimmed)
		if _, duplicate := seen[collapsed]; duplicate {
			continue
		}
		seen[collapsed] = struct{}{}
		models = append(models, collapsed)
	}
	sort.Strings(models)
	return models, entries
}

// antigravityModelDisabled 读 fetchAvailableModels 里单个模型的 disabled 标记。
func antigravityModelDisabled(entry any) bool {
	model, ok := entry.(map[string]any)
	if !ok {
		return false
	}
	disabled, ok := model["disabled"].(bool)
	return ok && disabled
}

// antigravityModelEntryOf reads one fetchAvailableModels record. Its `model`
// member carries the enum the server labels real requests with, which is why it
// outranks client_model_enum_name: the capture of this endpoint carries no
// client_model_enum_name at all.
func antigravityModelEntryOf(entry any) AntigravityModelEntry {
	model, ok := entry.(map[string]any)
	if !ok {
		return AntigravityModelEntry{}
	}
	return AntigravityModelEntry{
		Enum:        antigravityModelEnum(model),
		DisplayName: antigravityModelDisplayName(model),
	}
}

// antigravityModelEnum 读单个模型下发的枚举。`model` 优先，其次是上游的
// client_model_enum_name（proto JSON 的 snake_case 与 camelCase 两种编码都接受）。
func antigravityModelEnum(model map[string]any) string {
	if value, ok := model["model"].(string); ok {
		if trimmed := strings.TrimSpace(value); strings.HasPrefix(trimmed, "MODEL_") {
			return trimmed
		}
	}
	for _, key := range []string{"client_model_enum_name", "clientModelEnumName"} {
		if value, ok := model[key].(string); ok {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

// antigravityModelDisplayName 读单个模型下发的显示名。
func antigravityModelDisplayName(model map[string]any) string {
	for _, key := range []string{"displayName", "display_name"} {
		if value, ok := model[key].(string); ok {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

// antigravityChannelSettingStore persists the catalog in the channel's setting
// JSON. The channel row is what both processes already read, so no new store has
// to be deployed; the cost is that the catalog is dropped if an administrator
// later saves the channel through model.Channel.SetSetting, which rewrites the
// whole member set. The catalog is regenerated by the next upstream model update.
//
// Propagation is bounded by the channel cache: a reader sees a new catalog at
// max(CHANNEL_UPDATE_FREQUENCY / SYNC_FREQUENCY, the reader's memo). With
// MEMORY_CACHE_ENABLED off the read hits the database directly.
type antigravityChannelSettingStore struct{}

func (antigravityChannelSettingStore) Load(channelID int) (antigravityModelCatalog, bool) {
	if model.DB == nil || channelID <= 0 {
		return antigravityModelCatalog{}, false
	}
	channel, err := model.CacheGetChannel(channelID)
	if err != nil || channel == nil {
		return antigravityModelCatalog{}, false
	}
	root, ok := antigravitySettingRoot(channel.Setting)
	if !ok {
		return antigravityModelCatalog{}, false
	}
	raw, ok := root[antigravityModelCatalogSettingKey]
	if !ok {
		return antigravityModelCatalog{}, false
	}
	var catalog antigravityModelCatalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return antigravityModelCatalog{}, false
	}
	return catalog, true
}

func (antigravityChannelSettingStore) Save(channelID int, catalog antigravityModelCatalog) error {
	if model.DB == nil || channelID <= 0 {
		return nil
	}
	var channel model.Channel
	if err := model.DB.Select("id", "setting").First(&channel, channelID).Error; err != nil {
		return err
	}
	root, ok := antigravitySettingRoot(channel.Setting)
	if !ok || root == nil {
		root = map[string]json.RawMessage{}
	}
	encoded, err := json.Marshal(catalog)
	if err != nil {
		return err
	}
	root[antigravityModelCatalogSettingKey] = encoded
	merged, err := json.Marshal(root)
	if err != nil {
		return err
	}
	return model.DB.Model(&model.Channel{}).Where("id = ?", channelID).Update("setting", string(merged)).Error
}

// antigravitySettingRoot parses the channel's setting JSON into its raw members
// so writing the catalog does not drop the administrator's other settings.
func antigravitySettingRoot(setting *string) (map[string]json.RawMessage, bool) {
	if setting == nil || strings.TrimSpace(*setting) == "" {
		return map[string]json.RawMessage{}, true
	}
	root := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(*setting), &root); err != nil {
		return nil, false
	}
	return root, true
}
