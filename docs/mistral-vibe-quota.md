# Mistral 月度额度查询

Mistral 的套餐包含两项互相独立的月度额度，都在每月第一天重置：

| 额度 | 谁的请求消耗它 | 应答字段 |
| --- | --- | --- |
| API / Studio | 不带归因的请求 | `api_budget` |
| Vibe Code | 请求体带归因的请求 | `vibe_budget` |

额度直接用渠道的 Key 读取，不需要额外的账号文件、Cookie 或 Secret。渠道 Key 就是这把渠道计费所在的凭据，New API 按渠道的 Key 读取额度，并把结果写回该渠道的余额。

## 数据来源

`GET https://api.mistral.ai/v1/billing/budget`，带渠道自己的 Key：

```
Authorization: Bearer mstrl_…
```

```json
{"vibe_budget":{"usage_percentage":1.3,"initial_budget":150.0,"currency":"USD","reset_at":"2026-12-01T00:00:00Z","payg_enabled":false},
 "api_budget":{"usage_percentage":100.0,"initial_budget":15.0,"currency":"USD","reset_at":"2026-12-01T00:00:00Z","payg_enabled":false}}
```

应答报的是这把 Key 计费所在套餐的额度，两侧各自带 `usage_percentage` 与 `initial_budget`：

- `vibe_budget` 是「Included Vibe & Studio usage」，Vibe 与 Studio 共用这一份。
- `api_budget` 是同一套餐的 API 额度。不带金额的一侧不算额度：`initial_budget` 缺失或为 0 的 `api_budget` 会被丢弃，所以只报 Vibe 一侧的套餐只会显示一条额度。
- 应答里没有可用于计算余额的金额时（例如只报百分比），窗口指标照常发布，但渠道余额不写：`applyMistralChannelBalance` 返回「has no plan amount」，渠道继续保留上一次的余额并记一条日志，不会写 0 掩盖问题。应答连一侧百分比都没有时，这次读取判为失败。

`initial_budget` 由应答自己给出，因此渠道不需要配置套餐金额。读取地址可用环境变量 `MISTRAL_QUOTA_API_BASE_URL` 覆盖，用于测试仓或自建代理；除此之外没有与额度相关的环境变量、Secret 或配置文件。

根据 [Mistral 官方订阅说明](https://docs.mistral.ai/admin/billing-usage/subscriptions)，第三方编程工具及应用的请求应计入 API 额度，使用与实际客户端身份不符的归因信息可能导致请求被拒绝或账号受到限制。

## 额度归属由请求体决定

不带 `metadata` 的请求一律记在 API 额度上。API 额度用尽后返回：

```
HTTP 402 {"object":"error","message":"API budget exhausted.","type":"billing_api_budget_exhausted","code":"2303"}
```

Vibe Key 本身不决定归属，服务端只看请求体是否带归因。请求体带归因后才记在 Vibe 额度上：

```json
{"metadata":{"call_source":"vibe_code","call_type":"main_call"}}
```

是否写这两个字段由渠道设置 `mistral_billing_ledger` 决定：`vibe` 固定记在 Vibe 额度上，`api` 固定记在 API 额度上，`auto`（含未设置）先记在 Vibe 额度上，收到 402 后改记 API 额度。旧版布尔开关 `mistral_vibe_attribution` 只在渠道自该设置出现后没有保存过时仍被读取。

包体大小、`User-Agent`、`stream`、`reasoning_effort` 都不影响归属判定。套餐里没有的模型返回 403 `tier_not_allowed`，与额度无关；Vibe 额度用尽返回 402 `billing_vibe_budget_exhausted`。

## 刷新与余额

后台每 5 分钟读取一次全部 Mistral 渠道（`type=42`）的额度，包括管理员手工禁用的渠道：通用的渠道余额扫描只看启用渠道和因余额被禁用的渠道，手工禁用的渠道要靠这条循环保持余额与指标不陈旧。

这条循环不跳过多 Key 渠道（与通用扫描不同）：每个渠道只用它自己的第一把 Key 读取，多 Key 渠道的余额因此只反映第一把 Key 的套餐。两条写路径先按渠道 id 取同一把进程内锁，取不到锁的一方本轮跳过该渠道，避免旧数据覆盖新数据。

读取周期 5 分钟、单次请求超时 30 秒，最坏滞后 330 秒，低于告警 `NewAPIUpstreamQuotaStale` 的 600 秒阈值。

每次读取同时做三件事：

1. 把渠道余额写进 `balance` 字段。余额取各侧剩余额度中的最大值：`initial_budget * (1 - usage_percentage/100)`，只计带金额的一侧。一侧耗尽而另一侧仍有剩余时，渠道不会因余额为 0 被停用；两侧都耗尽才写 0。
2. 发布 `newapi_channel_balance_usd`。
3. 发布 `newapi_upstream_quota_remaining_ratio`，每个额度窗口一条：

| scope | window | 含义 |
| --- | --- | --- |
| `vibe` | `monthly` | Vibe 与 Studio 共用的月度额度剩余比例 |
| `api` | `monthly` | 同一套餐 API 额度的剩余比例，套餐没有 API 金额时不发布 |

本轮不再出现的窗口（例如某次应答不再带 `api_budget`）会被删除，不会停在旧值上。

## Key 缺失或被拒

- 渠道没有 Key 时，读取返回错误并记日志，不写余额 0：余额 0 会让通用扫描把渠道停用，而实际原因只是没配 Key。额度弹窗显示「This channel has no key, so its Mistral usage cannot be read」。
- Key 被上游以 401 或 403 拒绝时，返回 `MistralQuotaAuthError` 并指明被拒的是 `API key`，渠道维持上一次的余额与状态。额度弹窗显示「Mistral rejected this channel's key; update the channel key」。
- 其他上游错误（非 2xx、超时、应答连一侧百分比都没有）只记日志并跳过本轮，不写余额。

## 查询弹窗

管理端渠道列表的「额度」按钮请求 `GET /api/channel/:id/mistral/usage`：读取渠道行（含 Key）后用这把 Key 读一次额度，按套餐侧逐条返回，通常是 `vibe` 与 `api` 两条，只读不写。渠道行必须带 Key 加载（`GetChannelById(id, true)`），否则读不到 `key` 列。
