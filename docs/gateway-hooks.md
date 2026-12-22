# 网关 JavaScript Hook

`pkg/hookjs` 定义网关在请求发出前和完整响应产生后运行受限制 JavaScript 的接口。脚本使用 QuickJS，wazero 执行编译为 wasm32-wasi 的模块。请求侧可以改写请求体、模型或请求头，也可以拒绝请求。运行库声明了流式终止帧之后的单次响应 Hook 接口，当前生产中间件只对新完整非流式正文调用响应 Hook。

## 运行环境

Hook 运行时只在构建标签 `hookjs_wasi` 存在时嵌入 QuickJS 模块。默认构建返回 `ErrRuntimeNotBundled`，其他网关功能不依赖该模块（`pkg/hookjs/embed_stub.go:1-11`，`pkg/hookjs/embed_wasi.go:1-12`）。带标签的构建通过 `pkg/hookjs/runtime_wasi.go:26-93` 嵌入 `pkg/hookjs/quickjs.wasm`，用 wazero 创建运行时、加载 WASI preview1，并编译一次模块后复用编译缓存。

每个实例的线性内存上限为 1,024 个 64 KiB 页，即 64 MiB。运行时配置同时启用 `WithCloseOnContextDone(true)`，调用上下文结束后关闭正在执行的操作（`pkg/hookjs/contract.go:13-22`，`pkg/hookjs/runtime_wasi.go:61-93`）。WASI preview1 只加载标准 imported module；`memoryPipe` 只提供内存缓冲区，QuickJS 的 stdin、stdout 与 stderr 都由它承载，未挂载宿主机目录，也未提供 socket 或命令执行函数（`pkg/hookjs/runtime_wasi.go:96-103`，`:310-339`）。脚本只能读取输入 JSON 并返回结果 JSON。

编译结果在进程内共享。每次调用从有界实例池取得实例，池的默认容量为 4，空闲实例在 60 秒后关闭，容量配置允许 1 到 1,024 个实例，零值使用默认值（`pkg/hookjs/contract.go:13-22`，`pkg/hookjs/pool.go:12-128`，`pkg/hookjs/runtime_config.go:18-40`）。容量信号同时覆盖运行中的调用和空闲实例。

一次调用的默认超时为 200 ms。超时上下文同时约束等待实例、创建实例和执行脚本；超时后实例被丢弃，不返回池中继续使用（`pkg/hookjs/contract.go:13-15`，`pkg/hookjs/execute.go:152-202`）。脚本输入上限为 1 MiB，超过上限的调用在构造程序前失败（`pkg/hookjs/execute.go:20-38`）。

## 请求侧接口

`RequestHookInput` 包含请求头、请求体与请求信息（`pkg/hookjs/contract.go:51-57`）。请求体必须是合法 JSON。请求信息包含请求 ID、模型、分组、路径、方法、是否流式以及 Hook 名称（`pkg/hookjs/contract.go:37-49`）。脚本从 `globalThis.__hookInput` 读取输入，并定义 `requestHook(input)`，也可以定义通用入口 `hook(input)`（`pkg/hookjs/execute.go:20-39`）。

请求结果的动作有 `pass`、`rewrite` 与 `reject`。空动作按 `pass` 处理。`rewrite` 必须至少修改请求体、模型或请求头之一。`reject` 可以给出 0 到 599 的状态码与说明，状态码为零时由调用方选择默认拒绝状态（`pkg/hookjs/contract.go:59-78`，`:174-189`，`:230-240`）。

## 响应侧接口

`ResponseHookInput` 设计为在完整非流式响应产生后传入一次，或在流式响应收到 `terminal` 指定的事件后传入一次。输入结构包含完整正文、响应头、状态码、是否流式以及终止事件名（`pkg/hookjs/contract.go:80-99`）；当前中间件构造的响应输入还没有写入 `Stream` 与 `Terminal`（`middleware/hook.go:253-265`）。流式输入没有终止事件时调用失败，逐帧增量不会进入脚本（`pkg/hookjs/execute.go:126-147`）。`middleware/hook.go:143-160` 只处理缓冲的完整非流式正文，`Flush` 之后直接透传流式字节（`middleware/hook.go:126-149`）。

响应结果同样支持 `pass`、`rewrite` 与 `reject`。接口中的响应结果结构可以携带正文、模型名称或响应头（`pkg/hookjs/contract.go:91-109`，`:192-208`）；当前中间件只应用 `rewrite` 的正文与响应头，响应 Hook 返回的模型名称不会写回正文（`middleware/hook.go:253-275`）。脚本输出必须是单个 JSON 对象。空输出、多份 JSON、未知动作、非法正文与未知字段都返回 `ErrInvalidResult`（`pkg/hookjs/contract.go:210-245`）。

## 流式响应边界

请求 Hook 可以读取 `info.stream`，决定改写或拒绝一个声明为流式的请求。响应 Hook 的接口不处理单个 server-sent event，只接受完整正文与终止事件名。当前 relay 中间件只要写过一次 `Flush` 就将回答按流式透传，不收集终止事件之后的正文，因此生产路径尚未调用 `pkg/hookjs` 的流式终止帧接口。逐帧响应改写没有实现。

## 管理范围与匹配

Hook 脚本来自管理员设置的 `hookjs` 字段，该字段在模型设置中按键保存脚本（`setting/model_setting/global.go:39-59`，`:84`）。`hookjs.Select` 先查找以用户分组命名的脚本，再查找以原始模型命名的脚本，最后查找空键脚本；这使它按分组或模型匹配一个 Hook（`pkg/hookjs/gateway.go:128-145`）。`middleware.GatewayHook` 在 `/v1` HTTP 路由组安装于 `middleware.Distribute()` 之前，请求 Hook 因此在渠道分发前运行（`router/relay-router.go:89-102`，`middleware/hook.go:45-79`）。脚本也在 `POST /responses` 无版本别名的处理链上运行（`router/task-plugin-protocol-router.go:34-42`）。`applyRequestRewrite` 在提交改写时替换请求体与请求头，并把 Hook 结果中的 `model` 写入请求体顶层 `model`（`middleware/hook.go:228-250`，`:301-331`）。当前匹配不使用渠道 ID。

`middleware.GatewayHook` 每 30 秒最多重试一次脚本设置加载，`hookjs.Load` 只在全部脚本编译成功后替换正在使用的脚本集合（`middleware/hook.go:22-26`，`:163-186`，`pkg/hookjs/gateway.go:112-126`）。它限制非流式响应改写为 4 MiB，超过上限的响应原样传给客户端（`middleware/hook.go:34-36`，`:102-160`）。当前工作树没有独立的 Hook 上传页面；管理员通过现有的模型设置字段保存 `hookjs` JSON。模型范围按脚本键匹配，渠道 ID 不参与该函数的选择。
