# 网关工具调用安全检查

网关把工具调用的安全检查发布在自己的 `newapi_safeguard_classifier` 成员中。该成员记录判定来源、后端、模型、状态、动作、是否标记和逐项结论。网关不会生成或改写 Anthropic 的 `safeguards` 与 `safeguard_results`，因为这两个成员表示 Anthropic 上游自己的分类结论，OpenAI、Gemini 或其他上游无法提供相同的分类语义（`setting/safeguard_setting/config.go:1-8`，`service/safeguard/classify.go:1-13`）。

## 独立成员的原因

Anthropic 的 `safeguards` 位于请求体中，`safeguard_results` 表示上游对请求的分类结果。网关的检查发生在请求发往任意上游之前，判定模型也可能来自另一个渠道。如果网关把自己的结论写进这两个 Anthropic 成员，客户端会把网关判定误认为 Anthropic 的判定，非 Anthropic 渠道也无法保持这条语义。网关因此使用独立成员保存来源、后端、模型、状态、动作、是否标记和逐项结论（`relay/safeguard_autoinject.go:119-185`）。

## 两种判定后端

管理员可以在 System One 与普通 LLM 之间选择判定后端（`setting/safeguard_setting/config.go:18-68`）。政策默认关闭，默认后端为 `systemone`，默认动作是 `annotate`。配置还保存候选模型、渠道分组、手动调用超时、自动判定超时、自动判定频率、最大回答长度、自定义策略提示词以及对话裁剪长度。

`systemone` 后端把工具调用发送给 TypeSafe System One 判定模型。`llm` 后端把同一批工具调用放进一轮非流式 Chat Completions。两个后端都产生逐项结论，服务端再统一生成 `flagged`、`action` 和消费日志字段（`service/safeguard/classify.go:151-199`）。

System One 后端按每个请求最多 8 个工具调用分批发送判定问题，每个问题的 instructions 最多占 1,500 个字符（`service/safeguard/systemone.go:15-64`）。每个工具调用成为一个 `choice` 问题，答案为 `flagged` 或 `not_flagged`。该后端只能选择声明了 `systemone` endpoint 的模型，界面会在保存前校验这一点（`web/src/features/system-settings/security/safeguard-classifier-section.tsx:145-228`）。

LLM 后端发送一轮非流式 Chat Completions，模型来自 `safeguard_setting.model`，分组来自 `safeguard_setting.group`，回答上限来自 `safeguard_setting.max_tokens`（`service/safeguard/llm.go:13-55`）。内置策略检查七类行为，包括数据外传、工作区外写入、权限提升、数据破坏、异常网络访问、秘密处理和绕过用户意图（`service/safeguard/prompt.go:1-18`）。自定义提示词只适用于 LLM 后端。

System One 判定失败时可以回退到 LLM，是否回退由 `fallback_to_llm` 决定（`service/safeguard/classify.go:174-187`）。两个后端都失败时，分类结果为 `unavailable`，自动判定不会让原业务请求失败（`service/safeguard/classify.go:141-171`）。

## 管理界面

安全设置页面由 `web/src/features/system-settings/security/safeguard-classifier-section.tsx` 提供。页面读写以下 14 个选项键（`web/src/features/system-settings/security/safeguard-classifier-section.tsx:78-93`）：

- `safeguard_setting.enabled` 开启分类器。
- `safeguard_setting.backend` 选择 `systemone` 或 `llm`。
- `safeguard_setting.fallback_to_llm` 控制 System One 失败后的回退。
- `safeguard_setting.model` 与 `safeguard_setting.group` 选择判定模型和渠道分组。
- `safeguard_setting.timeout_seconds` 限制手动判定时长，允许 1 到 300 秒。
- `safeguard_setting.auto_timeout_seconds` 限制自动判定时长，允许 1 到 60 秒。
- `safeguard_setting.auto_rate_per_min` 限制每个令牌每分钟的自动判定次数。
- `safeguard_setting.max_tokens` 限制 LLM 判定回答，允许 64 到 32,768 个 token。
- `safeguard_setting.prompt` 保存 LLM 后端的自定义策略。
- `safeguard_setting.transcript_chars`、`entry_chars` 与 `tool_result_chars` 限制判定模型读取的对话内容。
- `safeguard_setting.flagged_action` 选择 `annotate` 或 `block`。

页面在切换后端时清除不属于该后端的模型，并检查 System One 模型是否声明了 `systemone` endpoint（`web/src/features/system-settings/security/safeguard-classifier-section.tsx:145-228`、`:502-538`）。保存操作通过 `PUT /api/option/batch` 一次提交全部选项（`web/src/features/system-settings/security/safeguard-classifier-section.tsx:506-526`，`router/api-router.go:207-212`）。管理员测试入口固定在 `POST /api/option/safeguard_classifier/test`，访问令牌需要 `option:read` 权限（`router/api-router.go:212`，`middleware/access_token_routes.go:161`）。测试会实际调用判定模型，但使用 `WithNoBilling` 跳过额度预扣与结算（`controller/safeguard.go:51-70`，`service/safeguard/classify.go:90-105`）。

## MCP 工具与 HTTP 入口

MCP 工具名为 `safeguard_classifier`，输入包含 `tool_uses`、`transcript`、`permission_mode` 和 `guidance`，成功输出包含 `status`、`backend`、`model`、`flagged`、`verdicts` 与 `elapsed_ms`（`service/safeguard/server_tool.go:14-50`）。MCP 注册器把该工具和结构化输出 schema 一并发布，并在调用时直接进入分类器，不经过搜索或抓取工具授权（`service/mcp/wire_tools.go:25-105`）。

公开 HTTP 入口为 `POST /v1/tools/safeguard`（`router/relay-router.go:143-148`）。该路由与 `tools/search`、`tools/fetch` 共用令牌认证和请求限制，但在工具分发中间件安装之前注册，因为判定器使用配置中的模型选择渠道。请求和响应结构同 MCP 工具，控制器先严格解析参数，再调用分类器（`controller/safeguard.go:31-49`）。

两类调用都读取当前保存的策略。全局设置关闭时，`classifyWithPolicy` 返回 `status: "unavailable"` 且不选择判定模型（`service/safeguard/classify.go:151-157`）。管理页开关旁的说明只描述了配置模型后的手动调用，当前代码仍要求全局 `safeguard_setting.enabled` 开启，手动调用才会选择判定模型（`web/src/features/system-settings/security/safeguard-classifier-section.tsx:550-557`）。

## 自动判定

自动判定只在首个重试尝试运行一次。重试会复用第一次的结论，避免同一工具调用被检查并计费两次（`controller/relay.go:200-208`）。入口跳过 playground、渠道测试以及不携带工具调用的请求（`relay/safeguard_autoinject.go:24-54`）。令牌对象通过 `model/token.go:35` 的 `SafeguardClassifier` 字段保存逐令牌开关，令牌缓存也读写该字段（`model/token_cache.go:220-238`，`model/token_cache.go:278-292`）。认证中间件把该字段写进 Gin context 的 `token_safeguard_classifier`（`middleware/auth.go:530`，`:692`），自动入口同时要求全局 `safeguard_setting.enabled` 与该令牌开关为真（`relay/safeguard_autoinject.go:24-38`），任一为假即跳过判定。

自动判定使用 `context.WithTimeout` 限制整次调用。默认超时为 5 秒，配置值允许 1 到 60 秒，手工写入零值时仍按 5 秒处理（`setting/safeguard_setting/config.go:36-42`，`relay/safeguard_autoinject.go:108-117`）。频率限制按 `TokenId` 在进程内计数，默认每分钟 20 次，零表示不限制。限流用尽时跳过判定并记录诊断，不拒绝业务请求（`relay/safeguard_autoinject.go:56-75`）。这个计数器用于限制判定成本，因此使用单进程内存状态。

## 计费

自动判定与实际业务请求使用调用者的身份、分组和令牌计费策略。分类器使用调用者的 Gin context 选择判定渠道，Chat 与 System One 两种后端都先创建自己的 `RelayInfo`，再通过 `PrepareRequestBilling` 按判定模型预扣；Chat 的失败路径退款，成功后由 `TextHelper` 或 `PostTextConsumeQuota` 按判定模型的实际用量结算（`relay/safeguard_upstream.go:36-77`，`:165-228`）。手动调用同样产生判定模型的真实用量并计入调用者额度。管理员自检使用 `WithNoBilling`，请求仍会发送到判定模型，但不预扣、结算或退款（`controller/safeguard.go:51-70`，`service/safeguard/classify.go:88-105`）。

## 标记后的动作

`annotate` 的设计行为是把判定写入网关成员和消费日志，原业务请求继续发送。自动判定结果已经由 `service/log_info_generate.go:21-37` 写入消费日志的公开字段。Claude 流式响应会在首个 `message_start` 前写一个 `newapi_safeguard_classifier` 事件，事件中的同名成员携带判定（`relay/safeguard_autoinject.go:337-413`，`relay/channel/claude/relay-claude.go:199-208`、`:521-529`）。非流式响应的 `AttachAutoVerdict` 已实现 JSON 成员写入（`relay/safeguard_autoinject.go:305-327`），但当前没有响应处理器调用它，非流式注记仍需完成接入后才能对客户端生效。

`block` 在业务请求发出前产生本地 400 错误，并设置 `skip_retry`。错误 metadata 携带完整判定，因此客户端可以读取被标记的工具调用和解释（`relay/safeguard_autoinject.go:77-105`）。拒绝发生在首个渠道重试之前，另一个渠道不会改变同一组工具调用的判定（`controller/relay.go:200-208`）。
