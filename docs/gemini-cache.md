# Gemini 显式内容缓存

Gemini 的显式缓存把一段较长提示保存为 `cachedContents` 资源，后续请求通过 `cachedContent` 引用该资源，并在用量中报告 `cachedContentTokenCount`。网关只在 Google Gemini 渠道上使用这项能力，并把它与普通提示词断点缓存分开管理。

## 设计行为与当前接线

显式缓存需要全局 `gemini_cache_setting` 的 `Enabled` 与渠道设置 `gemini_explicit_cache` 同时开启。全局设置组包含 `Enabled`、`TTLSeconds`、`RenewIntervalMinutes` 与 `MinimumTokens`，由 `setting/geminicache_setting/config.go:15-58` 注册。渠道字段位于 `relaykit/dto/channel_settings.go:23-26`。全局开关与渠道开关默认都关闭。门控只接受 `constant.ChannelTypeGemini`，其它渠道类型继续发送普通请求；同一渠道进入适配器后仍取决于上游是否接受 `cachedContents`（`service/geminicache/attach.go:21-28`）。

Gemini 适配器在请求转换时调用 `geminicache.Attach`（`relay/channel/gemini/adaptor.go:48-54`）。`main.go:152-155` 在 `common.RunsAdmin()` 分支调用 `geminicache.StartRenewLoop`，该函数按 `renew_interval_minutes` 重复执行续期检查。

## 最小前缀

`MinimumTokens` 按模型名返回 1,024 与 4,096 两个阈值：`gemini-2.5` 系列为 1,024 token，`gemini-3` 系列为 4,096 token，其它模型返回零（`service/geminicache/key.go:38-50`）。`Attach` 使用最终发往上游的模型名，在去掉当前轮后的稳定前缀上估算 token；低于阈值时网关不创建缓存（`service/geminicache/attach.go:29-43`）。

全局设置还提供 `minimum_tokens` 覆盖值，正数覆盖模型表，零保留上表（`setting/geminicache_setting/config.go:24-33`，`service/geminicache/attach.go:33-39`）。

## 缓存键

缓存键由渠道 ID、上游模型与稳定前缀摘要组成，Redis 格式为 `newapi:gemini_cache:<channelID>:<model>:<digest>`（`service/geminicache/key.go:33-36`）。前缀摘要把模型名、system instruction 与按输入顺序序列化的 Gemini 内容写入 SHA-256，因此不同渠道、不同模型或不同前缀不会共享资源（`service/geminicache/key.go:68-98`）。

缓存覆盖 system instruction 与最后一个 content 之前的对话。`Attach` 把该前缀交给 `Create`，命中记录时把资源名写入 `cachedContent`，并从 `contents` 中删掉已经覆盖的前缀，只把当前轮交给上游（`service/geminicache/attach.go:40-57`、`:78-85`）。

## 创建、复用与失效

未命中资源时，`Create` 向 `/cachedContents` 发送模型、内容、system instruction 和 TTL，成功后在 Redis 保存资源记录（`service/geminicache/client.go:42-78`）。已有记录直接复用。创建失败时本次请求保留普通文本，不阻止模型回答（`service/geminicache/attach.go:48-53`、`:65-71`）。

新建资源的请求 TTL 与续期请求的 TTL 都来自 `gemini_cache_setting.ttl_seconds`，默认值为 `3600` 秒（`setting/geminicache_setting/config.go:19-33`、`service/geminicache/attach.go:100-109`、`service/geminicache/client.go:42-48`、`:96-100`）。

资源记录保存资源名、模型、上游过期时间、创建时间与最后使用时间。`Lookup` 忽略 Redis 中缺失、无法解码或已经过期的记录（`service/geminicache/resource.go:53-78`）。成功复用时 `Attach` 更新最后使用时间与 Redis 记录寿命（`service/geminicache/attach.go:55-61`、`service/geminicache/resource.go:80-98`）。

续期策略只处理最近 10 分钟内使用过的资源。使用时间在 10 分钟内时 `PlanAction` 选择续期，超过 30 分钟时选择删除，介于两者之间保持原记录（`service/geminicache/resource.go:38-47`）。`RenewLoop` 用 Redis `SetNX` 取得两分钟分布式锁，只有取得锁的进程检查记录并执行 PATCH 或 DELETE（`service/geminicache/resource.go:158-198`）。`StartRenewLoop` 按 `renew_interval_minutes` 重复调用该函数（`service/geminicache/attach.go:112-138`）。`main.go:152-155` 由 `common.RunsAdmin()` 分支启动该循环。

## 计费

缓存命中时，Gemini 用量元数据中的 `cachedContentTokenCount` 已经进入统一计费用量，`BillingUsage` 把它映射为缓存读取 token（`relaykit/dto/gemini_response.go:83-94`、`relaykit/dto/billing_usage.go:333-346`）。创建缓存与保存资源所需的计费只有在定价表和计费代码提供对应价格后才能发生；当前 `service/geminicache/` 没有创建或存储计费接口，定价表、消费日志统计与调用者账单也没有对应实现，因此当前代码不向调用者收取这两项费用。
