# 使用 TypeScript 编写网关 Hook

管理员在系统设置中保存脚本，用户把脚本绑定到自己的 API 密钥。Playground 的临时脚本通过 `POST /pg/hookjs/test` 试运行。开发时在 `hook.ts` 里注册规则，编辑器按权限加载类型声明。脚本不需要导入模块。

## 根据本次会话的实际消费切换模型

示例中的两个模型名需要替换成分组和密钥允许的模型。用户改写模型还需要管理员开启 `user_hook.allow_model_rewrite`。

```ts
request.on({ family: 'conversation', model: 'gpt-6.3-astra' })
  .where((_, ctx) => {
    const usage = ctx.session?.usage
    return usage !== undefined &&
      (usage.costUsd >= 5 || usage.totalTokens >= 500_000)
  })
  .addHook(it => { it.model = 'deepseek-v4.1-flash' })
```

`on` 按字段值匹配，`where` 可以继续添加条件，`addHook` 注册同步或异步处理函数。每个事件按注册顺序执行，每条规则最多运行一次。后续条件读取前面规则修改过的草稿。请在脚本顶层完成注册。在处理函数中修改草稿，或返回类型声明允许的动作。拒绝请求可以返回 `{action:'reject', status:403, message:'...'}`。

网关按原始分组、模型和空键的顺序选择管理员脚本。请求先执行用户脚本，再执行管理员脚本。最终模型受密钥、分组、虚拟模型和协议限制，之后网关选择插件和渠道并计价。已绑定模型的 WebSocket 连接保留模型约束。响应按相反顺序执行。

## 请求和响应使用相同的路由信息

`family`、`operation`、`protocol` 分别标识请求家族、操作和线上协议，定义在 [RelayKit](../relaykit/README.md)。对话规则可以使用 `messages`、`temperature` 和 `max_tokens` 等统一字段。图片、音频、向量、重排、审核、实时、任务、决策及工具分别有独立的字段。只访问模型和路由时，沙箱不加载消息。请求正文或解析后的视图超过 1 MiB 时，脚本仍可按模型匹配和改写，访问完整消息会抛出异常。文件保留在宿主，表单只提供允许修改的文本字段。没有修改时保留原始请求。

| 事件 | 触发条件和可用操作 |
| --- | --- |
| `request` | 入站请求可改写字段或返回路由提示、策略、拒绝和合成回答。用户不能改写请求头。 |
| `upstream.request` | 管理员绑定渠道的 `upstream_request` 模式在转换后运行。可以改正文、非凭据的自定义 X-* 头及目标路径和查询，主机和方法由网关确定。硬预算生效时保留计价模型。 |
| `upstream.error` | 管理员的 `upstream_error` 模式可以返回 `pass`、`retry` 或带消息的 `fail`。 |
| `response` | 对话的只读 `messages` 提供统一消息视图。完整的非流式 JSON 回答可以修改 `body`、响应头或拒绝。用户只能设置 X-Hook-* 头。超过 1 MiB 的回答直接发送。拒绝已生成的回答不会撤销费用。 |
| `stream` 和 `stream.frame` | 前者观察流结束原因、用量等终态，可返回 `annotate`。只有显式注册后者时，网关才把数据帧交给脚本。原始帧见 `data`，可识别的帧还提供 `phase`、`type`、`index` 和 `text`。观察不改变输出与结算。 |
| `redaction` | 密钥脱敏策略中的 `hook_script_key` 指向检测脚本。规则检查 `items` 并向 `matches` 添加范围。替换由网关完成，检测失败时拒绝发送。 |

`ctx.request` 提供只读请求信息。每个脚本的 `ctx.state` 在当前逻辑请求内传递，需可序列化为 JSON 对象，最多 64 KiB。实例池会复用 JavaScript 全局变量，请勿在全局变量保存请求数据。管理员可从 `ctx.config` 读取配置。用户的 `hookUtils` 只提供 SHA-256 和 Base64 编解码。

## 会话用量来自已结算的业务请求

网关在鉴权后按用户、密钥、原始分组及可靠会话标识确定归属。Playground 使用独立身份。客户端可发送 `X-Session-Id` 或 `metadata.session_id`。完整优先顺序见 [identity.go](../service/cachebreakdiff/identity.go)，其中还包含 Claude Code、MCP、线程和亲和标识。跨模型、跨协议复用同一范围。没有可靠标识或读取失败时 `ctx.session` 为 `undefined`，新会话的各项为零。

| `ctx.session.usage` 字段 | 含义 |
| --- | --- |
| `requests` | 已结算的逻辑请求数。子调用与主调用共享一次计数。 |
| `quota`、`costUsd` | 实际扣费和退款后的净额度、按对应换算比例累计的美元金额。 |
| `inputTokens`、`outputTokens`、`totalTokens` | 归一化输入、输出及两者之和。 |
| `cacheReadTokens`、`cacheWriteTokens` | 输入中的缓存读取和写入明细，计算总数时无需再相加。 |

统计从部署后开始，独立于脚本开关、诊断和日志留存。关闭脚本后仍写入统计，省略脚本快照查询。快照不会包含并发在途的预留额度。强制限制使用[请求策略中的硬预算](gateway-intelligence.md)。

异步任务保留提交时的会话归属。开启批次计费时，批次按最终结算结果计入用量。关闭批次计费或没有 Redis 时，管理员节点仍从上游读取批次输出，统计成功行的 token。轮询期限和失败处理见[批次接口](endpoint-coverage.md#批次接口)。

主库以结算操作标识去重并保存事件及汇总。SQL 退款凭据保留原会话和额度换算比例，恢复退款时在同一事务内登记实际保留的费用。

读取会应用尚未汇总的事件，`model.SessionUsageStore.Reconcile` 可根据已保存的事件重建汇总。数据库暂时失败时，网关会重试写入，进程内最多保留 4096 条待补记录，同会话读取时再次补写。资金提交和事件首次落库之间的进程退出可能造成漏记，汇总重建只能恢复已经持久化的事件。

## 网关工具沿用调用方权限

`ctx.tools.search`、`ctx.tools.fetch`、`ctx.tools.safeguard` 的参数对应 [MCP 工具](mcp-server.md)。只有入站业务请求可以调用。管理员和用户都受调用方工具权限、分组、预算及网关网络策略约束。管理员需按需开启 `user_hook.enabled` 和默认关闭的 `user_hook.allow_search`、`user_hook.allow_fetch`、`user_hook.allow_safeguard`。模型改写、合成回答和渠道过滤分别受 `allow_model_rewrite`、`allow_respond` 和 `allow_routing_hints` 管理。

```ts
request.on({family:'conversation'}).addHook(async (_, ctx) => {
  const page = await ctx.tools.fetch({url:'https://example.org/', max_chars:1024})
  ctx.state.title = page.title
})
```

每次脚本执行最多调用 3 次，工具等待总预算为 15 秒，单次参数和结果各不超过 64 KiB。工具在原请求内独立结算，渠道重试不重放入站脚本。工具不可用、超时或失败时 Promise 被拒绝。草稿调用只返回模拟结果，不产生工具费用。

具有根管理员权限的调用方可向 `PUT /api/option/batch` 提交以下配置，同时启用用户脚本、模型改写和搜索。只需按费用降级模型时可省略搜索选项。渠道、用户和密钥原有的权限限制仍然生效。

```json
{
  "options": [
    {"key": "user_hook.enabled", "value": true},
    {"key": "user_hook.allow_model_rewrite", "value": true},
    {"key": "user_hook.allow_search", "value": true}
  ]
}
```

## 编辑器与运行环境

管理员保存接口 `PUT /api/option/hookjs` 在发布前检查语法，失败时返回字段和行号。用户脚本保存在 `user_hooks`，使用 `revision` 控制并发修改。Monaco 提供严格类型检查。外部 IDE 只需加载对应权限的 `types.global.d.ts` 或 `types.user.d.ts`。修改 `web/scripts/hook-types.d.ts.in` 后从仓库根目录运行 `node web/scripts/generate-hook-types.mjs`，同步编辑器与下载接口的声明。

Go 版 esbuild 将 TypeScript 转成 JavaScript。QuickJS 在 wazero 的 WASI 沙箱执行，通过宿主函数完成受控调用，随后继续执行 Promise。管理员实例内存上限为 64 MiB，默认执行时间 200 毫秒。用户实例为 16 MiB 和 100 毫秒，源码上限 32 KiB，每进程最多驻留 64 个用户脚本和并发执行 8 个用户调用。工具等待单独计时。

构建时启用 `hookjs_wasi`。重建沙箱时使用 Emscripten 7.0.1 执行 `sh pkg/hookjs/wasm/build.sh`。从仓库根目录运行 `go test -tags hookjs_wasi ./pkg/hookjs/... ./middleware/... ./service/redaction/... ./service/mcp/...` 检查脚本契约。
