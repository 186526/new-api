# 管理员可以在请求策略中配置路由、预算和协议回放

## 网关按整份策略校验和保存配置

根管理员在请求策略的路由页编辑 JSON。接口 `GET /api/option/request_policy` 返回 `data.options`。保存时使用 `PATCH /api/option/request_policy`，把整个策略对象序列化一次，放入 `options["gateway_policy.rules"]` 字符串。一次提交中的任一选项校验失败时，数据库和运行中的策略均保持原值。其他节点按已有选项同步周期更新。

以下示例使用假设已在 `default` 分组配置的模型、令牌编号和价格。管理员应先确认模型可用性与费用上限。调用方将虚拟模型名称 `coding-auto` 填入普通的 `model` 字段或 Gemini 路径。

```json
{
  "enabled": true,
  "public_fetch": false,
  "summary_model": "chat-small",
  "summary_group": "default",
  "health": true,
  "cache_diff": true,
  "replay": true,
  "sample_percent": 1,
  "shadow_quota": 0,
  "intent_model": "jev-latest",
  "intent_group": "default",
  "routes": [{
    "name": "coding-auto",
    "groups": ["default"],
    "token_ids": [42],
    "prune": true,
    "peak_start": 18,
    "peak_end": 22,
    "members": [
      {"model": "chat-small", "context": 32768, "cheap": true},
      {"model": "code-large", "context": 131072, "vision": true}
    ]
  }],
  "limits": [
    {"group": "default", "round": 25000},
    {"token_id": 42, "session": 250000}
  ]
}
```

总开关、健康调度、缓存定位和回放采集默认开启。成功样本默认按会话抽取 1%。默认值不包含模型、虚拟路由、费用限制和真实回放额度。仅开启总开关不会发起付费判定、摘要或真实回放。策略对象中省略的字段恢复默认值。将 `gateway_policy.rules` 设为字符串 `"{\"enabled\":false}"` 可以关闭这些能力。

## 网关在选渠前确定实际模型

用户脚本、管理员脚本以及分组权限先约束请求。虚拟模型与实际成员都须获得令牌授权，并在允许的分组中可用。`groups` 和 `token_ids` 为空时不额外限制相应维度。成员按配置顺序匹配，至少需要一个没有标记 `cheap` 的强模型，成员不能再次指向虚拟模型。模型列表按当前用户权限展示可用别名。

网关先筛选图片能力与上下文容量。`context` 表示可用 token 总数，筛选时包括请求的最大输出。脚本已明确指定具体成员时跳过付费判定。标题任务的 `metadata.call_type` 可取 `title_generation` 或 `worktree_title`。标题和明确的简单任务优先使用低价成员，复杂任务通常选用强模型。网关使用进程本地时间解释高峰时段，起点包含、终点不含，支持跨午夜。高峰时段可以优先使用可用的低价成员，判定失败时仍要求强模型。WebSocket 在首个请求后沿用连接绑定的模型和渠道。

`intent_model` 使用 System One 的 `jev` 渠道。网关按用户、令牌、分组和会话合并并发判定，30 分钟内最多发起一次。没有可靠会话、任务改变、超时或结果不确定时保留原工具历史并使用强模型。判定总超时为 5 秒。Redis 使多实例共享判定，未启用 Redis 时使用进程内记录。计数接口只读取现有判定。

开启 `prune` 后，判定请求最多附带七组旧工具调用和结果的相关性问题。程序只删除判定明确且任务、工具 ID 和内容摘要都匹配的完整配对。最近两条消息、签名和推理状态、无法配对或存在重复 ID 的记录保留。管理员可以在日志 `other.admin_info.virtual_model` 查看别名、成员、原因及移除数量。主请求按实际模型结算，判定按自身用量计入同一调用方的预算。

## 硬预算在发送前预留费用

`limits` 使用网关内部额度单位。单条规则中的 `group` 与 `token_id` 同时生效，省略表示不限该项。多条命中规则分别取最小的非零 `round` 和 `session`。前者限制一个请求及其内部调用，后者限制相同会话的累计支出。至少设置一个正上限。Redis 中的会话支出独立于 30 分钟的诊断记录，使用新的会话 ID 会开始新的会话。

网关按输入、最大生成数、候选数、价格阶梯、缓存和工具费用估算上界。渠道参数覆盖和出站脚本运行后再次校验。受硬预算限制的请求必须在计价前选定模型。渠道脚本更改正文或 Gemini 路径中的模型时，网关会拒绝发送。重试复用预留。网关使用同一轮次下不同的内部调用编号区分独立计费，合并计费的上下文压缩沿用主请求结算。正常结算按实际消费释放多余预算。钱包和订阅仍走现有的预扣与退款流程。

硬预算要求可用的共享 Redis。会话预算还要求客户端提供稳定的会话标识。按量计价时请明确设置协议对应的最大输出参数。外部引用、缺少输出上限、价格表达式无法计算上界等情况可能触发拒绝。网关在预算不足时返回 403，在信息不足时返回 400，在预算存储不可用时返回 503。运维时应保护预算记录免受提前淘汰。网关会在结算校验和预留释放失败时短暂重试。Redis 持续不可用时，网关会记录错误并保留未释放的预留。恢复 Redis 后，管理员需要核对未完成的预留与资金流水。

## 抓取工具支持条件请求和按需摘要

`POST /v1/tools/fetch` 的请求示例如下。

```json
{"url":"https://example.org/manual","summary":true}
```

Local Fetch 复用整页内容。新鲜期受渠道 TTL 和源站缓存指令约束。带 `ETag` 或 `Last-Modified` 的记录可在新鲜期结束后用于条件请求。源站返回 304 时续用正文，200 时替换。受保护请求跳过缓存与并发合并。默认按用户和分组隔离，`public_fetch` 允许匿名、无查询参数的公共 GET 在用户间复用。包含 Cookie、声明私有或禁止存储、以及带无法匹配的 `Vary` 的响应不进入共享缓存。

`summary: true` 与显式 `offset`、`max_chars` 互斥，即使 `offset` 为 0 也会返回 400。网关在分页前按标题或代码声明切分整页，每段最多 40,000 个字符，页面超过 400,000 个字符时回退。摘要按段调用有权限的 Chat 模型，每段最多生成 512 个 token，单段超时 20 秒，总超时 60 秒。结果保留 `title` 和 `content`，各段的 `[offset=… max_chars=…]` 可以直接用于读取原文。`summary` 返回 `generated`、`cached` 或 `fallback`。回退沿用原文分页和代码大纲。抓取按原规则结算，只有实际发生的模型调用产生摘要费用，部分段落已完成时其费用保留。摘要缓存按租户、正文、模型、分组和提示词版本隔离。

## 健康权重只影响同优先级的可用渠道

根管理员通过请求策略的渠道健康页或 `GET /api/option/gateway_health` 查看趋势、最近失败、首个有效输出耗时、基础权重、实际权重和额度窗口。统计按渠道、实际模型与请求协议分开。渠道脚本换模后，健康样本归入改写后的模型。选渠时网关只能依据当时已知的模型映射查找健康记录。心跳和空角色声明不计为首个输出。有效工具调用、内容限制和合法拒答按协议识别。HTTP 200 的 HTML 页面、空内容、无效 JSON、缺失必要结束事件计入失败。客户端取消和本地拒绝不参与。

最近十分钟达到 20 个有效样本后，失败率达到 10% 或 30% 时，权重分别乘以 0.5 或 0.1。最近三次有效输出延迟连续高于历史第 90 百分位的三倍时，权重再乘以 0.5。样本过期后权重自动恢复。管理节点发布 Command Code、Antigravity 和 Mistral 额度窗口。仅对账户、账本与模型匹配，剩余额度至少 10%，一小时内将重置且没有降权的渠道乘以 1.5。多密钥的合计额度不作为单个密钥的可用额度。固定渠道、严格会话绑定、禁用状态和重试排除规则保持生效。

## 缓存定位只比较有可靠标识的会话

客户端可提供 `X-Session-Id`、`X-Claude-Code-Session-Id`、线程标识或 `metadata.session_id`。Mistral 的 `X-Affinity` 根标识和子会话共同组成会话键。用户名下的不同令牌和分组互相隔离。网关比较本轮和上次成功请求的工具定义、系统提示、消息和内容块，只保留带密钥的摘要。失败尝试不替换基线，并发请求按开始序号提交。比较记录保留 30 分钟，无可靠标识、受保护请求或超出采集边界时跳过。

管理员日志中的 `other.admin_info.cache_break` 分别报告 `input` 和 `output` 的首次差异路径、变化类型和相同块数。另列出模型、渠道、协议和上游密钥是否变化。网关优先从渠道脚本处理后的 Gemini 路径或请求正文读取实际出站模型。`cache_read_tokens` 为 0 表示上游明确报告读取量为零，空值表示没有可用证据。前缀相同仍可能遇到过期或最小缓存长度限制。

## 管理员可以在工作台检查和重放脱敏快照

网关在入站脚本前、协议转换后和渠道脚本后采集结构，记录各次尝试。HTTP 使用独立正文游标，WebSocket 采集发送帧，Bedrock SDK 的逻辑请求以 `logical` 标记。异常、重试和转换诊断请求保留快照，成功请求由 `sample_percent` 控制。0 表示只保留异常和诊断，100 表示全部进入采样。日志通过 `other.admin_info.replay_id` 关联快照。

快照只保留协议允许的结构，替换正文和标识符，移除凭据、签名、文件及敏感地址。受保护、脱敏失败或超过 2 MiB 的请求仅保留元数据。快照和回放报告使用由 `CRYPTO_SECRET` 派生的密钥加密，保留七天。所有管理和代理节点必须共享密钥与 Redis。更换密钥会使原记录无法解密。未使用 Redis 时本机缓存各保留至多 128 条、32 MiB，重启后清空。

| 接口 | 管理员可以执行的操作 |
| --- | --- |
| `GET /api/replays?limit=50` | 列出最近快照，允许 1 至 100 条。 |
| `GET /api/replays/:id` | 读取输入及每次尝试的 `converted` 和 `outbound`。 |
| `POST /api/replays/runs` | 创建离线或真实回放任务。 |
| `GET /api/replays/runs/:id` | 读取状态、逐条结果及渠道对比。 |
| `DELETE /api/replays/runs/:id` | 请求终止正在运行的任务，已发出的请求仍可能产生费用。 |

在管理员日志中按 JSON 路径查看差异，导入工作台后可以编辑脱敏请求、选择分组与渠道并手动发送。导入本身不调用模型，正文不进入 URL 或浏览器持久化存储。手动发送经 `/pg/chat/completions`、`/pg/responses`、`/pg/messages` 或 `/pg/v1beta/models/{model}:generateContent`，Gemini 也接受 `streamGenerateContent`。工作台使用登录会话，消费计入该账户。仅管理员会话可用 `X-Playground-Channel` 指定具备所选分组和模型权限的渠道。

## 影子回放使用独立任务和测试额度

离线任务的请求体为 `{"mode":"offline","snapshot_ids":["sample-id"]}`。网关使用当前 RelayKit 对比录制的转换结果，结合固定的合成上游事件检查流式输出。需要显式跨版本比较时，在可信构建环境使用兼容的旧版 RelayKit 编译 `go build -o /opt/new-api/replay-baseline ./service/replay/cmd/replay-baseline`，在管理节点将 `GATEWAY_REPLAY_BASELINE` 设为该可执行文件的绝对路径。该程序接受 `-report` 协议，使用隔离的子进程，支持 Linux amd64 和 arm64。网关不从调用方接收程序路径。离线任务不会连接模型渠道。

真实渠道任务的示例使用两个同会话样本和两个独立测试渠道。

```json
{"mode":"live","snapshot_ids":["turn-a","turn-b"],"channel_ids":[11,12],"warmup":true,"max_quota":10000}
```

真实回放支持启用中的 OpenAI、Anthropic、Gemini、DeepSeek、Mistral、vLLM 和 SGLang 文本渠道。渠道必须提供可直接使用的密钥、通过地址检查的公网 HTTPS 端点和可计算费用上界的模型。任务使用首个可用密钥，不推进生产请求的密钥轮询位置。任务不跟随重定向。

真实回放要求管理节点配置正数 `shadow_quota` 且 Redis 可用。该值是按 UTC 日计算的共享测试额度，`max_quota` 进一步限制单次任务。每次调用按价格上界预留，已发送的预留不再重复使用。真实上游会计费。任务不消耗生产用户余额，不改动生产亲和性、参数学习和健康统计，不执行外部工具。网关只发送结构化占位文本和本地函数声明，限制输出为 64 个 token。单条探测正文不得超过 32 KiB，超时 15 秒。

每个管理进程最多同时运行两个任务，单个任务限时两分钟，最多八个快照、四个渠道，真实请求组合最多十六个。首个渠道是基准。预热模式要求同一可靠会话，按录制时间发送，最后一轮用于测量，其余轮次只预热。报告区分请求中的工具声明与响应中的实际调用，展示状态、结束事件、缓存字段、用量、费用试算和首个有效输出延迟的分布与差值。非流式完整读取时间不参与首个输出统计。

## 离线样本由现有测试命令执行

仓库根目录的 `make test` 包含 RelayKit。仅运行协议回归时，在 `relaykit/` 执行 `GOWORK=off go test -count=1 ./relayconvert -run '^TestGolden'`。四种协议的请求、响应、流事件各覆盖十二个跨协议方向。客户端样本位于 `relaykit/relayconvert/testdata/clients/`，记录 Claude Code、Codex、OpenCode 和 Gemini CLI 版本、采集方式与清理范围。客户端发出的请求来自隔离环境，上游回答由本地服务生成。额外合成用例放在 `synthetic/`，不标为真实抓包。

在仓库根目录执行 `go test -tags hookjs_wasi ./relay/channel -run '^TestGatewayObservationAfterChannelScript
`，可以用本地模拟上游检查渠道脚本改写后的模型、最大输出和快照内容。
