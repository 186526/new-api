# 网关 JavaScript Hook

`pkg/hookjs` 定义网关在请求发出前运行受限制 JavaScript 的接口、对完整非流式回答的改写接口，以及流式回答结束时只读的观察接口。脚本使用 QuickJS，由 wazero 执行编译为 wasm32-wasi 的模块。管理员在「模型设置 → 网关 Hook」页面编辑并保存 `hookjs` 设置。

## 运行环境

Hook 运行时只在构建标签 `hookjs_wasi` 存在时嵌入 QuickJS 模块，生产镜像与 CI 的 `hookjs_wasi` 测试任务都带该标签（`Dockerfile`，`.github/workflows/ci.yml`）。默认构建返回 `ErrRuntimeNotBundled`，其他网关功能不受影响（`pkg/hookjs/embed_stub.go`，`pkg/hookjs/embed_wasi.go`）。带标签的构建通过 `pkg/hookjs/runtime_wasi.go` 嵌入 `pkg/hookjs/quickjs.wasm`，用 wazero 创建运行时、加载 WASI preview1，并编译一次模块后复用编译缓存。

每个实例的线性内存上限为 1,024 个 64 KiB 页，即 64 MiB。运行时配置启用 `WithCloseOnContextDone(true)`，调用上下文结束后关闭正在执行的操作。WASI preview1 只加载标准 imported module；`memoryPipe` 只提供内存缓冲区，QuickJS 的 stdin、stdout 与 stderr 都由它承载，未挂载宿主机目录，也未提供 socket 或命令执行函数。脚本只能读取输入 JSON 并返回结果 JSON。

编译结果在进程内共享。每次调用从有界实例池取得实例，池的默认容量为 4，空闲实例在 60 秒后关闭。一次调用的默认超时为 200 ms；超时后实例被丢弃，不返回池中继续使用（`pkg/hookjs/execute.go`，`pkg/hookjs/pool.go`，`pkg/hookjs/runtime_config.go`）。

一次调用由三段独立的程序组成：作者脚本、输入、入口调用。作者脚本在实例第一次运行前求值一次，之后沿用同一上下文，因此顶层 `const`、`let` 与 `class` 不会重复声明；输入与调用各占一段小程序。内嵌的 QuickJS 对较长的多行程序会把后面的语句求值成 `undefined`，拆开之后每段都是单独、完整的程序（`pkg/hookjs/runtime_wasi.go`，`pkg/hookjs/execute.go`）。

脚本输入上限为 1 MiB。这个上限来自内存：每个实例 64 MiB 线性内存，输入以逐字节的十进制数组交给脚本，1 MiB 的输入本身就要约 4 MiB 的字面量，加上 `JSON.parse` 建出的字符串与对象树，再大就会撞穿该上限。内嵌的 QuickJS 没有 `TextDecoder`，直接写进源码的 UTF-8 会按字节读、`\uXXXX` 会原样保留，所以字节逐位写成数字、再用 `String.fromCharCode` 拼回文本。Go 侧先校验输入是合法 UTF-8（`pkg/hookjs/execute.go`）。超过 1 MiB 的请求体原样透传，不进入 Hook。

## 请求侧接口

`RequestHookInput` 包含请求头、请求体与请求信息。请求体必须是合法 JSON。请求信息包含请求 ID、模型、分组、路径、方法、是否流式以及 Hook 名称。脚本从 `globalThis.__hookInput` 读取输入，并定义 `requestHook(input)`，也可以定义通用入口 `hook(input)`。

请求结果的动作有 `pass`、`rewrite` 与 `reject`。空动作按 `pass` 处理。`rewrite` 必须至少修改请求体、模型或请求头之一。`reject` 可以给出 0 到 599 的状态码与说明，状态码为零时由调用方选择默认拒绝状态（`pkg/hookjs/contract.go`）。`middleware.applyRequestRewrite` 替换请求体与请求头，并把 Hook 结果中的 `model` 写入请求体顶层 `model`，分发按改写后的模型选择渠道（`middleware/hook.go`）。

## 请求脱敏接口

令牌的请求脱敏策略设置 `hook_script_key` 后，`middleware.RequestRedaction` 把 Hook 脚本安装为 `service/redaction.Session` 的 `SpanDetector`。脚本定义 `redactHook(input)`，从 `input.items` 读取请求里需要检查的字符串，每个字符串带稳定的 `id`、`scope` 与 JSON `path`。脚本只能返回 `{ matches }`：每项的 `start` 含首、`end` 不含尾，均按 JavaScript 的 UTF-16 码元计数，`label` 由 2 到 64 个大写字母、数字或下划线组成。内置规则始终先行，与之重叠的 Hook 范围沿用内置规则的标签；`restorable` 只对 typed placeholder 策略生效，凭据范围不可恢复。

`hookjs.RunRedact` 在脚本未加载、超时、抛出异常或返回非法范围时返回失败，`session.RewriteJSONContext` 随即以 `redaction.ErrLimit` 拒绝本次请求，避免把未经脚本检查的正文发往上游。一次检测按 1 MiB 分块调用，总耗时上限 300 ms。非流式请求在两次遍历之间运行一次检测，内嵌的工具参数也作为独立字符串传给脚本，替换后的正文在 `middleware.RequestRedaction` 恢复控制字段标识符后发往上游（`service/redaction/detect.go`）。

## 响应侧接口

`responseHook(input)` 在完整非流式回答产生后调用一次，可以改写正文与响应头，也可以拒绝；`middleware.GatewayHook` 把非流式回答缓冲到 4 MiB，超过上限的响应的原样透传给客户端。

流式回答只在终止事件处调用一次观察，不逐帧进入脚本。`helper.StreamScannerHandler` 在写完结帧、`ObserveFrame` 与 `MarkCompleted` 之后调用 `hookjs.RunObserve`，交给脚本的输入带 `kind: "observe"` 与 `observe` 字段：协议格式、状态码、结束原因、是否截断、错误与上游 usage 的结构化摘要；Gemini 以 EOF 加 `MarkCompleted` 作为终止。观察只能返回 `pass` 或 `annotate`，`rewrite` 与 `reject` 会被拒绝：字节已经发给客户端，无法再改写。`annotate` 的 `note` 写入该请求的消费日志 `newapi_hook_observation`，不改写字节、不写终止帧、不影响首字延迟；超时、异常或非法结果按 `pass` 处理。

## 保存与热更新

`PUT /api/option/hookjs` 在保存前解析并编译每一段脚本；语法错误回答 400，带 `field` 与脚本作者写的 `line`，当前正在运行的脚本不被替换。保存成功后写入 `global.hookjs`，再由 `hookjs.LoadSetting` 发布编译结果、记下这段文本并推进 `hookjs.Epoch()`；`middleware.GatewayHook` 发现选项里的文本与已发布的文本相同，就不再编译第二次。`middleware.GatewayHook` 发现 epoch 变化即跳过 30 秒节流，下一次请求已经运行新脚本。`POST /api/option/hookjs/test` 用草稿脚本对一个合成请求试跑并返回动作、改写后的模型与请求头、耗时；`GET /api/option/hookjs/types` 返回编辑器与外部 IDE 共用的 `types.d.ts`，源码在 `web/public/hookjs/types.d.ts`。

## 匹配

`hookjs.Select` 先查找以用户分组命名的脚本，再查找以原始模型命名的脚本，最后查找空键脚本。`middleware.GatewayHook` 在 `/v1` 路由组安装于 `middleware.Distribute()` 之前，请求 Hook 因此在渠道分发前运行，脚本可以改写模型再让分发按新模型选渠道；它同时把选中的键写入请求上下文，流结束时观察使用同一个键。脚本也在 `POST /responses` 无版本别名的处理链上运行。当前匹配不使用渠道 ID。
