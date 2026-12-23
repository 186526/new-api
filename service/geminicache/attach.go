package geminicache

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/geminicache_setting"
	"github.com/QuantumNous/new-api/tokenkit"
)

// Attach adds an explicit cache reference to a Gemini request when the global
// and channel switches are on and the stable prefix reaches the threshold. A
// provider or Redis failure leaves the request unchanged so the main relay can
// continue without explicit caching.
func Attach(ctx context.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (*dto.GeminiChatRequest, error) {
	if info == nil || request == nil || info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeGemini {
		return request, nil
	}
	setting := geminicache_setting.Get()
	if !setting.Enabled || !info.ChannelSetting.GeminiExplicitCache || len(request.Contents) < 2 {
		return request, nil
	}
	modelName := strings.TrimSpace(info.UpstreamModelName)
	if modelName == "" {
		return request, nil
	}
	threshold := setting.MinimumTokens
	if threshold <= 0 {
		threshold = MinimumTokens(modelName)
	}
	if threshold <= 0 {
		return request, nil
	}
	prefix := append([]dto.GeminiChatContent(nil), request.Contents[:len(request.Contents)-1]...)
	if estimatePrefixTokens(modelName, request.SystemInstructions, prefix) < threshold {
		return request, nil
	}
	config := ConfigForChannel(info)
	digest := PrefixDigestWithInstruction(modelName, request.SystemInstructions, prefix)
	callCtx, cancel := context.WithTimeout(ctx, defaultCacheTimeout)
	defer cancel()
	resource, found := lookupWithContext(callCtx, info.ChannelId, modelName, digest)
	if !found {
		resource = createForAttach(callCtx, info, config, request.SystemInstructions, prefix)
		if resource == nil {
			return request, nil
		}
	}
	key := KeyFromDigest(info.ChannelId, modelName, digest)
	if _, ok := attachResource(request, prefix, *resource); !ok {
		return request, nil
	}
	if err := touchKey(callCtx, key); err != nil {
		common.SysError(common.LogText("failed to touch Gemini cache resource: channel_id=%d model=%s error=%v", info.ChannelId, modelName, err))
	}
	return request, nil
}

func createForAttach(ctx context.Context, info *relaycommon.RelayInfo, config Config, instruction *dto.GeminiChatContent, prefix []dto.GeminiChatContent) *Resource {
	created, err := Create(ctx, config, dto.GeminiChatRequest{Contents: prefix, SystemInstructions: instruction})
	if err != nil {
		logAttachFailure("create", info, err)
		return nil
	}
	return created
}

func lookupWithContext(ctx context.Context, channelID int, modelName, digest string) (*Resource, bool) {
	return lookUp(ctx, channelID, modelName, digest)
}

func attachResource(request *dto.GeminiChatRequest, prefix []dto.GeminiChatContent, resource Resource) (string, bool) {
	if resource.Name == "" || len(prefix) >= len(request.Contents) {
		return "", false
	}
	request.CachedContent = resource.Name
	request.Contents = append([]dto.GeminiChatContent(nil), request.Contents[len(prefix):]...)
	return resource.Name, true
}

func estimatePrefixTokens(modelName string, instruction *dto.GeminiChatContent, contents []dto.GeminiChatContent) int {
	request := dto.GeminiChatRequest{Contents: contents, SystemInstructions: instruction}
	meta := request.GetTokenCountMeta()
	if meta == nil {
		return 0
	}
	return tokenkit.Estimate(modelName, meta.CombineText)
}

func logAttachFailure(operation string, info *relaycommon.RelayInfo, err error) {
	common.SysError(common.LogText("Gemini cache %s failed: channel_id=%d model=%s error=%v", operation, info.ChannelId, info.UpstreamModelName, err))
}

func cacheTTL(_ Config) time.Duration {
	seconds := geminicache_setting.Get().TTLSeconds
	if seconds <= 0 {
		seconds = 3600
	}
	return time.Duration(seconds) * time.Second
}

func cacheTTLString() string {
	return strconv.FormatInt(int64(cacheTTL(Config{})/time.Second), 10) + "s"
}

// StartRenewLoop keeps one expiry-maintenance goroutine alive until ctx ends.
// The interval is re-read from the setting after every tick.
func StartRenewLoop(ctx context.Context) {
	go func() {
		for {
			interval := renewInterval()
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					<-timer.C
				}
				return
			case <-timer.C:
				RenewLoop(ctx)
			}
		}
	}()
}

func renewInterval() time.Duration {
	minutes := geminicache_setting.Get().RenewIntervalMinutes
	if minutes <= 0 {
		minutes = 5
	}
	return time.Duration(minutes) * time.Minute
}
