# 网关跨协议能力审计

本文记录当前工作树中 prompt caching、跨协议上下文往返、自适应降级和端点覆盖的实际状态。表中状态按源码当前能完成的行为判定，源码证据给出文件与行号，并注明批准计划中的修复批次。

新增端点及渠道不支持时的响应见 [endpoint-coverage.md](endpoint-coverage.md)。

- ✅ 表示所述行为在当前工作树已有实现，并能沿生产调用路径使用。
- 🟡 表示底层实现已经存在，但仍缺少配置入口、生产调用或完整的端到端路径。
- ❌ 表示当前工作树没有所述能力或入口。

缓存断点、缓存键、目标字段剥离和渠道粘性的具体规则见 [prompt-caching.md](prompt-caching.md)。本轮修复按批准计划分为第一批至第四批；第一批已有提交 `c1ddaf5d4`，其余批次的文件仍在当前工作树中，文档按功能标注了批准计划中的修复批次。

## Prompt caching 与渠道粘性

| 能力 | 状态 | 源码证据 | 修复批次与当前结果 |
| --- | --- | --- | --- |
| Claude `cache_control` 按渠道开关透传 | ✅ | `relaykit/dto/channel_settings.go:125-129`、`relaykit/relayconvert/internal/claude_messages/to_oai_chat_req.go:33-80`、`:170-216` | 第二批。`cache_control_passthrough` 默认关闭，OpenRouter Claude 与显式开启该设置的渠道保留断点。 |
| Claude `metadata.user_id.session_id` 转为 `prompt_cache_key` | ✅ | `relaykit/relayconvert/internal/claude_messages/to_oai_chat_req.go:38-80`、`relaykit/relayconvert/internal/claude_messages/to_oai_responses_req.go:47-53` | 第二批。只读取 JSON 对象中的 `session_id`，结果截断为 64 个字符；普通字符串 `user_id` 不生成键。 |
| OpenAI `prompt_cache_*` 按目标剥离 | ✅ | `relay/common/target_request_fields.go:16-71`、`relay/common/relay_info_request_fields.go:113-116`、`relay/request_shape.go:201-212` | 第二批。OpenAI 家族 API 类型保留这些成员，Claude、Gemini 和其余目标删除。 |
| Chat 到 Responses 保留全部 `prompt_cache_*` | ✅ | `relaykit/relayconvert/internal/oai_chat/to_oai_responses_req.go:415-446` | 第二批。`prompt_cache_key`、`prompt_cache_options` 和 `prompt_cache_retention` 都写入 Responses 请求。 |
| Claude 自动注入缓存断点 | ✅ | `setting/cache_setting/config.go:18-44`、`relay/prompt_cache.go:8-20`、`relaykit/relayconvert/request_repairs.go:16-69` | 第二批。默认门槛为 1,024 token，最多注入三个位置。 |
| 四个缓存断点上限 | ✅ | `relaykit/relayconvert/internal/cachebreak/cachebreak.go:22-33`、`:79-99` | 第二批。超限时按请求顺序保留靠前的断点。 |
| 自动注入避开最新助手轮次 | ✅ | `relaykit/relayconvert/internal/cachebreak/cachebreak.go:113-145`、`:281-298` | 第二批。候选为最后一个 system 块、最后一个工具定义和倒数第二个助手轮次。 |
| Chat/Responses 到 Claude 自动写断点 | ✅ | `relay/prompt_cache.go:8-20`、`relay/claude_handler.go:195-199`、`relay/compatible_handler.go:234-242` | 第二批。发送目标为 Claude 方言时应用断点策略，转换到其它目标时只裁剪已有断点。 |
| 渠道与多 key 会话粘性 | ✅ | `service/channel_affinity.go:205-310`、`:239-264`、`middleware/distributor.go:575-586` | 第二批。绑定保存渠道 ID 和 key 的短哈希；命中时 `BindChannelAffinityKey` 同时返回 key 下标，请求结束按实际使用的 key 重写绑定。key 不存在时回退轮询。 |
| 缓存用量驱动粘性 TTL | ✅ | `service/text_quota.go:466-490`、`service/channel_affinity.go:312-353` | 第二批。只有上游确实返回缓存字段且读写都为零时缩短 TTL。 |

## 跨协议往返与上下文管理

| 能力 | 状态 | 源码证据 | 修复批次与当前结果 |
| --- | --- | --- | --- |
| 固定请求修复顺序 | ✅ | `relaykit/relayconvert/internal/pipeline/pipeline.go:1-41` | 第一至第三批。顺序为解封 sidecar、上下文管理、工具配对、断点裁剪、出站剥离；当前包真正执行工具配对与断点裁剪。 |
| 悬空 `tool_use` 补结果 | ✅ | `relaykit/relayconvert/internal/sanitize/tool_calls.go:15-50`、`:68-123`、`:173-185` | 第一批，提交 `c1ddaf5d4`。写入 `is_error: true` 的占位 `tool_result`，不改变消息顺序。 |
| 无主 `tool_result` 改为用户文本 | ✅ | `relaykit/relayconvert/internal/sanitize/tool_calls.go:101-123` | 第一批，提交 `c1ddaf5d4`。保留结果文字并移除没有对应调用的工具结构。 |
| `clear_tool_uses_20250919` | ✅ | `relaykit/relayconvert/internal/contextmgmt/clear.go:25-70`、`:127-166`、`:228-252` | 第三批。支持触发器、保留轮次、`clear_at_least`、排除工具和输入清理。 |
| `clear_tool_inputs` 保留 schema 必填项 | ✅ | `relaykit/relayconvert/internal/contextmgmt/clear.go:228-252`、`relaykit/relayconvert/internal/contextmgmt/clear_test.go:328-384` | 第三批。输入不是对象或缺少 schema 时不清空该调用。 |
| `compact_20260112` 上下文管理 | ✅ | `relay/claude_context_compaction.go:38-70`、`:105-160`、`relaykit/relayconvert/internal/contextmgmt/clear.go:25-70` | 第三批。转换到 Claude 的 Chat 与 Responses 请求会执行 clear 编辑；compact 编辑由 `applyContextCompaction` 先执行 clear，再对剩余历史做一次 Chat 摘要。摘要轮次携带 `safeguard.WithNoBilling`，用量并入外层请求，一次入站请求只写一条消费日志。 |
| 原生 Claude 路径清理上下文并剥离载体 | ✅ | `relay/claude_handler.go:183-199` | 第三批。发送前执行上下文管理、载体剥离和缓存断点策略。 |
| 转换到 Claude 的 Chat/Responses 请求修复 | ✅ | `relaykit/relayconvert/internal/oai_chat/to_claude_messages_req.go:20-30`、`relaykit/relayconvert/internal/oai_responses/to_claude_messages_req.go:178-192`、`relaykit/relayconvert/internal/to_claude_messages_common.go:12-28` | 第一、三批。两个主要入口在返回前执行工具配对；两个入口都会执行 `context_management` 并删除已经处理的成员。 |
| carry 信封、AES-GCM 与 32 KiB 上限 | ✅ | `relaykit/relayconvert/internal/carry/carry.go:31-80`、`:109-175` | 第二批。前缀为 `newapi:v2:`，随机 nonce 与密文合计最多 32 KiB。 |
| carry 最近两轮与工具摘要 | ✅ | `relaykit/relayconvert/internal/carry/carry.go:182-193`、`:354-374` | 第二批。裁剪函数只保留最近两轮；轮次摘要只读取 `tool_use` 的 ID、名称和参数。 |
| 生产路径创建和解封 carry 信封 | 🟡 | `relaykit/relayconvert/reasoning_carry.go:10-35`、`relaykit/relayconvert/internal/carry/carry.go:109-175` | 第二批。读写载体与密码学原语已有，生产代码尚未构造 `Keyring`，也没有调用 `Seal` 或 `TrimReasoning`。 |
| 原生上游前剥离网关载体 | 🟡 | `relaykit/relayconvert/request_repairs.go:105-124`、`relay/claude_handler.go:183-199`、`relay/compatible_handler.go:234-242` | 第二、三批。Claude 方言出站边界已剥离 Claude 和 Chat 载体；Chat、Responses、Gemini 的各自原生边界尚无完整的生产调用。 |
| 与原生 `encrypted_content` 共存 | 🟡 | `relaykit/dto/openai_response.go:438-442`、`:497-511`、`relaykit/relayconvert/internal/oai_responses/to_claude_messages_req.go:262-297` | 第一批补了 Responses DTO；第二批 sidecar 尚未接管 Responses 到 Claude 的原生状态，当前记录 `continuation_state_unsent`。 |
| Chat `reasoning_details` 中的网关载体转入 Claude | ✅ | `relaykit/relayconvert/internal/oai_chat/to_claude_messages_req.go:387-404` | 第二批。只转换类型为 `reasoning.encrypted` 且值为 `newapi:v2:` 的载体。 |
| Chat 原生条目与网关载体区分 | ✅ | `relaykit/relayconvert/internal/carry/carry.go:241-310`、`relaykit/relayconvert/reasoning_carry.go:17-29` | 第二批。删除或替换时保留同数组内其它原生条目。 |
| Responses reasoning item 跳过空用户轮 | ✅ | `relaykit/relayconvert/internal/oai_responses/to_claude_messages_req.go:257-297` | 第一批，提交 `c1ddaf5d4`。不能发送的推理项被跳过并记录诊断，不再生成空 user 轮。 |
| 原生 Responses 状态字段按目标剥离 | ✅ | `relay/common/target_request_fields.go:26-43`、`relay/common/relay_info_request_fields.go:113-115`、`relay/request_shape.go:201-212` | 第二批。最终格式为 Responses 且渠道类型为 Codex 或 OpenAI 时保留 `previous_response_id` 与 `conversation`，其它目标删除。 |
| 非流式正文工具调用恢复 | ✅ | `relay/channel/openai/relay-openai.go:516`、`relaykit/relayconvert/text_tool_calls.go:11-38`、`relaykit/relayconvert/internal/texttools/parse.go:1-17` | 第四批。支持 Hermes/Qwen、DeepSeek DSML 和 GLM 三类正文。 |
| 流式正文工具调用恢复 | ✅ | `relay/channel/openai/stream_tool_recovery.go:16-230`、`relay/channel/openai/relay-openai.go:167-390`、`relay/channel/openai/relay-openai.go:615-675`、`relaykit/relayconvert/text_tool_stream.go:14-82` | 第四批。OpenAI 格式的 Chat 流每个 choice 各持一个 `StreamParser`，标签跨 delta 时扣留，闭合后在同一帧内追加 `tool_calls`，并保留该帧原有的 `id`、`model` 与 `usage`；不写 `finish_reason`，回答在调用之后继续。原生 `tool_calls` 出现后只停止该 choice 的解析，代码块与引用块内不解析。帧里只剩被扣留的开头时整帧不发；结束帧前的文本扣留在该帧发出。开关读取 `TextToolCallRecovery`，与非流式路径一致。 |
| 流式复读检测 | ✅ | `relay/channel/openai/stream_repeat.go:14-112`、`relay/channel/openai/stream_repeat_cycle.go:5-35`、`setting/operation_setting/general_setting.go:23-25` | 第三批。`StreamRepeatDetection` 默认关闭；开启后每个 choice 各留最近 16 KiB 正文，只检查回答尾部的重复周期，命中时把 `repeated_text_cycle:<周期>:<次数>` 写入流状态并记日志，不改变任何已写出的字节，也不主动断流。 |
| integer 工具参数规范化 | ✅ | `relay/claude_handler.go:121-124`、`relay/compatible_handler.go:91-94`、`relaykit/relayconvert/normalize_tool_arguments.go:9-121` | 第三批。Claude 与 Chat handler 在渠道映射后规范化工具参数，整数形式的浮点数写成整数。 |

## 自适应降级、端点与扩展

| 能力 | 状态 | 源码证据 | 修复批次与当前结果 |
| --- | --- | --- | --- |
| 运行时拒绝参数的学习 | ✅ | `relay/upstream_param_learning.go:19-44`、`:96-164`、`controller/relay.go:275-281` | 第三批。收到上游 400 或 422 且错误点名未知参数后，按渠道、模型和参数键缓存十分钟。 |
| 学习结果从后续请求删除 | ✅ | `relay/upstream_param_learning.go:139-169`、`relay/claude_handler.go:269-271`、`relay/compatible_handler.go:265-267` | 第三批。Claude 与 Chat handler 在参数覆写前调用 `PrepareOutboundBody` 删除学习到的成员；服务端搜索的内部轮次保持原样。 |
| DeepSeek 克隆渠道推理占位 | ✅ | `relaykit/dto/channel_settings.go:130-136`、`relay/channel/deepseek/adaptor.go:143-167`、`:352-362` | 第三批。DeepSeek 类型始终启用，同协议克隆渠道按 `deepseek_reasoning_history` 开启。 |
| Bedrock Converse `cachePoint` | ✅ | `relay/channel/aws/converse_request.go:334-351`、`:373-424` | 第四批。断点写在对应内容或工具之后，超过四个时保留请求顺序靠前的四个。 |
| Hook 的 200 ms、64 MiB 与实例池 | 🟡 | `pkg/hookjs/contract.go:13-35`、`pkg/hookjs/execute.go:152-202`、`pkg/hookjs/pool.go:12-128`、`pkg/hookjs/runtime_config.go:18-40`、`middleware/hook.go:45-79` | 第四批。带 `hookjs_wasi` 构建标签的 WASI 运行时、`pkg/hookjs/quickjs.wasm`、wazero 依赖、编译缓存、时间与内存上限、实例池和 relay 中间件已经存在；默认构建返回 `ErrRuntimeNotBundled`。管理员通过 `hookjs` 模型设置保存脚本，匹配顺序为分组、模型和空键回退；请求 Hook 可以改写完整 JSON 请求体、`model` 与请求头，也可以拒绝请求。完整非流式响应可以由响应 Hook 改写正文与响应头。当前没有独立的 Hook 上传页面，渠道 ID 不参与脚本匹配，生产中间件尚未收集流式终止帧并调用响应 Hook。请求 Hook 与响应 Hook 各用一份 1 秒截止时间；请求 Hook 改写 `model` 时同步 `original_model` 与请求体长度。 |
| Gemini 显式缓存门控、键与阈值 | ✅ | `relay/channel/gemini/adaptor.go:48-54`、`service/geminicache/attach.go:21-62`、`service/geminicache/key.go:33-50` | 第四批。适配器调用 `Attach`，它检查 Gemini 渠道、两个开关、最终模型和 2.5/3 阈值。 |
| Gemini 缓存创建、续期、删除与计费 | 🟡 | `service/geminicache/client.go:42-101`、`service/geminicache/resource.go:42-214`、`service/geminicache/attach.go:100-138`、`relaykit/dto/billing_usage.go:333-346` | 第四批。创建、TTL 设置、最近十分钟续期、闲置删除、后台续期入口和 `cachedContentTokenCount` 已经实现；创建与存储价格当前没有配置。 |
| `/v1/tokenize` | ✅ | `router/relay-router.go`、`controller/tokenize.go` | 第四批。接受 `model` 加 `input` 字符串或 `messages` 列表；路由位于 `middleware.Distribute()` 之后，带模型的请求先经渠道选择；处理器检查模型许可后本地计数，不发送生成请求、不扣费；非 OpenAI 模型按估算器计数并在文档中写明。 |
| `/v1/tools/safeguard` | ✅ | `router/relay-router.go:143-148`、`controller/safeguard.go:31-49` | 第三批。与 MCP 工具共用分类器，路由在工具 distributor 之前注册。 |
| Files 与 Batches 转发 | ✅ | `router/relay-router.go:197-209`、`controller/upstream_proxy.go:25-36`、`:88-124`、`:201-224`、`controller/upstream_batch_settlement.go:45-84`、`main.go:152-160` | 第四批。Files 与 Batches 只转发到 OpenAI 和 Azure；`POST /v1/batches` 会按输入文件预扣并写入批次记录，管理员角色启动的结算循环在输出文件可用后为每个批次写一条消费日志。 |
| Assistants 固定 410 | ✅ | `router/relay-router.go:211-213`、`controller/upstream_proxy.go:38-48` | 第四批。所有 Assistants 路由返回 HTTP 410 与 `assistants_api_retired`。 |
| `GET/DELETE /v1/responses/{id}` | 🟡 | `router/relay-router.go`、`controller/upstream_proxy.go`、`controller/plugin_protocol_retrieve.go`、`service/upstreamobject/ref.go`、`relay/channel/openai/relay_responses.go:66` | 第四批。`GET` 由 `RetrieveResponsesObject` 统一处理：带 `file-`、`batch-` 或 `response-` 渠道前缀的 ID 转发到上游，其余 ID 交给任务插件存储；任务插件路由器不再重复注册该路径。`DELETE` 对无前缀 ID 直接返回删除形状，不返回摘要。非流式 `POST /v1/responses` 的答案经 `writeResponsesJSON` 调用 `upstreamobject.RewriteResponses`，把顶层 `id` 改写成 `response-<channelID>-...`，转发时校验渠道为 OpenAI 家族。流式答案的 `response.created` 仍发送上游原 ID。 |
| Responses 创建路径改写响应 ID | 🟡 | `service/upstreamobject/ref.go:19-25`、`:172-206`、`relay/channel/openai/relay_responses.go:61-72`、`controller/upstream_proxy.go:283` | 第四批。非流式 `POST /v1/responses` 的答案经 `RewriteResponses` 把 `id` 改写为 `response-<channelID>-<上游 id>` 并记录映射，经 `controller.Relay` 与插件协议转发两条路径都已接入；流式 `response.created` 仍携带上游原 ID，`GET /v1/responses/{id}` 对这类前缀缺失的 ID 返回 404。 |
| Responses ID 的渠道前缀解析 | ✅ | `service/upstreamobject/ref.go:20-25`、`:68-85`、`controller/upstream_proxy.go:53-57`、`relay/channel/openai/relay_responses.go:66` | 第四批。`wrappedPattern` 包含 `response`，`Resolve` 把 `response-<channelID>-...` 解析为渠道与上游路径；非流式创建答案由 `RewriteResponses` 改写并在 `service/upstreamobject` 记录映射。 |
| 批次结算设置与轮询 | ✅ | `setting/batch_settlement_setting/config.go:11-55`、`service/batchsettle/loop.go:26-114`、`controller/upstream_batch_settlement.go:45-84`、`:148-175`、`main.go:152-160` | 第四批。设置组、Redis 记录、输出解析、定价与单次结算、`RunLoop` 和单批一条消费日志的回调已经存在；`main.go` 在管理员角色调用 `batchsettle.Start`，批次转发路径在 `POST /v1/batches` 成功后调用 `Track`。 |
| `/v1/vector_stores` | ❌ | `router/relay-router.go:89-219`、`controller/upstream_proxy.go:1-200` | 第四批。批准计划列出该端点，本轮没有交付路由或处理器；端点文档不收入该路径。 |
| `/v1/realtime/translations` | ✅ | `router/relay-router.go:79-88`、`controller/relay_translations.go:16-60`、`relay/realtime_translations.go:34-78` | 第四批。公开路由注册到 `RelayTranslations`，准备实时计费并选择渠道，再连接翻译适配器；结束连接时按翻译用量结算。 |
| Safeguard 分类器核心 | ✅ | `setting/safeguard_setting/config.go:18-68`、`service/safeguard/classify.go:141-187`、`controller/safeguard.go:31-70` | 第三批。`systemone`、`llm`、System One 到 LLM 的失败回退、MCP 工具和 HTTP 手动调用均已存在。 |
| Safeguard 阻塞动作 | ✅ | `controller/relay.go:198-209`、`relay/safeguard_autoinject.go:77-105` | 第三批。`block` 在首次渠道请求前返回本地 400，并设置 `skip_retry`。 |
| 按 token 开启自动分类器 | ✅ | `model/token.go:31-38`、`model/token_cache.go:220-238`、`middleware/auth.go:530`、`:692`、`relay/safeguard_autoinject.go:24-38` | 第三批。认证中间件把 `token_safeguard_classifier` 写进 Gin context，自动入口同时要求全局开关与 token 开关，两者都满足时才判定。 |
| 自动分类器短超时与限流 | ✅ | `relay/safeguard_autoinject.go:56-75`、`:108-117` | 第三批。默认 5 秒，每分钟每个 token 20 次，零表示不限制。 |
| Claude 流式自动分类结果 | ✅ | `relay/claude_handler.go:220-232`、`relay/channel/claude/relay-claude.go:202-208`、`relay/safeguard_autoinject.go:337-413` | 第三批。首个 `message_start` 前写一个网关自有事件。 |
| 非流式自动分类结果 | 🟡 | `relay/safeguard_autoinject.go:311-336`、`relay/claude_handler.go:246-262`、`relay/compatible_handler.go:262-267` | 第三批。`AttachAutoVerdict` 已能写入正文；Claude 流式判定帧改在出站 body 构造前安装，判定不再依赖响应后的回调。非流式回答的 handler 尚未调用 `AttachAutoVerdict`。 |

## 六个真实复现场景

### 1. Claude Code 经网关请求 OpenAI 上游时 `cache_read_input_tokens` 为零

Claude Code 第一轮写入缓存，第二轮读到的 `cache_read_input_tokens` 为 0。普通 OpenAI 兼容渠道过去会删除 Claude 的 `cache_control`，Claude 的会话标识也没有生成 `prompt_cache_key`。当前会话键会从 `metadata.user_id.session_id` 派生，断点只在渠道开启 `cache_control_passthrough` 时发送（`relaykit/relayconvert/internal/claude_messages/to_oai_chat_req.go:33-80`、`:170-216`）。因此该场景在支持该成员的渠道上已修复，在未开启开关的严格兼容渠道上仍不应期待缓存命中。

### 2. OpenAI SDK 请求 Claude 上游时没有缓存断点

OpenAI SDK 不发送 `cache_control`，转换后的 Claude 请求过去每次都按完整输入计费。当前 `ApplyPromptCachePolicy` 在前缀估算达到门槛后写字，最多保留四个断点，并避开最新助手轮次（`relay/prompt_cache.go:8-20`、`relaykit/relayconvert/request_repairs.go:16-69`）。会话继续使用同一渠道与同一 key 时，第二轮可以命中该前缀。

### 3. Codex 在 Responses、Chat 与 Claude 之间往返时丢失加密推理

Codex 返回带 `encrypted_content` 或 `rs_*` 的 reasoning item，下一轮经 Chat 或 Claude 渠道重放。Responses DTO 现在保留 `encrypted_content`，Responses 到 Claude 也不再产生空 user 轮（`relaykit/dto/openai_response.go:438-442`、`relaykit/relayconvert/internal/oai_responses/to_claude_messages_req.go:257-297`）。生产路径尚未把 Responses 原生值密封进 carry sidecar，转换诊断仍记录 `continuation_state_unsent`，因此该场景只完成部分修复。

### 4. Claude Code 经 Chat 上游后切回原生 Claude 渠道

客户端把 Chat 上游产生的无签名 thinking 带回原生 Claude 渠道时，Anthropic 会拒绝该块。网关出站前会删除自己写入的 `newapi:v2:` 载体，不会伪造 Anthropic 签名（`relaykit/relayconvert/request_repairs.go:105-124`、`relay/claude_handler.go:183-199`）。客户端自己带回且没有原生签名的 thinking 仍可能被上游拒绝，这是当前保真边界。

### 5. 工具调用缺少 `tool_result` 时 Claude 拒绝历史

工具进程崩溃后，历史保留 assistant 的 `tool_use`，下一轮却没有对应 `tool_result`。Claude 上游返回 `tool_use ids were found without tool_result blocks`。当前 `sanitize.ClaudeMessages` 会补入 `is_error: true` 的占位结果，不重排消息；无主结果会保留文字并去掉工具结构（`relaykit/relayconvert/internal/sanitize/tool_calls.go:15-50`、`:101-185`）。主要 Chat/Responses 到 Claude 入口已经调用该修复。

### 6. `reasoning.effort=minimal` 打到不支持的渠道

请求带上游不认识的 `reasoning.effort` 时，过去只会换渠道，下一个渠道仍返回 400。重试循环现在会从 400 或 422 错误正文学习未知成员，按渠道、模型和参数缓存十分钟（`relay/upstream_param_learning.go:19-44`、`:96-164`、`controller/relay.go:275-281`）。Claude 与 Chat handler 在构造出站 body 时调用 `PrepareOutboundBody`（`relay/upstream_param_learning.go:139-169`、`relay/claude_handler.go:269-271`、`relay/compatible_handler.go:265-267`），因此同一渠道与模型的后续请求不再发送被拒绝的成员。
