# 网关按模型选择决策供应商

客户端使用 `POST /v1/decisions`、`POST /v1/systemone` 或 `POST /v1beta/decisions`。TypeSafe SDK 可以继续使用 `/systemone/v1` 作为服务根地址。`GET /systemone/v1/models` 列出当前分组和密钥可用的决策模型。[在线指南](/docs/decisions) 提供三种客户端的示例。

下面的示例使用 TypeSafe 模型名 `jev-latest`。将 `BASE_URL` 设为网关根地址，将 `API_KEY` 设为已授权的网关密钥。执行请求会按实际用量收费。

```sh
curl "$BASE_URL/v1/decisions" \
  -H "Authorization: Bearer $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"jev-latest","input":"请退还重复扣款。","questions":[{"name":"refund","type":"predicate","instructions":"是否要求退款？"}]}'
```

网关把 `predicate` 转为 `noul`，从返回的正向概率还原 `answers[0].probability`。OpenAI 客户端按问题数组顺序读取答案。Gemini 与 System One 客户端按问题名称读取答案。选择题保留选项类型。评分跨转只允许 2 至 10 级，无法还原评分置信度时拒绝转换。目标无法表达定位题、扩展题型或输入证据时，网关会在发送前拒绝请求。

## 管理员可以限制每个渠道及模型的能力

TypeSafe 使用 `https://api.typesafe.ai` 和 Bearer 认证。System One Compatible 支持自定义服务和 Inception、Liquid、Foundry、Baseten、SubQ、Fireworks、Dynamo 预设。使用私有部署时请填写部署根地址、实际部署名和价格。渠道设置中的 `decision` 对象可以配置协议、路径、题型、媒体、上下文以及 `models` 中的逐模型限制。网关取各项限制的交集。SubQ 默认发送 `store: false`。

管理员确认目标服务后，可以在渠道页面把仅含 Jev 模型的 OpenAI 渠道原地转成 TypeSafe，也可以恢复 OpenAI 类型。事务保留渠道 ID、密钥、模型映射、使用额度和各项覆盖，并重建能力索引。混合渠道、NewAPI 和 AdvancedCustom 渠道保持原有配置。拆分混合渠道时请单独配置新渠道，并检查原有分组和密钥权限。

默认执行严格转换。管理员在渠道的 `decision.loss` 中逐项允许 `flatten_messages`、`stringify_structured_input`、`stringify_descriptions`、`allow_image_reordering` 和 `omit_optional_metadata`。管理员可以在消费日志的 `other.admin_info.decision.attempts` 查看实际协议、渠道、价格标识和转换诊断。

请求上限为 32 MiB，并受网关与供应商更低的限制约束。TypeSafe 图片和长上下文使用对应的 Danger Zone 请求头或渠道授权。管理员需要开启出站请求保护，并将图片域名加入抓取设置的允许名单。网关只下载 HTTPS 图片，每次重定向都会重新检查域名及端口。每张图片限 15 MiB 和 3 秒，每次请求合计 30 MiB，最多同时下载 4 张。重试共享下载预算。网关根据目标能力选择 multipart 或 JSON，并检查最终编码体积。

为 OpenRouter 渠道配置 `decision.region` 时，管理员还需在「参数覆盖」中设置 `provider.only`。例如，`{"provider":{"only":["approved"]}}` 中的 `approved` 应替换为已确认符合该区域要求的供应商标识。客户端可以进一步缩小范围。管理员名单缺失或双方名单没有交集时，网关会在发送前返回 403。网关关闭 OpenRouter 自动切换供应商的功能。

Perplexity 的 `mode: "web_grounding"` 需要渠道启用 `decision.allow_web`，分组和密钥同时允许 `tools-search` 与 `tools-fetch`。网关按上游报告的搜索和抓取次数分别计费。

## 别名授权和价格在每次尝试时生效

管理员在网关策略中编辑 `decision_setting.aliases`。下面的 `decision-fast` 是示例别名。

```json
[{"name":"decision-fast","members":[{"model":"gpt-6-luna","provider":"openai"},{"model":"jev-latest","provider":"typesafe"}],"cross_provider_failover":true}]
```

密钥必须获准使用别名和同一分组内的目标成员。跨供应商切换默认关闭。网关只对确认未发送或明确未执行的请求尝试下一个目标。普通 503、发送后断连、System One 429、内容拒答及回译失败都会停止。转发前按显式别名价、`decisions/<实际模型>`、实际模型通用价的次序查价。没有适用价格的请求在发送前拒绝。新的尝试复用预扣，仅补足差额，按最终用量结算。上游提供有效用量时，题级拒答转为 System One 的 422 或回译失败返回 502 仍会结算一次。

渠道把公开模型映射到内部部署名时，网关优先查找部署名的价格。只有部署名未单独定价、当前分组也没有公开该部署名时，网关才使用映射前的公开模型价格。模型列表查询失败时，网关会停止请求。

Playground 的转换预览只执行本地转换，远程媒体仍待验证。实际发送与正式入口一样计费。异步脚本可以使用 [ctx.tools.decide](gateway-hooks.md)。关闭 `decision_setting.enabled` 可停用新增入口，原有 Jev 的 System One 请求仍可使用。
