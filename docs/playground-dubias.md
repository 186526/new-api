# Playground 模型指纹

在 Playground 的聊天页选好模型和分组，点击输入框左下角工具栏的指纹图标打开「模型指纹」，核对选择后点击「开始」。每轮最多发送三次单独的非流式 Chat Completions 请求，按当前分组的正常费率结算。点击「停止」会取消正在等待的请求并停止发送后续请求。已经产生的用量仍按网关规则结算。

[Dubias](https://github.com/Ikaleio/dubias) 根据模型生成整数的偏好，与参考库里的模型进行比较。结果列出最多三个候选模型及所属系列。三份样本有效时才显示库内概率。只有一两份有效时只显示排名。有效数字太少或序列特征不符合要求时不排名。模型可能不在库内，同一分组也可能把不同请求发给不同渠道，排名无法确认实际模型身份。

## 控制台接口

接口只接受控制台登录会话。每个请求使用 `X-Playground-Group` 选择分组，省略时使用账户所属分组。网关对每次请求校验分组权限。请求格式见 [OpenAPI](openapi/api.json)。

- `POST /pg/dubias/challenges` 接收空对象，先加载本地参考库，再返回实际分组、参考库构建时间和三道随机题目。
- 浏览器依次调用 `POST /pg/chat/completions`。每次只发送选定模型、单条用户题目和 `stream=false`。聊天记录、临时 Hook 和工具设置不会随题目提交。请求沿用网关的正常路由、站点策略和消费日志。浏览器遇到请求失败会停止，不自动重试。
- `POST /pg/dubias/analyze` 接收一至三份回答，每份包含 `text` 及对应的 `expected_count`。单份文本最多 16 KiB，请求体最多 64 KiB。返回的 `built_at` 和分组须与本轮题目一致。两个辅助接口均不调用上游、不扣费，不提供外部地址或密钥输入。

## 发布与复验

使用同一提交的后端和网页镜像。分离部署先升级所有提供 `/pg` 的代理节点，再更新网页。回退时先撤下网页入口。无需数据库迁移、额外 Redis 或 Dubias 网络连接。参考库内置于 Go 二进制，浏览器无需下载。每个代理进程首次查询需要可写的临时目录，解压文件约 13 MiB，加载后删除。进程复用内存中的检测器，评分串行执行，等待超过五秒会返回服务不可用。

应用固定使用 [Go SDK v0.4.0](https://github.com/Ikaleio/dubias/tree/sdk/go/v0.4.0/sdk/go) 和 [lmfpd-data 0.0.1798362275455](https://www.npmjs.com/package/lmfpd-data/v/0.0.1798362275455)。参考数据来自 npm 包的 `bundle.json`、`chunks/` 和 `LICENSE`。更新时核对 npm 发布的完整性摘要，成套替换 `pkg/dubias/data/` 并保留许可。加载时校验解压文件的 SHA-256 和模型清单。所有副本应使用同一参考库。

在应用根目录运行以下命令。测试使用合成数字和本地 HTTP 上游，不产生外部费用。

```sh
GOWORK=off GOTOOLCHAIN=go1.26.12 go test -race -count=1 ./pkg/dubias
GOWORK=off GOTOOLCHAIN=go1.26.12 go test -race -count=1 -run 'TestPlaygroundDubias|TestPlaygroundRequiresTheDashboardSession' ./router
(cd web && bun run test src/features/playground)
```
