package service

import (
	"context"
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

// antigravityModelEnumTTL bounds how long a channel's client_model_enum_name
// table is trusted. The server assigns these numbers per account and can
// renumber a model without a CLI update, so the cache expires instead of
// living for the process lifetime.
const antigravityModelEnumTTL = 30 * time.Minute

const antigravityModelEnumPrefix = "MODEL_PLACEHOLDER_"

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

// antigravityModelCatalog 是一个渠道最近一次 fetchAvailableModels 下发的
// 上游模型名到 client_model_enum_name 的对应关系。
type antigravityModelCatalog struct {
	enums     map[string]string
	expiresAt time.Time
}

var (
	antigravityModelCatalogMu        sync.RWMutex
	antigravityModelCatalogByChannel = map[int]*antigravityModelCatalog{}
)

// ResetAntigravityModelCatalog 丢弃某个渠道的枚举缓存。它目前只供测试和进程内的
// 显式失效使用：FetchAntigravityChannelModels 每次成功拉取都会整表替换该渠道的条目，
// 生产路径上还没有其它调用点。
func ResetAntigravityModelCatalog(channelID int) {
	antigravityModelCatalogMu.Lock()
	delete(antigravityModelCatalogByChannel, channelID)
	antigravityModelCatalogMu.Unlock()
}

// AntigravityModelEnum 返回 model_enum label 的取值，查不到时返回空字符串，
// 由调用方省略该键。查询顺序：
//  1. 该渠道进程内缓存里上游模型名对应的 client_model_enum_name；
//  2. 管理员在渠道 models 字段里直接写的 M 编号，原样透传；
//  3. 都查不到时返回空字符串。
func AntigravityModelEnum(channelID int, upstreamModel string) string {
	upstreamModel = strings.TrimSpace(upstreamModel)
	if upstreamModel == "" {
		return ""
	}
	if enum := cachedAntigravityModelEnum(channelID, upstreamModel); enum != "" {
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

// cachedAntigravityModelEnum 先按上游模型名精确查，再用折回档位后的基础名查一次：
// 上游可能只给基础名下发枚举，也可能给每个档位单独下发。
func cachedAntigravityModelEnum(channelID int, upstreamModel string) string {
	antigravityModelCatalogMu.RLock()
	catalog := antigravityModelCatalogByChannel[channelID]
	if catalog == nil || time.Now().After(catalog.expiresAt) {
		antigravityModelCatalogMu.RUnlock()
		return ""
	}
	enum := catalog.enums[upstreamModel]
	if enum == "" {
		enum = catalog.enums[modelname.Collapse(upstreamModel)]
	}
	antigravityModelCatalogMu.RUnlock()
	return enum
}

// StoreAntigravityModelEnums records a channel's model name to client_model_enum_name
// table until it expires. FetchAntigravityChannelModels calls it after each fetch.
func StoreAntigravityModelEnums(channelID int, enums map[string]string) {
	if len(enums) == 0 || channelID <= 0 {
		return
	}
	antigravityModelCatalogMu.Lock()
	antigravityModelCatalogByChannel[channelID] = &antigravityModelCatalog{
		enums:     enums,
		expiresAt: time.Now().Add(antigravityModelEnumTTL),
	}
	antigravityModelCatalogMu.Unlock()
}

// FetchAntigravityChannelModels 调上游 fetchAvailableModels 拿到该账号可用的模型名，
// 同时记下每个模型下发的 client_model_enum_name 供请求组装 labels 使用。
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
	models, enums := usableAntigravityModels(payload.Models)
	if len(models) == 0 {
		return nil, fmt.Errorf("antigravity fetchAvailableModels returned no usable model")
	}
	StoreAntigravityModelEnums(ch.Id, enums)
	return models, nil
}

// usableAntigravityModels 丢掉内部模型和上游标记为不可用的模型，
// 把带档位后缀的模型名折回基础名后去重排序；同时返回每个可用上游模型名
// 下发的 client_model_enum_name。
// 不可用的模型（例如只对 Ultra 订阅开放的 gemini-4-carbon）在 payload 里带 disabled: true，
// 是否可用只看 payload 的 disabled 标记，不看名字。
func usableAntigravityModels(raw map[string]any) ([]string, map[string]string) {
	seen := make(map[string]struct{}, len(raw))
	models := make([]string, 0, len(raw))
	enums := make(map[string]string, len(raw))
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
		if enum := antigravityModelEnum(entry); enum != "" {
			enums[trimmed] = enum
		}
		collapsed := modelname.Collapse(trimmed)
		if _, duplicate := seen[collapsed]; duplicate {
			continue
		}
		seen[collapsed] = struct{}{}
		models = append(models, collapsed)
	}
	sort.Strings(models)
	return models, enums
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

// antigravityModelEnum 读单个模型下发的 client_model_enum_name。
// 上游用 snake_case 的 proto JSON 名，同时接受 camelCase 以防两种编码。
func antigravityModelEnum(entry any) string {
	model, ok := entry.(map[string]any)
	if !ok {
		return ""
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
