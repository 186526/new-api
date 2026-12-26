# 网关 JavaScript Hook

`pkg/hookjs` 定义网关在请求发出前运行受限制 JavaScript 的接口、对完整非流式回答的改写接口，以及流式回答结束时只读的观察接口。脚本使用 QuickJS，由 wazero 执行编译为 wasm32-wasi 的模块。全局脚本由管理员在「设定 → 常规 → Hook 脚本」编辑并保存为 `hookjs` 设置；用户级脚本由每名用户在「个人资料 → Hook 脚本」新建，再把一段脚本绑定到自己的 API Key。两种脚本共用同一套入口与结果格式，权限不同，下表列出差异，界面上的完整说明位于 `/docs` 页面的 `#hooks` 一节。

## 运行环境

用户和管理员请求脚本执行后，网关根据[请求策略](gateway-intelligence.md)解析虚拟模型。脚本指定的成员仍受原始别名权限和费用上限约束。受硬预算限制的请求应在用户或管理员请求脚本中选择模型。计价后，渠道脚本若更改请求正文或 Gemini 路径中的模型，网关会在发送前拒绝请求。网关按最终出站正文再次核对预算，并为管理员记录脱敏结构和实际出站模型。

Hook 运行时只在构建标签 `hookjs_wasi` 存在时嵌入 QuickJS 模块，生产镜像与 CI 的 `hookjs_wasi` 测试任务都带该标签（`Dockerfile`，`.github/workflows/ci.yml`）。默认构建返回 `ErrRuntimeNotBundled`，其他网关功能不受影响（`pkg/hookjs/embed_stub.go`，`pkg/hookjs/embed_wasi.go`）。带标签的构建通过 `pkg/hookjs/runtime_wasi.go` 嵌入 `pkg/hookjs/quickjs.wasm`，用 wazero 创建运行时、加载 WASI preview1，并编译一次模块后复用编译缓存。

全局脚本的每个实例线性内存上限为 1,024 个 64 KiB 页（64 MiB）；用户脚本使用独立运行时，每个实例 256 页（16 MiB），进程内最多 64 段用户脚本驻留、8 个并发执行，空闲 15 秒回收。运行时配置启用 `WithCloseOnContextDone(true)`，调用上下文结束后关闭正在执行的操作。WASI preview1 只加载标准 imported module；`memoryPipe` 只提供内存缓冲区，QuickJS 的 stdin、stdout 与 stderr 都由它承载，未挂载宿主机目录，也未提供 socket 或命令执行函数。脚本只能读取输入 JSON 并返回结果 JSON。

编译结果在进程内共享。每次调用从有界实例池取得实例，池的默认容量为 4，空闲实例在 60 秒后关闭。一次调用的默认超时为 200 ms；超时后实例被丢弃，不返回池中继续使用（`pkg/hookjs/execute.go`，`pkg/hookjs/pool.go`，`pkg/hookjs/runtime_config.go`）。

一次调用由三段独立的程序组成：作者脚本、输入、入口调用。作者脚本在实例第一次运行前求值一次，之后沿用同一上下文，因此顶层 `const`、`let` 与 `class` 不会重复声明；输入与调用各占一段小程序。内嵌的 QuickJS 对较长的多行程序会把后面的语句求值成 `undefined`，拆开之后每段都是单独、完整的程序（`pkg/hookjs/runtime_wasi.go`，`pkg/hookjs/execute.go`）。

脚本输入上限为 1 MiB。这个上限来自内存：每个实例 64 MiB 线性内存，输入以逐字节的十进制数组交给脚本，1 MiB 的输入本身就要约 4 MiB 的字面量，加上 `JSON.parse` 建出的字符串与对象树，再大就会撞穿该上限。内嵌的 QuickJS 没有 `TextDecoder`，直接写进源码的 UTF-8 会按字节读、`\uXXXX` 会原样保留，所以字节逐位写成数字、再用 `String.fromCharCode` 拼回文本。Go 侧先校验输入是合法 UTF-8（`pkg/hookjs/execute.go`）。超过 1 MiB 的请求体原样透传，不进入 Hook。

## 请求侧接口

`RequestHookInput` 包含请求头、请求体与请求信息。请求体必须是合法 JSON。请求信息包含请求 ID、模型、分组、路径、方法、是否流式、Hook 名称、`protocol`、`token_name`、`has_tools`、`tool_names`、`has_images`、`has_audio` 与 `context_chars`。脚本从 `globalThis.__hookInput` 读取输入，并定义 `requestHook(input)`，也可以定义通用入口 `hook(input)`。

请求结果的动作有 `pass`、`rewrite`、`reject` 与 `respond`。空动作按 `pass` 处理。`rewrite` 必须至少修改请求体、模型或请求头之一；用户脚本只能改写响应头中以 `X-Hook-` 开头的键，请求头改写被忽略并写入日志。用户脚本的 `policy.safeguard` 只接受 `force`，`skip` 被忽略并写入日志：普通用户不能跳过管理员开启的安全分类。用户脚本返回 `respond` 时先暂存，管理员脚本仍要跑完，只有管理员脚本没有拒绝才下发这份合成响应。`respond` 让网关直接返回 200 和合法协议正文，不选渠道、不预扣、不计模型费，流式请求按协议写出终帧；正文不合法时按 `pass` 处理。Responses WebSocket 默认拒绝 `respond`，由管理员选项打开。`reject` 可以给出 0 到 599 的状态码与说明，状态码为零时由调用方选择默认拒绝状态（`pkg/hookjs/contract.go`）。结果还可以带 `prefer_model`、`prefer_group`、`channel_tags`、`exclude_channels` 与 `policy`：`prefer_model` 只接受该 Key 与分组允许的模型，`prefer_group` 只接受该 Key 可用的分组，渠道过滤与 `policy` 中的 `safeguard` 对用户脚本另受选项控制。`policy` 的 `max_retries`（0 到 3）缩短 `/v1`、Responses WebSocket 与任务插件调用的重试次数，脚本无法调整此值；`PolicyOverride.TimeoutMs` 会被解析并保留，但中继循环目前只读取 `max_retries` 与 `safeguard`。`middleware.applyRequestRewrite` 替换请求体与请求头，并把 Hook 结果中的 `model` 写入请求体顶层 `model`，分发按改写后的模型选择渠道（`middleware/hook.go`）。

## 请求脱敏接口

令牌的请求脱敏策略设置 `hook_script_key` 后，`middleware.RequestRedaction` 把 Hook 脚本安装为 `service/redaction.Session` 的 `SpanDetector`。脚本定义 `redactHook(input)`，从 `input.items` 读取请求里需要检查的字符串，每个字符串带稳定的 `id`、`scope` 与 JSON `path`。脚本只能返回 `{ matches }`：每项的 `start` 含首、`end` 不含尾，均按 JavaScript 的 UTF-16 码元计数，`label` 由 2 到 64 个大写字母、数字或下划线组成。内置规则始终先行，与之重叠的 Hook 范围沿用内置规则的标签；`restorable` 只对 typed placeholder 策略生效，凭据范围不可恢复。

`hookjs.RunRedact` 在脚本未加载、超时、抛出异常或返回非法范围时返回失败，`session.RewriteJSONContext` 随即以 `redaction.ErrLimit` 拒绝本次请求，避免把未经脚本检查的正文发往上游。一次检测按 1 MiB 分块调用，总耗时上限 300 ms。非流式请求在两次遍历之间运行一次检测，内嵌的工具参数也作为独立字符串传给脚本，替换后的正文在 `middleware.RequestRedaction` 恢复控制字段标识符后发往上游（`service/redaction/detect.go`）。

## 响应侧接口

`responseHook(input)` 在完整非流式回答产生后调用一次，可以改写正文与响应头，也可以拒绝；`middleware.GatewayHook` 把非流式回答缓冲到 1 MiB，与脚本输入上限一致，超过上限的回答原样透传给客户端。被拒绝的回答已由模型产生并计费，网关按实际用量结算，只把 4xx 错误返回给客户端；流式回答上的 `reject` 被忽略并记日志。

流式回答只在终止事件处调用一次观察，不逐帧进入脚本。`helper.StreamScannerHandler` 在写完结帧、`ObserveFrame` 与 `MarkCompleted` 之后调用 `hookjs.RunObserve`，交给脚本的输入带 `kind: "observe"` 与 `observe` 字段：协议格式、状态码、结束原因、是否截断、错误与上游 usage 的结构化摘要；Gemini 以 EOF 加 `MarkCompleted` 作为终止。`responseHook` 之前先运行管理员脚本、再运行用户脚本；请求方向相反，先运行用户脚本，管理员脚本看到其处理后的结果。脱敏区间取内置规则、全局脚本与用户脚本的并集，内置凭证规则的区间永远不可还原。脚本可以调用 `hookUtils` 中的 `sha256`、`base64_encode` 与 `base64_decode`，管理员脚本另有 `hmac_sha256`、`uuid` 与 `hookUtils.kv`，后者最多 4096 个键、每个值 4 KiB、最长保留一小时、进程内保存。管理员可以在 `hookjs` 设置的 `config` 中放一段只读 JSON，脚本以 `__hookConfig` 读取。观察只能返回 `pass` 或 `annotate`，`rewrite` 与 `reject` 会被拒绝：字节已经发给客户端，无法再改写。`annotate` 的 `note` 写入该请求的消费日志 `newapi_hook_observation`，不改写字节、不写终止帧、不影响首字延迟；超时、异常或非法结果按 `pass` 处理。

## 保存与热更新

`PUT /api/option/hookjs` 在保存前解析并编译每一段脚本；语法错误回答 400，带 `field` 与脚本作者写的 `line`，当前正在运行的脚本不被替换。保存成功后写入 `global.hookjs`，再由 `hookjs.LoadSetting` 发布编译结果、记下这段文本并推进 `hookjs.Epoch()`；`middleware.GatewayHook` 发现选项里的文本与已发布的文本相同，就不再编译第二次。`middleware.GatewayHook` 发现 epoch 变化即跳过 30 秒节流，下一次请求已经运行新脚本。`POST /api/option/hookjs/test` 用草稿脚本对一个合成请求试跑并返回动作、改写后的模型与请求头、耗时；管理员通过 `GET /api/option/hookjs/types` 下载全局声明，通过 `?scope=user` 下载用户声明。用户通过 `GET /api/user/hooks/types` 下载自己的声明。

### 编辑器补全

Monaco 按 JavaScript 检查脚本。系统设置使用 `web/public/hookjs/types.global.d.ts`，用户脚本和 Playground 使用 `web/public/hookjs/types.user.d.ts`。在 `function requestHook(input) { ... }` 内输入 `input.info.` 即可选择请求字段，输入 `hookUtils.` 可查看当前权限提供的工具。编辑器根据入口函数匹配声明，补全参数、返回动作和嵌套属性。提交的脚本保持原文。流式结束和完整响应共用 `responseHook`，用 `input.kind === 'observe'` 判断是否读取 `input.observe`。

外部 IDE 在同一项目中只加载一份对应权限的声明。启用 JavaScript 类型检查后，用 JSDoc 标记入口函数即可获得参数和返回值提示。

```js
// @ts-check
/// <reference path="./types.user.d.ts" />
/** @type {RequestHook} */
function requestHook(input) {
  if (input.info.has_images) return { action: 'pass' }
  return { action: 'rewrite', body: { ...input.body, temperature: 0.2 } }
}
```

## 匹配

`hookjs.Select` 先查找以用户分组命名的脚本，再查找以原始模型命名的脚本，最后查找空键脚本。请求 Hook 在渠道分发前运行，脚本可以改写模型再让分发按新模型选渠道，改写后的模型立即按该 Key 的模型白名单与分组可用模型重新检查；它同时把选中的键写入请求上下文，流结束时观察使用同一个键。脚本也在 `POST /responses` 无版本别名的处理链、`/v1beta`（`countTokens` 除外）、`/v1/responses` WebSocket 与任务插件的 `openai_responses.create` 上运行。`/v1/messages/count_tokens`、`/v1/tokenize` 与 `/v1beta/...:countTokens` 不运行 Hook，但仍计入模型请求限流。Responses WebSocket 的每一帧没有 `Upgrade` 头，按帧标记判定，`respond` 在这些帧上被拒绝。`/v1/realtime`、`/v1/tools/*`、`/mj`、`/moonshot.service` 与 `/pg` 的主路径不运行 Hook。管理员脚本可以按 `channel:<id>` 绑定，用户级脚本不匹配渠道 ID。

Playground 对话中的「临时 Hook」把草稿脚本交给 `POST /pg/hookjs/test`，只对本次试运行编译执行，不保存、不计费。

## 渠道级脚本

管理员可以把脚本绑定到某个渠道并选择 `upstream_request` 或 `upstream_error` 模式。`upstream_request` 在请求转换成上游格式、保存为可重放请求体之后运行，可以修改请求体、追加 `X-*` 请求头，并改写目标地址的 `path` 与 `query`（`TargetMap`）——协议、主机与鉴权头仍由 Go 层决定；鉴权头、`X-Forwarded-*` 与 `Host` 在脚本运行前被移除，脚本无法写回。主机地址不可改写，因为请求此时已经带着渠道的凭证，只能发往凭证所属的主机。`upstream_error` 在上游返回非 200 后运行，返回 `retry`、`pass` 或 `fail`，由网关按已有的重试和渠道禁用规则处理。两者只覆盖标准 HTTP 适配器。

## 用户级脚本的存储（`model/user_hook.go`、`controller/user_hook.go`）

用户脚本保存在 `user_hooks` 表，属于一名用户，带 `revision` 乐观锁；`model.Token` 只记录脚本 ID 与启用开关。写路径调用 `model.InvalidateUserHookCache`，经 Redis 发布 `user_hook_sync`，读取前比对 `revision`，未启用 Redis 时按 30 秒回读数据库。用户端接口挂在 `/api/user/hooks` 下：`guardrails`、列表、单个脚本的读取、新建、修改、删除与 `test`；删除仍有绑定的脚本默认返回 409，`?force=true` 时同时解除绑定。脚本缺失或被禁用时，请求与响应 Hook 放行并记录错误，脱敏脚本拒绝本次请求。

Playground 之外的用户脚本只有管理员开启 `user_hook.enabled` 后才加载；`user_hook.allow_model_rewrite`、`user_hook.allow_respond`、`user_hook.allow_routing_hints` 分别控制改写模型、直接回复与渠道提示。
