# 使用 TypeScript 编写网关 Hook

网关 Hook 用 TypeScript 规则读取、修改或拒绝请求，也可以检查响应、流式终态和脱敏结果。用户 Hook 绑定到 API 密钥后生效，管理员 Hook 对本网关的业务请求生效。

## 启用用户 Hook

超级管理员打开 **控制台 → 管理员 → 网关 Hook**，默认进入 **用户 Hook** 设置页。打开 **启用用户 Hook**，选择 **允许的分组**，再点击 **保存更改**。分组留空时对所有分组开放。选择分组后，只有这些分组的用户可以创建脚本，或在密钥上绑定、启用和切换脚本。

设置页将开关、分组、执行时间、源码大小、脚本数量和六项能力中有变更的字段一起提交给 `PUT /api/option/batch`。数据库事务成功后，当前节点一次性更新用户 Hook 权限，其他节点在配置同步时生效。校验或写入失败时原权限保持不变，可以在当前页面重试。

用户打开 **控制台 → 常规 → 用户 Hook**，点击 **新建脚本**，填写名称并编辑脚本。草稿可直接试运行，点击 **保存** 后才会加入脚本列表。创建时关闭 **启用** 可将脚本保存为停用状态。

脚本的 **脚本模式** 选择 **网关** 时，到 **API 密钥** 的 **网关 Hook** 中选择该脚本并打开 **启用脚本**，保存密钥后脚本才会在请求进入网关前运行。**网关 Hook** 绑定作用于整个 API 密钥，使用这个密钥的所有客户端都会执行同一个脚本。脚本模式选择 **脱敏** 时，在 **API 密钥** 的脱敏设置中通过 **附加匹配的 Hook 脚本** 选择该脚本。

关闭 **启用用户 Hook** 后，用户不能新建脚本或新增密钥绑定，已保存的密钥绑定和脚本保留但不再执行。管理员再次启用开关后，原有绑定恢复执行。

## 管理员入口

- 超级管理员点击 **Hook 脚本** 进入全局脚本编辑器，点击 **用户 Hook** 返回权限设置。原有的 `/system-settings/hooks/scripts` 书签仍直接打开编辑器。
- 推理尾模型、文本工具调用恢复、流重复检测和本地抓取 User-Agent 位于 **控制台 → 管理员 → 系统设置 → 模型 → 模型请求处理**。

管理员脚本保存在 `global.hookjs` 的 `fields[].script`。保存接口会先编译规则，再写入配置。在线编辑器加载 `types.global.d.ts` 或 `types.user.d.ts`，外部编辑器也使用相同权限的声明文件。

## 执行顺序与权限

请求进入网关后，先运行用户脚本，再运行管理员脚本。管理员规则能看到用户脚本修改后的草稿。响应返回时顺序相反，用户脚本最后看到管理员脚本处理过的回答。

最终模型仍受 API 密钥、用户分组、虚拟模型和协议限制。模型改写发生在选渠和计价之前，网关会重新检查权限。已绑定模型的 WebSocket 连接不会因为脚本改写而换成另一个模型。

用户脚本只能收紧管理员定义的权限。请求头改写、渠道绑定和路由提示等能力需要管理员开启对应选项，越权修改会被忽略并记录原因。

## 注册规则与事件

在编辑器右上角点击 **全屏编辑**，按 `Esc` 或点击 **退出全屏** 返回原位置。菜单或补全列表打开时，第一次按 `Esc` 会先关掉列表。切换时保留草稿、选区和撤销记录。

输入 `request.on({` 后按 `Ctrl+Space` 查看匹配字段。指定 `family: 'conversation'` 后，`where` 和 `addHook` 中的 `it.` 会提示 `messages`、`temperature` 等对话字段。省略筛选条件时，`it.` 只提示所有请求共有的字段。可以先判断 `it.family` 再访问具体字段。

旧版顶层函数仍可执行。编辑器和下载的声明文件会标记弃用。迁移时使用事件回调的 `it` 访问草稿，使用 `ctx.request` 读取请求信息。回调参数与旧函数的 `input` 结构不同。

| 旧入口 | 注册事件 |
| --- | --- |
| `requestHook` | `request.on().addHook(...)` |
| `responseHook` | 非流式响应使用 `response.on().addHook(...)`，流式终态使用 `stream.on().addHook(...)` |
| `redactHook` | `redaction.on().addHook(...)` |
| `upstreamRequestHook`、`upstreamErrorHook` | 管理员分别使用 `upstream.request.on().addHook(...)`、`upstream.error.on().addHook(...)` |
| `hook` | 根据实际处理的事件分别注册回调 |

脚本顶层用 `request.on()` 注册匹配条件，用 `where()` 添加条件，用 `addHook()` 注册同步或异步处理函数。每个事件按注册顺序运行，每条规则最多运行一次。

```ts
request
  .on({ family: 'conversation', model: 'gpt-6.3-astra' })
  .where((_, ctx) => {
    const usage = ctx.session?.usage
    return (
      usage !== undefined &&
      (usage.costUsd >= 5 || usage.totalTokens >= 500_000)
    )
  })
  .addHook(it => {
    it.model = 'deepseek-v4.1-flash'
  })
```

示例中的模型需要替换为分组和密钥允许的名称。用户脚本改写模型时，还需要管理员在 **网关 Hook → 用户 Hook** 打开 **允许模型改写**。

| 事件 | 使用方式 |
| --- | --- |
| `request` | 读取或改写入站请求，返回拒绝、直接回答、策略或路由提示。 |
| `upstream.request` | 管理员渠道脚本在协议转换后修改正文、自定义请求头、目标路径和查询参数。 |
| `upstream.error` | 管理员渠道脚本决定放行、重试或终止上游错误。 |
| `response` | 检查非流式回答，可以修改正文或响应头。 |
| `stream` | 观察结束原因、终态和用量，返回 `annotate` 写入日志说明。 |
| `stream.frame` | 在规则明确注册时处理每个数据帧。未注册的脚本不会接收逐帧内容。 |
| `redaction` | 检查脱敏项并返回需要隐藏的 UTF-16 区间。 |

`family`、`operation` 和 `protocol` 分别表示请求家族、操作和线上协议。对话规则可以使用统一的消息、采样和工具字段。只有访问模型与路由时，沙箱不会加载完整消息。大于 1 MiB 的正文仍可按路由匹配和改写，读取完整消息会抛出异常。没有改写时，网关保留原始请求。

`ctx.state` 在当前逻辑请求内传递，需要是 JSON 对象，最大 64 KiB。实例池会复用 JavaScript 全局变量，不要在全局变量中保存请求数据。管理员脚本可以读取 `ctx.config`。用户脚本只能使用基础编解码与哈希工具。

## 使用会话累计用量

`ctx.session.usage` 只读，汇总已经结算的同一会话请求。网关按用户、密钥、原始分组和可靠会话标识确定归属。客户端可以提供 `X-Session-Id` 或 `metadata.session_id`，其余识别方式见 [identity.go](../service/cachebreakdiff/identity.go)。

| 字段 | 含义 |
| --- | --- |
| `requests` | 已结算的逻辑请求数。子调用与主请求只计一次。 |
| `quota`、`costUsd` | 退款后的净额度和累计费用。 |
| `inputTokens`、`outputTokens`、`totalTokens` | 归一化 token 用量及总量。 |
| `cacheReadTokens`、`cacheWriteTokens` | 缓存读取和写入的明细。 |

新会话从零开始。没有可靠会话标识或统计读取失败时，`ctx.session` 为 `undefined`。统计不包含正在并发执行、尚未结算的预留额度。需要阻止并发请求突破上限时，使用[请求策略中的硬预算](gateway-intelligence.md)。

异步任务完成后归入提交时的会话。Playground 有独立的身份范围，不能读取线上用户会话的累计费用。

## 调用网关工具

`ctx.tools.search`、`ctx.tools.fetch` 和 `ctx.tools.safeguard` 的参数与 [MCP 工具](mcp-server.md)相同。工具只在入站业务请求阶段可用。

```ts
request.on({ family: 'conversation' }).addHook(async (_, ctx) => {
  const page = await ctx.tools.fetch({
    url: 'https://example.org/',
    max_chars: 1024,
  })
  ctx.state.title = page.title
})
```

调用受原调用方的工具权限、分组、预算和网关网络策略限制。用户使用搜索、抓取和内容审核工具时，管理员需要在 **网关 Hook → 用户 Hook** 分别打开 **允许网关搜索**、**允许页面抓取** 和 **允许内容审核**。改写模型、直接回复和路由提示分别由 **允许模型改写**、**允许直接回复** 和 **允许路由提示** 控制。

每次执行最多调用 3 次工具，总等待预算为 15 秒，单次参数与结果各不超过 64 KiB。工具调用单独结算，渠道重试不会重放入站脚本。超时会拒绝 Promise，草稿测试只返回模拟结果，不产生费用。

## 编辑器与沙箱

超级管理员通过 `PUT /api/option/hookjs` 保存全局脚本。用户页面通过 `GET /api/user/hooks/guardrails` 读取全站开关 `enabled` 和当前账户的可用状态 `available`。旧节点未返回 `enabled` 且当前账户不可用时，页面只提示暂不可用。用户脚本保存在 `user_hooks`，使用 `revision` 防止覆盖他人修改。Monaco 提供严格类型检查。修改 `web/scripts/hook-types.d.ts.in` 后，从仓库根目录运行 `node web/scripts/generate-hook-types.mjs` 更新在线声明。

Go 版 esbuild 将 TypeScript 转换为 JavaScript。QuickJS 运行在 wazero 的 WASI 沙箱中，通过受控宿主函数执行异步工具调用。管理员实例内存上限为 64 MiB，默认执行时间 200 毫秒。用户实例内存上限为 16 MiB，执行时间 100 毫秒，源码上限 32 KiB。每个进程最多驻留 64 个用户脚本，并同时执行 8 个用户调用。

构建时启用 `hookjs_wasi`。重建沙箱时使用 Emscripten 7.0.1 运行 `sh pkg/hookjs/wasm/build.sh`。Hook 契约测试使用以下命令。

```bash
go test -tags hookjs_wasi ./pkg/hookjs/... ./middleware/... ./service/redaction/... ./service/mcp/...
```

## 在 Playground 试运行

Playground 聊天输入框左下角工具栏中的 **临时 Hook** 可以对即将发出的请求试运行草稿。测试通过 `POST /pg/hookjs/test` 执行，遵守用户级限制，不保存脚本，也不产生费用。结果显示处理方式、返回内容和脱敏命中的区间。

## 故障排查

| 现象 | 处理 |
| --- | --- |
| 保存时提示语法错误 | 按编辑器标出的字段和行号修改后重新保存。 |
| 用户 Hook 未启用 | 超级管理员可以从提示页直接进入设置，打开 **启用用户 Hook** 并保存。 |
| 所在分组未开放用户 Hook | 请联系超级管理员检查 **允许的分组**。 |
| 设置加载失败 | 点击 **重试** 重新获取权限状态。 |
| 用户脚本绑定后没有执行 | 确认脚本模式为 **网关**，已在当前 API 密钥的 **网关 Hook** 中选中并打开 **启用脚本**，保存后再确认脚本自身的 **启用** 开关已打开。 |
| 模型改写没有生效 | 检查最终模型是否在密钥、分组和虚拟模型允许的范围内。 |
| 工具调用被拒绝 | 检查对应的 **允许网关搜索**、**允许页面抓取** 或 **允许内容审核** 开关，以及调用方权限和请求阶段。 |
| 回答直接返回被拒绝 | 管理员尚未打开 **允许直接回复**。 |
| 脚本超时或超出内存 | 减少循环、复制的大段正文和临时对象。 |
| 流式帧没有被脚本接收 | 确认规则显式注册了 `stream.frame`。 |
