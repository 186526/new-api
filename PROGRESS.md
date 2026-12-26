# Go 模块迁移与网关修复

基线为 `1183e5660`，移植参考为 `ebecf2be2`。

- [x] 保存旧版回放程序和五轮基准。
- [x] 迁移主模块、RelayKit、TokenKit 和构建配置，验证新旧回放程序。
- [x] 修复账号、渠道与分组权限。
- [x] 验证充值、实时请求、图片和搜索的实际结算。
- [x] 补齐协议转换与媒体输入处理。
- [x] 更新模型、任务插件、工具链和依赖。
- [x] 执行全仓回归和性能对照。

## 本轮按业务语义移植了以下上游提交

- 账号、个人统计与访问权限使用 `7ff301fbe`、`db1ea6e96`、`69b6fd004`、`8542c9d64`。
- 音频、实时请求、充值、搜索和图片结算使用 `eacc5ef50`、`ecb04deef`、`cfa2d8fc3`、`97eef98d8`、`bce0802e6`、`b373c5fee`。
- Responses、Claude 和媒体输入使用 `dea1ad314`、`9cf7a50d0`、`2f085577c`、`39be81d53`、`712452ffe`、`48b80d5d8`。
- 模型能力与任务插件使用 `20649adf1`、`9e6e9e77e`、`bd900c868`、`159636f1d`、`1ed507031`。
- 依赖与构建工具链使用 `8a84f11a2`、`4efdd213f`。

## 三个模块可以在关闭 Go 工作区时独立构建

主模块为 `github.com/186526/new-api`，子模块分别为 `github.com/186526/new-api/relaykit` 与 `github.com/186526/new-api/tokenkit`。根模块通过本地 `replace` 连接两个子模块。外部项目已通过本地替换完成编译。使用远端 `@master` 安装需要先将迁移提交推送到仓库。

在根目录运行 `bash scripts/check-go-modules.sh` 可以复查三个模块的身份、导入、依赖图和版本注入。脚本按 `no_web_assets,hookjs_wasi` 构建临时程序，同时检查 `go version -m` 和 `--version`。CI 运行同一脚本。使用迁移前后分别构建的程序设置 `REPLAY_TEST_BINARY`，两次 `TestGatewayReplayPreviousBinary` 均实际执行并通过。模块边界、搜索传输类型及 RelayKit 的 Go 1.25.1 兼容性测试通过。

## 回归测试覆盖了权限、结算及流式交付

在 `GOWORK=off` 环境中，三个模块分别通过 `go mod tidy -diff`、`go vet ./...` 和 `go build ./...`。根目录的 `make test` 通过 122 个测试包，以下 QuickJS/WASI 专项命令通过 51 个测试包。两组测试存在重叠。认证、账本、计费、渠道权限、模型广场、协议转换和路由的竞态测试通过。`git diff --check` 通过。

```bash
go test -tags hookjs_wasi ./pkg/hookjs/... ./service/redaction/... ./service/mcp/... ./middleware/... ./relay/... ./controller/... ./model/... ./router/...
go test -race -count=1 ./model ./service ./controller ./middleware ./router ./relay/common ./relay/channel/{openai,claude,gemini} ./pkg/perf_metrics ./relay
(cd relaykit && go test -race -count=1 ./relayconvert ./relayconvert/internal/{oai_responses,claude_messages})
```

- 动态码并发消费、事务回滚、用户改名后的统计隔离、渠道字段裁剪和分组可见性用例通过。分范围的个人访问令牌读取或改写敏感配置时还需要 `channel:sensitive_write`。单批标签渠道的列表和搜索分别执行 4 次和 2 次 SQL。
- 音频与 Realtime 在单价 0.02 美元、每美元 500,000 额度、分组倍率 0.75 时均结算 7,500 额度。钱包、API Key、渠道和日志与会话累计的 0.015 美元一致。Creem 并发补单与回调、图片实际数量、原生搜索次数和渠道重试时 Hook 工具只计费一次的用例通过。
- 流式测试覆盖推理与正文分离、终帧补全、工具身份冲突、参数上限、取消及客户端断连。OpenAI 终态测试分别控制上游先关闭和处理回调先结束的顺序，竞态检测下重复 5,000 轮通过。四种 Base64 输入及非法媒体拒绝用例通过。
- 在 `web/` 下运行的 `bun install --frozen-lockfile`、`bun run i18n:check`、`bun check -b`、`bun run lint`、`bun run format:check`、`bun run lint:plugins`、`bun run format:plugins:check`、`bun run copy:audit` 和 `bun run build` 均通过。默认并发下有等待超时，使用 `bun run test --maxWorkers=8` 后 306 个文件中的 3,318 项测试全部通过。生成的 Hook 类型声明保留 8 条 `no-var` 警告。

## 同机五轮基准的耗时和分配量均在约定范围内

使用 Go 1.26.12，在同一台 linux/amd64 机器上固定四个逻辑处理器，交替执行基线与本轮版本。每项使用 `-benchmem -cpu=4 -benchtime=650ms`，取五次中位数。以下结果衡量本地请求处理，未包含上游网络等待。测量期间另有控制器竞态测试运行。

- `BenchmarkGatewayPassThrough` 的 4 KiB 和 1 MiB 请求耗时分别降低 1.48% 和 0.90%。
- `BenchmarkPrepareChatViaResponses` 的 1 KiB、128 KiB 和 1 MiB 请求耗时分别增加 3.93%、2.44% 和 1.97%。
- `BenchmarkResponsesRequestToChat` 的同组三种请求耗时分别降低 9.33%、14.13% 和 10.00%。全部八项的每次分配字节数最大增幅约为 0.01%，与耗时增幅均低于 5%。

## 上线前需要由主节点完成动态码字段迁移

主节点先为 `TwoFA` 添加默认值为零的 `last_used_step`，其他节点随后升级。应用回滚时保留该列。历史消费、充值和余额保持原样。此次验证使用 SQLite、禁用 Redis 和模拟 Redis 的环境，未连接独立 MySQL、PostgreSQL 或生产 Redis，也未执行线上压测。仓库未配置单独的 `release-check`。
