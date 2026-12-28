# 网关运行配置

## Compose

`docker-compose.yml` 使用 CI 已发布的镜像。设置 `NEW_API_TAG` 为同一提交的 `sha-<commit>`，网页镜像自动追加 `-web`。准备可由 UID 和 GID 10001 写入的 `./data` 与 `./logs`。通过部署环境注入以下变量，勿把值写入版本控制。

- `POSTGRES_PASSWORD` 和 `SQL_DSN` 对应服务 postgres、数据库 new-api 和用户 root。
- `REDIS_PASSWORD` 与 `REDIS_CONN_STRING` 对应主服务 redis。另用 `REPLAY_REDIS_PASSWORD` 和 `REPLAY_REDIS_CONN_STRING` 指向 replay-redis。两个服务使用各自的 6379 端口，不向主机发布。
- `CRYPTO_SECRET` 和 `SESSION_SECRET` 各用独立的持久随机值。升级时保留现有值。HTTPS 控制台须配置安全 Cookie 与准确的可信来源。

先运行 `docker compose config --quiet`。本地运行使用 `docker compose up -d`，网页从 3000 端口提供同源 API、流和 WebSocket 代理。回放实例使用 64 MiB 内存硬限、128 MiB 容器上限和 64 个客户端上限。独立连接池及逻辑容量见[回放指南](gateway-replay.md)。服务端健康检查访问 `/healthz`。

## 回放隔离验证

在隔离测试环境把 `redis-server` 放入 PATH，从应用根目录执行以下命令。测试启动临时实例并使用合成请求。确认相关测试均显示 PASS，缺少二进制导致的 SKIP 不计入验收。

```bash
GOTOOLCHAIN=go1.26.12 GOWORK=off go test -v -count=1 \
  -run 'Test(ReplayStorageBudgetGuard|GatewayReplayTwoRedis|ReplayTwoRedisConcurrentAccounting|ReplayTwoRedisExpiryAndCancellation|ReplayArchiveOOMPreservesRelay|ReplaySamplingWithRedis|ExactCacheTwoRedis)$' \
  ./service/replay ./router
```

检查回放库和主库的实例身份、内存策略及硬上限。默认 64 MiB 硬上限扣除三类数据的 44 MiB 后，还留有 20 MiB 用于索引、键和分配器等开销。实际占用随请求大小和连接数变化，仍需监测拒写与内存占用。

CI 通过当前构建的基准程序检查进程间协议。跨版本验收时，按[回放指南](gateway-replay.md#跨版本比较)在旧版应用目录构建基准程序，将其绝对路径传入当前版本的 `REPLAY_TEST_BINARY`，再执行 `go test -v -count=1 -run '^TestGatewayReplayPreviousBinary$' ./service/replay`。

## 批处理计费与核账

先升级迁移节点创建批处理输入文件归属表及操作表。没有归属记录的旧输入文件必须重新上传。管理节点使用有期限的操作记录轮询上游。默认轮询间隔 60 秒，最长跟踪 86400 秒。新配置使用 `batch_settlement_setting.pricing_version=2`，缺少用量或报价时按 `fallback_usd` 每条 0.002 美元计算。旧配置显式保存的 `precharge_per_request` 仍按内部额度读取，包括零。无 Redis 且无区域租约时使用主库事务。区域租约不可用时不得改走数据库钱包。

上游提供 `request_counts` 时，管理节点核对总数、成功数和失败数，并将成功数与输出文件中的有效结果数比较。文件缺失或截断且成功数不符时保留预扣，超时转待核账。提交后删除原密钥不影响差额结算，原密钥的用量记录保留，认证保持失效。

管理节点接管过期操作时，预扣前只释放能核实归属的预算。已预扣且确认未发送的操作退回钱包与密钥额度。Redis 读取暂时失败时保留操作，等待下次接管。缺失预算归属或账本凭证的记录进入待核账，不能直接通过核账接口退款。

提交结果不确定时保留原预留，禁止直接重发批次。管理员在登录会话中通过 `GET /api/audit/batch-reconciliation?offset=0` 查看待核账操作，每次最多 100 条。先对照渠道、输入文件、上游批次状态、预留和结算证据。超级管理员在同一路径 POST 提交 `operation_id`、`reason` 和 `action`。

- `link` 还需 `batch_id`，服务端核对同一渠道及输入文件后恢复轮询。
- `settle` 还需 `actual`，填写最终应收的内部额度总数。
- `refund` 用于确认无需收费的操作，退回预留。

保留原因和处理人审计。日志投递失败时检查独立日志数据库，避免再次执行钱包结算。旧批次缺少可靠凭证时保持待核账。区域记录只读核对，禁止依据余额差异直接修账。

## 插件升级和回退

迁移节点先创建 `plugin_releases` 与 `plugin_bindings`。管理节点和代理节点在开始接收请求前读取启用的绑定，初次加载失败会停止启动。检查数据库迁移、摘要、版本、配置以及同一渠道的 Provider 冲突。运行中加载失败时保留上一版本。通过插件管理页核对在线节点的版本摘要。回退应用镜像前先停用不兼容的绑定，保留版本表、绑定表和任务记录。各类插件支持范围见 [插件契约](plugin-api/v1.md)。

所有节点的 `PLUGIN_SHARED_ROUTING` 默认关闭。需要同一渠道类型承载多个任务插件时，在所有管理节点和代理节点统一设置为 `true`，核对插件版本与路由后再启用共享绑定。同一协议的候选插件按插件键名排序。共享 GET 查询按当前用户和任务平台匹配，无法确认唯一归属时返回 404。历史数字平台对应多个插件时，指定插件前缀也无法查询或引用该任务。启用前须核对未完成的历史任务。回退前先停用有冲突的绑定，并把调用方切回原有地址。

## 追踪和插件

外部追踪默认关闭。经授权后设置 `OTEL_TRACES_EXPORTER=otlp`，使用 OTLP HTTP 的 `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` 指定完整接收路径。Langfuse 使用其 OTLP traces 接收路径。通过受控环境注入导出头，禁止在日志中记录。支持 `OTEL_SERVICE_NAME` 与 `OTEL_SDK_DISABLED`。每个进程的异步队列最多 1024 个跨度，每批最多 128 个，关闭刷新最多三秒。仅记录受控运行属性，不采集正文和工具参数。

`PLUGIN_CONCURRENCY` 控制并发执行数，`PLUGIN_MAX_PARKED` 限制挂起数量，`PLUGIN_IDLE_POOL_SIZE` 限制空闲实例数。环境变量中的正数上限为 65536。未指定正数时，并发数取进程并行度并限制在 8 到 32 之间，空闲上限默认等于并发数，挂起上限默认取 64 与四倍并发数中的较大值。内置任务插件在启动时加载环境配置后使用相同限制。`PLUGIN_MEMORY_LIMIT_MB` 限制单次 JavaScript 调用的内存，默认 512 MiB，零表示取消限制。可用 `go run . plugin lint plugins/tasks/sora/plugin.js` 检查内置脚本。第三方任务插件接口见 [v1 契约](plugin-api/v1.md)。
