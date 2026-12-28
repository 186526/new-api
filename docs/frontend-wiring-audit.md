# 控制台功能入口

本文按功能记录网关的管理接口及控制台位置。运行配置与升级条件见 [运行说明](gateway-operations.md)。

## 账户、计费和网关

| 功能 | 接口 | 界面 |
| --- | --- | --- |
| 模板、预建和审批 | `/api/account-templates`、`/api/pre-registrations`、`/api/invitations`、`/api/invitation-applications` | 用户管理的邀请管理对话框。领取入口为 `/invite`。 |
| 批处理核账 | `/api/audit/batch-reconciliation` | 审计页面的批处理核账区。 |
| 提示词缓存 | `/api/data/prompt-cache` | 仪表盘按小时显示实际用量与费用。 |
| 滚动预算、实验与精确缓存 | `/api/option/rolling_budget`、`/api/option/traffic_experiments`、`/api/option/exact_cache` | 系统设置的请求策略页。 |
| 插件版本与试运行 | `/api/plugin/task/extensions` | 插件页管理版本和实例，查看节点状态并进行本地样例转换。 |
| [模型指纹](playground-dubias.md) | `/pg/dubias/challenges`、`/pg/chat/completions`、`/pg/dubias/analyze` | Playground 聊天页选择模型和分组，打开「模型指纹」并点击「开始」。 |

## 安全和模型设置

| 功能 | 后端位置 | 界面 | 状态 |
| --- | --- | --- | --- |
| 安全分类器双后端 | `setting/safeguard_setting/config.go`、`service/safeguard/` | 安全设置页按后端分别填写 System One 与 LLM 的模型、分组 | 已交付 |
| 分类器自测用例 | `controller/safeguard.go` | 安全设置页可编辑用例、选择预期，逐行显示通过、漏检、误拦、后端不可用 | 已交付 |
| 令牌自动安全判定开关 | `controller/token.go`、`model/token.go` | 令牌新建与编辑页「自动安全判定」开关，新建默认开启 | 已交付 |
| QuickJS Hook | `pkg/hookjs/`、`middleware/hook.go` | 模型设置页「网关 Hook」：脚本编辑、编译检查、`types.d.ts` 下载 | 已交付 |
| 推理强度尾模型 | `setting/model_setting/` | 模型设置页「网关 Hook」区的列表输入 | 已交付 |
| 正文工具调用恢复 | `setting/model_setting/` | 同一区域的 JSON 输入 | 已交付 |
| 流式复读检测 | `setting/operation_setting/general_setting.go` | 同一区域的开关 | 已交付 |
| 本地抓取 User-Agent | `setting/websearch_setting/` | 同一区域的文本输入 | 已交付 |
| 安全判定与 Hook 观察日志 | `service/log_info_generate.go`、`relay/safeguard_autoinject.go` | 日志详情「安全判定」区显示 `newapi_safeguard_classifier` 与 `newapi_hook_observation` | 已交付 |

## 缓存与计价

| 功能 | 后端位置 | 界面 | 状态 |
| --- | --- | --- | --- |
| Claude 提示缓存注入 | `setting/cache_setting/config.go` | 计费设置页「缓存与批量结算」：自动注入、工具、系统、上一轮、最小 token、断点上限 | 已交付 |
| Gemini 显式缓存 | `setting/geminicache_setting/config.go` | 同一区域：开关、缓存有效期、续期间隔、最小 token | 已交付 |
| 转发批量结算 | `setting/batch_settlement_setting/config.go` | 同一区域：开关、轮询间隔、最长跟踪时长、每请求预扣 | 已交付 |
| 任务价格倍率 | `setting/task_pricing_setting/config.go` | `web/src/features/system-settings/models/task-ratios.tsx` 按尺寸编辑 Sora 倍率，按模型编辑 Vertex 4K 倍率。两项通过 `PUT /api/option/batch` 同时保存。 | 已交付 |

## 其他设置和只读字段

- `image_compression_setting` 的 24 个字段：已有独立设置页，不在选项 JSON 中缺入口。
- `reasoning.scale_metric`：属于只读运行状态，不是可编辑选项。
- `redaction_setting` 的三个协议键：只读运行状态，由进程上报，管理员不配置。
- `avg_ttft_ms`、`tool_cache_hits`：消费日志字段，不是选项。
- `model_setting.all_channels`：由渠道编辑页的分发范围选择器写入，前端已经覆盖。
