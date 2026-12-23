# 新增端点的转发范围

本文按端点列出当前路由、能够接收请求的渠道以及渠道无法处理时返回的结果。文件、批次、Assistants 和 Responses 对象路由位于 `router/relay-router.go` 的 `/v1` 路由组中，并且都安装在 `middleware.Distribute()` 之后。文件与批次处理器位于 `controller/upstream_proxy.go`。

## `POST /v1/tokenize`

`POST /v1/tokenize` 注册在 `router/relay-router.go` 的 `/v1` 路由组中，指向 `controller.Tokenize`。最小请求体只包含 `model` 与 `input`，成功响应包含 `object`、`model` 和 `tokens`；处理器同时接受用 `messages` 列表代替字符串 `input` 的兼容写法。控制器检查令牌是否允许该模型，然后调用 `service.CountRequestToken` 在本地计数，不发送生成请求，也不扣费。

路由位于 `middleware.Distribute()` 之后，因此带 `model` 的请求仍先经过渠道选择；`Distribute()` 对空模型请求直接继续。选中渠道后 `Tokenize` 才执行本地计数。

OpenAI 家族模型使用与模型对应的 tiktoken 编码，其他模型（包括 Claude）退回估算器，所以结果对非 OpenAI 模型只是估算值，与上游实际计费不一致。`POST /v1/messages/count_tokens` 在计数前运行同一条预处理管线（`contextmgmt` → `sanitize` → `cachebreak.Trim` → 按目标渠道剥离字段），与 `POST /v1/messages` 实际发送的形状一致。

## `POST /v1/tools/safeguard`

`POST /v1/tools/safeguard` 在 `router/relay-router.go:147` 注册到 `controller.HandleSafeguardClassifier`。该路由与 `tools/search` 和 `tools/fetch` 共用令牌认证与请求限制，并在工具组的 `middleware.Distribute()` 之前注册，因为判定模型和分组来自 `safeguard_setting`，不沿用调用者当前请求选中的渠道（`router/relay-router.go:139-150`，`controller/safeguard.go:31-49`）。

请求体包含 `tool_uses`、`transcript`、`permission_mode` 与 `guidance`，成功响应包含 `status`、`backend`、`model`、`flagged`、`verdicts` 与 `elapsed_ms`（`service/safeguard/server_tool.go:14-50`，`controller/safeguard.go:85-98`）。该端点不使用调用者原请求选择的渠道，而是按 `safeguard_setting` 选择判定模型所在的渠道。判定模型调用按调用者额度预扣和结算，管理员自检跳过计费（`relay/safeguard_upstream.go:165-228`，`controller/safeguard.go:51-70`）。

## 文件接口

`GET /v1/files`、`POST /v1/files`、`GET /v1/files/:id`、`DELETE /v1/files/:id` 与 `GET /v1/files/:id/content` 分别注册在 `router/relay-router.go:200-204`，全部由 `ProxyFiles` 处理（`controller/upstream_proxy.go:30-32`）。这些路由只转发到渠道类型 OpenAI（1）和 Azure。其它渠道回答 HTTP 400，错误码为 `unsupported_endpoint`（`controller/upstream_proxy.go:103-105`）。

网关不保存文件字节。上游成功返回的 JSON 对象由 `copyUpstreamAnswer` 读取，再由 `upstreamobject.Rewrite` 把对象 ID 改写为 `file-<channelID>-<upstream>`（`controller/upstream_proxy.go:201-224`，`service/upstreamobject/ref.go:88-126`）。后续请求从该 ID 解析渠道并去掉网关前缀（`service/upstreamobject/ref.go:34-40`、`:68-85`）。Redis 可用时，`service/upstreamobject` 保存对象与渠道的映射，TTL 为 30 天（`service/upstreamobject/ref.go:13-16`、`:42-65`）。对象所属渠道不存在时回答 HTTP 404 与 `channel_not_found`（`controller/upstream_proxy.go:98-101`）。

上游拒绝文件请求时，处理器保留上游状态码和正文。网关不把非 2xx JSON 改写为 `unsupported_endpoint` 或自己的错误结构（`controller/upstream_proxy.go:211-215`）。

## 批次接口

`GET /v1/batches`、`POST /v1/batches`、`GET /v1/batches/:id`、`POST /v1/batches/:id/cancel` 与 `GET /v1/batches/:id/output` 分别注册在 `router/relay-router.go:205-209`，全部由 `ProxyBatches` 处理（`controller/upstream_proxy.go:34-36`）。这些路由只转发到 OpenAI 与 Azure，其它渠道回答 HTTP 400 与 `unsupported_endpoint`。

批次 ID 改写为 `batch-<channelID>-<upstream>`，`input_file_id`、`output_file_id` 与 `error_file_id` 中的文件 ID 改写为 `file-<channelID>-<upstream>`（`service/upstreamobject/ref.go:109-165`）。网关不保存批次任务。读取、取消和下载输出依靠对象 ID 回到原渠道。

批次结算使用独立设置组 `batch_settlement_setting`。`batch_settle_enabled` 默认为 `true`，`poll_interval_seconds` 默认为 60，`max_track_seconds` 默认为 86400，`precharge_per_request` 默认为 0.002（`setting/batch_settlement_setting/config.go:11-55`）。结算规则是每个批次读取已完成批次的输出文件，按输出中的实际用量为整批写一条消费日志。`service/batchsettle/` 包含 Redis 记录、输出解析、定价结算、单次执行与 `RunLoop`。`main.go:152-160` 在管理员角色调用 `batchsettle.Start`，`batchsettle.Start` 在 Redis 可用且启动时结算开关已经开启的情况下运行循环。`POST /v1/batches` 的上游调用成功后由 `controller/upstream_batch_settlement.go:45-84` 预扣额度并调用 `batchsettle.Track`。结算结果由同一文件的 `SettleTrackedBatch` 写回，消费日志记录在 `model/log_batch.go:14-45`。

## `/v1/assistants`

`GET /v1/assistants`、`POST /v1/assistants` 与 `DELETE /v1/assistants` 注册在 `router/relay-router.go:211-213`，全部由 `ProxyAssistants` 处理（`controller/upstream_proxy.go:38-48`）。这些路由不会转发到任何渠道，固定回答 HTTP 410，错误码为 `assistants_api_retired`，错误文字要求改用 `/v1/responses`。

## `GET /v1/responses/{id}` 与 `DELETE /v1/responses/{id}`

`GET /v1/responses/:response_id` 指向 `controller.RetrieveResponsesObject`，`DELETE` 指向 `controller.ProxyResponsesObject`，两条路由都注册在 `router/relay-router.go` 的 `/v1` 路由组中。`GET` 先按 `service/upstreamobject.Resolve` 查找对象 ID 中的渠道前缀：带 `file-<channelID>-...`、`batch-<channelID>-...` 或 `response-<channelID>-...` 前缀的 ID 交给 `ProxyResponsesObject` 转发到该渠道上游；其余 ID 交给 `controller.RetrieveTaskPluginResponse`，从任务插件存储中读取 Responses 对象。任务插件协议路由（`router/task-plugin-protocol-router.go`）不再重复注册这条 `GET`，因为同一个 Gin 引擎不允许两条同名路由。

非流式 `POST /v1/responses` 的答案由 `relay/channel/openai/relay_responses.go` 的 `writeResponsesJSON` 调用 `upstreamobject.RewriteResponses`，把顶层 `id` 改写为 `response-<channelID>-...`；流式答案的 `response.created` 仍发上游原 ID。`GET` 对不带渠道前缀的 ID 返回任务插件存储的结果（不存在时 404 `response_not_found`）。`DELETE` 对不带渠道前缀的 ID 直接返回 HTTP 200 与 `{"object":"response.deleted","deleted":true}`，与 OpenAI 对未知对象的删除响应一致。

带渠道前缀的 ID 解析失败或所属渠道不存在时，`GET` 返回 404 `response_not_found`，`DELETE` 返回上述删除响应。解析成功时，处理器请求该渠道上游的 `/responses/:id` 读取或删除接口；上游读取返回 404 时按对象不存在回答，不返回摘要正文。处理器只对 OpenAI 与 Azure 渠道转发；其他渠道的 `GET` 按对象不存在回答，`DELETE` 返回删除形状。

## `/v1/realtime/translations`

`GET /v1/realtime/translations` 在 `router/relay-router.go:87` 注册到 `controller.RelayTranslations`（`controller/relay_translations.go:16-60`）。控制器准备实时计费并选择渠道，然后调用 `TranslateRealtime`（`relay/realtime_translations.go:34-78`）。该函数升级客户端 WebSocket，把上游路径设为 `/realtime/translations`，通过渠道适配器打开同一条实时通道。当前明确的适配器是 OpenAI 与 Advanced Custom（`relay/channel/openai/adaptor.go:750-759`、`relay/channel/advancedcustom/adaptor.go:284-300`），前者还单独改写 Azure 的实时连接地址（`relay/channel/openai/adaptor.go:165-174`）。其它渠道适配器是否能够打开实时连接由 `DoRequest` 决定。适配器不可用时返回 HTTP 400 与 `invalid_api_type`（`relay/realtime_translations.go:51-59`）。上游没有打开实时通道时返回 `do_request_failed`（`:61-67`）。翻译事件交给 `openai.OpenaiRealtimeTranslationHandler`，结束后按上游模型和翻译用量调用 `PostWssConsumeQuota`（`relay/realtime_translations.go:70-77`）。

`/v1/realtime` 继续使用 `RelayFormatOpenAIRealtime` 转发普通实时会话（`router/relay-router.go:82-84`）。翻译路由沿用查询参数中的 `model` 选择渠道，未指定模型时 `TranslateRealtime` 把上游模型设为 `gpt-4o-transcribe`（`middleware/distributor.go:401-404`，`relay/realtime_translations.go:24-26`、`:47-49`）。当前没有针对翻译端点单独的渠道类型检查或 `unsupported_endpoint` 响应，是否能够打开实时通道由所选渠道的适配器决定。
