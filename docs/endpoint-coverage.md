# 新增端点的转发范围

本文按端点列出当前路由、能够接收请求的渠道以及渠道无法处理时返回的结果。文件、批次、Assistants 和 Responses 对象路由位于 `router/relay-router.go` 的 `/v1` 路由组中，并且都安装在 `middleware.Distribute()` 之后。文件与批次处理器位于 `controller/upstream_proxy.go`。

## `POST /v1/tokenize`

`POST /v1/tokenize` 在 `router/relay-router.go:108` 注册到 `controller.Tokenize`（`controller/tokenize.go:30-60`）。最小请求体包含 `model` 与 `input`，成功响应包含 `object`、`model` 和 `tokens`。请求体也可以使用 `messages` 消息列表代替字符串 `input`。控制器检查令牌是否允许该模型，随后调用 `service.CountRequestToken` 在本地计数（`controller/tokenize.go:44-60`）。该端点不发送生成请求，也不扣费。注：`Tokenize` 函数注释声称它不选择渠道，但该路由仍位于 `middleware.Distribute()` 之后，带 `model` 的请求会先尝试渠道选择，见下一段。

路由安装在 `/v1` HTTP 路由组的 `middleware.Distribute()` 之后（`router/relay-router.go:89-109`）。`middleware.Distribute()` 对无模型请求直接继续，对有模型的请求会尝试按模型和分组选择渠道（`middleware/distributor.go:100-125`）。因此 `Tokenize` 收到带 `model` 的请求时，渠道选择先于本地计数发生；当前没有渠道能服务该模型时，请求在到达 `Tokenize` 前失败。

OpenAI 家族模型使用与模型对应的 tiktoken 编码，其他模型使用估算器（`tokenkit/tokenizer.go:25-56`、`tokenkit/tokenkit.go:137-145`）。计数本身不向任何渠道类型转发，带模型的请求仍先经过渠道选择。缺少模型或输入时返回 HTTP 400，模型不受令牌许可时返回 HTTP 403（`controller/tokenize.go:32-47`）。`POST /v1/messages/count_tokens` 在计数前运行同一套预处理，顺序为 `contextmgmt` 到 `sanitize`（`controller/relay_count_tokens.go:21-66`）。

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

`GET /v1/responses/:id` 与 `DELETE /v1/responses/:id` 注册在 `router/relay-router.go:128-129`，由 `ProxyResponsesObject` 处理（`controller/upstream_proxy.go:50-84`）。处理器通过 `service/upstreamobject.Resolve` 从对象 ID 读取渠道（`service/upstreamobject/ref.go:68-85`）。文档约定的 Responses 对象 ID 形式是 `response-<channelID>-<上游 id>`，当前 `service/upstreamobject` 只识别 `file-<channelID>-...` 与 `batch-<channelID>-...`，尚未识别 `response-<channelID>-...`（`service/upstreamobject/ref.go:19-25`）。

Responses 创建路径也不会把上游响应 ID 改写为带渠道前缀的 ID。`ProxyResponsesObject` 在 `upstreamobject.Resolve` 失败时直接回答 HTTP 404 与错误码 `response_not_found`（`controller/upstream_proxy.go:53-57`）。因此普通 `response...` ID 的 `GET` 与 `DELETE` 当前都返回这个 404，尚未到达 OpenAI 对未知对象约定的 `DELETE` 响应。

解析成功并找到渠道后，处理器向该渠道的上游发送对 `/responses/:id` 的读取或删除请求。上游删除成功时原样返回上游 JSON。上游对读取返回 404，或对象所属渠道已经不存在时，`writeResponseObjectMissing` 对 `GET` 返回 404 `response_not_found`，对 `DELETE` 返回 HTTP 200 与 `{"object":"response.deleted","deleted":true}`，响应不含摘要正文（`controller/upstream_proxy.go:58-83`）。

Responses 创建路径没有调用 `service/upstreamobject.WrapID`，`service/upstreamobject` 也没有 Responses ID 类型，因此当前不能通过响应前缀找回创建该对象的渠道。

## `/v1/realtime/translations`

`GET /v1/realtime/translations` 在 `router/relay-router.go:87` 注册到 `controller.RelayTranslations`（`controller/relay_translations.go:16-60`）。控制器准备实时计费并选择渠道，然后调用 `TranslateRealtime`（`relay/realtime_translations.go:34-78`）。该函数升级客户端 WebSocket，把上游路径设为 `/realtime/translations`，通过渠道适配器打开同一条实时通道。当前明确的适配器是 OpenAI 与 Advanced Custom（`relay/channel/openai/adaptor.go:750-759`、`relay/channel/advancedcustom/adaptor.go:284-300`），前者还单独改写 Azure 的实时连接地址（`relay/channel/openai/adaptor.go:165-174`）。其它渠道适配器是否能够打开实时连接由 `DoRequest` 决定。适配器不可用时返回 HTTP 400 与 `invalid_api_type`（`relay/realtime_translations.go:51-59`）。上游没有打开实时通道时返回 `do_request_failed`（`:61-67`）。翻译事件交给 `openai.OpenaiRealtimeTranslationHandler`，结束后按上游模型和翻译用量调用 `PostWssConsumeQuota`（`relay/realtime_translations.go:70-77`）。

`/v1/realtime` 继续使用 `RelayFormatOpenAIRealtime` 转发普通实时会话（`router/relay-router.go:82-84`）。翻译路由沿用查询参数中的 `model` 选择渠道，未指定模型时 `TranslateRealtime` 把上游模型设为 `gpt-4o-transcribe`（`middleware/distributor.go:401-404`，`relay/realtime_translations.go:24-26`、`:47-49`）。当前没有针对翻译端点单独的渠道类型检查或 `unsupported_endpoint` 响应，是否能够打开实时通道由所选渠道的适配器决定。
