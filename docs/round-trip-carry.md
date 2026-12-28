# 跨协议推理状态

Chat、Responses、Claude Messages 与 Gemini 保存推理状态的字段各不相同。网关的设计是把当前目标协议无法表达的签名和加密推理状态封装成有版本号、可校验的 sidecar，并放在目标协议能够原样带回的字段中。sidecar 下次经过网关时可以被解封，协议本身不认识它也不会主动解释其中的内容（`relaykit/relayconvert/internal/carry/carry.go:1-13`）。响应转换完成后，`service/reasoning_roundtrip.go` 调用 `relaykit/relayconvert/reasoning_roundtrip.go` 保存跨协议状态。

## 包装位置与信封

Claude 历史把网关 carrier 放在 `redacted_thinking` 内容块的 `data` 中（`relaykit/relayconvert/internal/carry/carry.go:51-54`，`:211-225`）。Chat 历史把它放在 `reasoning_details` 数组中类型为 `reasoning.encrypted` 的条目中（`relaykit/relayconvert/internal/carry/carry.go:241-280`）。读取时以最新条目的 carrier 为准，因为同一状态会随最近几轮历史重复出现。

信封版本固定为 `1`，包含以下字段（`relaykit/relayconvert/internal/carry/carry.go:67-80`）：

- `v` 是信封版本。
- `kid` 标识密封时使用的密钥，供运维人员确认轮换前的 carrier 由哪个密钥生成。
- `src` 与 `dst` 记录来源协议和目标协议。
- `turn` 保存本轮工具调用的摘要。
- `sig` 保存按工具调用标识索引的签名。
- `reason` 保存最近两轮的推理内容。

`MaxCarrierBytes` 把随机 nonce 与 AES-GCM 密文的合计长度限制为 32 KiB。`Seal` 在编码这些字节之前检查长度，超过上限时返回 `ErrTooLarge`，网关不把可能被历史复制并再次放大的超长值写进请求（`relaykit/relayconvert/internal/carry/carry.go:41-44`，`:115-140`）。

## 加密与密钥

carrier 的文本前缀是 `newapi:v2:`。前缀之后是原始 URL 安全的 base64，内容依次为随机 nonce 与 AES-GCM 密文（`relaykit/relayconvert/internal/carry/carry.go:31-39`，`:109-140`）。`service.reasoningKey` 使用共享的 `CRYPTO_SECRET`、用户编号和渠道编号派生密钥。缺少有效身份、渠道或至少 16 字节的秘密时跳过密封。密钥环使用标识 `relay`。

`Open` 会拒绝前缀不符、base64 无法解码、密文长度不足、认证失败或信封版本不符的值，并以 `false` 报告失败（`relaykit/relayconvert/internal/carry/carry.go:143-175`）。上游返回的原生值不会被误当成网关 carrier。更换 `CRYPTO_SECRET` 后，旧 carrier 无法解开，调用方回到原生字段；多节点部署必须为所有节点设置相同的 `CRYPTO_SECRET`。

## 最近两轮与轮次摘要

调用方在写入前使用 `TrimReasoning` 后，`reason` 只保留最后两轮内容，较早状态会从 carrier 中删除（`relaykit/relayconvert/internal/carry/carry.go:182-193`）。两轮合并超出上限时只保留最新一轮。跨协议恢复仅使用最新有效轮。

`TurnDigest` 按顺序对每个 `tool_use` 的 `id`、`name` 和 JSON `input` 做带长度前缀的 SHA-256，并保留摘要前 16 个十六进制字符（`relaykit/relayconvert/internal/carry/carry.go:354-374`）。普通文本、提示词措辞和没有工具调用的对话轮不会改变 `turn`。这样客户端重写可见文本时仍能找到工具调用对应的推理状态，而工具参数一旦变化，摘要也会变化。

## 发往原生上游前剥离

Claude carrier 在请求离开网关前由 `StripGatewayCarriers` 删除，避免 Anthropic、Bedrock、Vertex 等原生上游把它当作真实的 `redacted_thinking` 块（`relaykit/relayconvert/request_repairs.go:105-113`）。原生 Claude handler 在客户端搜索回填和上下文压缩之后、上下文管理与缓存处理之前执行剥离（`relay/claude_handler.go:174-198`）。其他请求转换为 Claude 方言后，`relay/compatible_handler.go:234-242` 再执行一次剥离，覆盖转换过程中从其他协议带来的 carrier。

Chat 侧的 `StripChatCarrier` 删除 `reasoning.encrypted` 中的网关值，并保留同一数组中的其他原生条目。数组中只有 carrier 时，它返回 `nil`，最终请求不会留下空的 `reasoning_details` 成员（`relaykit/relayconvert/internal/carry/carry.go:283-310`，`relaykit/relayconvert/reasoning_carry.go:17-29`）。

固定处理顺序记录在 `relaykit/relayconvert/internal/pipeline/pipeline.go:1-41`，依次为解封 sidecar、执行上下文管理、修复工具配对、裁剪缓存断点、剥离出站字段。按这个顺序，先解封可以保留上一跳状态，最后剥离可以保证目标不能理解的 carrier 不会到达原生上游。`pipeline` 当前真正调用工具配对和断点裁剪，其它阶段由各协议入口负责。各协议入口在恢复时优先保留原生字段。

## 与原生状态共存

目标协议保留原生字段时，原生字段是首选状态。只有当 Chat 历史中确实存在网关 carrier 时，Chat 到 Claude 的转换才会把它放回网关自己的 `redacted_thinking` 块，并且不会伪造 Anthropic thinking 内容（`relaykit/relayconvert/internal/oai_chat/to_claude_messages_req.go:387-404`）。原生 `reasoning_details` 中的其他条目保持原样，因此原生加密推理仍由原提供方解释。原生字段不可用时，协议转换才需要把状态写入 sidecar。

Responses 的 reasoning item 已经可以编码和解码 `encrypted_content`（`relaykit/dto/openai_response.go:438-441`，`:497-511`）。原生值不可直接表示时，跨协议响应由 `PreserveReasoning` 携带状态。

## 适用范围

网关支持 Chat、Responses、Claude、Gemini 单候选非流式转换，并在 Claude、Bedrock 以及 Responses 转 Chat 的流式终态处理中保存可确认的状态。没有完整终态时跳过保存。多候选结果、其他增量流和原始字节透传不保证状态往返。
