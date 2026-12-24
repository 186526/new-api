# 后端已支持而前端尚未接线的功能

本文件记录网关后端已经实现、但管理界面还没有入口或只读显示的功能，按交付批次分组。每项写明后端位置、界面缺口与本轮处理方式。已经接线的项目从这里删除，不保留新旧对照。

## 第一批（本轮交付）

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

## 第二批（本轮交付）

| 功能 | 后端位置 | 界面 | 状态 |
| --- | --- | --- | --- |
| Claude 提示缓存注入 | `setting/cache_setting/config.go` | 计费设置页「缓存与批量结算」：自动注入、工具、系统、上一轮、最小 token、断点上限 | 已交付 |
| Gemini 显式缓存 | `setting/geminicache_setting/config.go` | 同一区域：开关、缓存有效期、续期间隔、最小 token | 已交付 |
| 转发批量结算 | `setting/batch_settlement_setting/config.go` | 同一区域：开关、轮询间隔、最长跟踪时长、每请求预扣 | 已交付 |
| 任务价格倍率 | `setting/task_pricing_setting/config.go` | 缺独立表单 | 未交付，见下 |

任务价格倍率 `task_pricing_setting.sora_size_ratio` 与 `task_pricing_setting.vertex_resolution_4k_ratio` 是两个模型名到倍率的 JSON 对象。模型价格页的「工具价格」编辑器只写 `tool_price_setting.prices`，两者键不同，不会覆盖。这两个键目前没有表单，管理员只能在原始选项 JSON 中修改；它们应当以「视频尺寸倍率」与「4K 分辨率倍率」两张键值表放进模型价格页，与工具价格并列。本轮未实现。

## 调查后排除的项目

- `image_compression_setting` 的 24 个字段：已有独立设置页，不在选项 JSON 中缺入口。
- `reasoning.scale_metric`：属于只读运行状态，不是可编辑选项。
- `redaction_setting` 的三个协议键：只读运行状态，由进程上报，管理员不配置。
- `avg_ttft_ms`、`tool_cache_hits`：消费日志字段，不是选项。
- `model_setting.all_channels`：由渠道编辑页的分发范围选择器写入，前端已经覆盖。
