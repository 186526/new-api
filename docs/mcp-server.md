# MCP 服务端接入指南

MCP（Model Context Protocol）客户端通过同一个 Streamable HTTP 端点调用网关的三个工具。

| 工具 | 参数 | 用途 |
| --- | --- | --- |
| `web_search` | 必填 `query`，可选 `count`（最多 20） | 搜索网页，每个结果的片段限 400 字符 |
| `web_fetch` | 必填 `url`，可选 `offset`、`max_chars`（1..400000）、`include_links`（默认 `false`） | 获取指定网页的内容，可分范围读取 |
| `safeguard_classifier` | 必填非空数组 `tool_uses`，可选 `transcript`、`permission_mode`、`guidance` | 评估待执行的工具调用，按调用 ID 返回判定 |

本地抓取器根据扩展名、源码媒体类型、脚本首行的 `#!` 解释器或展示页的语言标记识别源码。完整的单文件展示页直接返回文件名和原文，保留缩进与空行。展示页缺行、折叠、截断或仍在加载时，抓取器只会沿唯一匹配的同站原文件链接补读一次。补读不单独计费，失败时返回原页的可读内容。

只给 `web_fetch` 传入 `url` 时，源码按一页大小返回。抓取器找到声明后会在大纲中列出 `line`、`offset` 和 `len`。读取单个声明时，沿用原始 `url`，把 `offset` 和 `len` 分别传给 `offset` 和 `max_chars`。继续顺序读取时使用页脚的 `Next` 偏移。参数默认值写在描述里，响应 schema 省略 JSON Schema 的 `default` 关键字。

客户端将每条 JSON-RPC 2.0 消息发送到 `POST /mcp`，并在每次请求中携带 `Authorization: Bearer <API 密钥>`。请使用本站的 API 密钥。MCP 请求无需传入 `model`。搜索和抓取需要相应的 `tools-search` 和 `tools-fetch` 权限。分类器需要 `tools-safeguard` 工具权限，管理员还需启用 Safeguard 并配置可用后端。工具列表只说明服务端提供的能力，实际调用会检查密钥权限。

服务端不分配会话 ID。带 `id` 的请求返回 `application/json`。`GET /mcp` 返回 HTTP 405，表示服务端不提供 SSE 事件流。

## 直接发送 JSON-RPC 请求

将 `https://gateway.example.com` 换成你的网关地址，并在当前终端设置 `NEW_API_KEY`。

### 1. 初始化

MCP 服务端使用保留 `initialize` 握手的协议版本。服务端返回客户端提出的受支持版本；如果客户端提出了不受支持的版本，服务端返回 `2025-11-25`。后续请求的 `MCP-Protocol-Version` 请求头使用初始化响应中的 `result.protocolVersion`。下例协商的版本为 `2025-06-18`。

```bash
curl --max-time 60 https://gateway.example.com/mcp \
  -H "Authorization: Bearer $NEW_API_KEY" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1.0"}}}'

# 初始化完成通知不带 id；服务端返回 HTTP 202，响应体为空。
curl --max-time 60 https://gateway.example.com/mcp \
  -H "Authorization: Bearer $NEW_API_KEY" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-06-18' \
  -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
```

### 2. 列出工具

响应中的 `result.tools` 包含工具名和参数定义。

```bash
curl --max-time 60 https://gateway.example.com/mcp \
  -H "Authorization: Bearer $NEW_API_KEY" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-06-18' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

### 3. 调用工具

下例执行网页搜索。搜索结果的 `results` 数组包含标题、网址和摘要。

```bash
curl --max-time 60 https://gateway.example.com/mcp \
  -H "Authorization: Bearer $NEW_API_KEY" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-06-18' \
  -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"web_search","arguments":{"query":"BIRD routing daemon configuration","count":5}}}'
```

读取网页或评估工具调用时，沿用上例的地址和请求头，每次发送下面的一条 JSON 消息。

```json
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"web_fetch","arguments":{"url":"https://example.com/","offset":0,"max_chars":1024,"include_links":true}}}
```

```json
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"safeguard_classifier","arguments":{"tool_uses":[{"id":"call_1","name":"read_file","input":{"path":"notes.txt"}}],"transcript":[{"role":"user","text":"阅读 notes.txt"}],"permission_mode":"default","guidance":"只读取指定文件"}}}
```

分类器接受 Chat、Claude 或简化格式的工具调用。每条对话记录必须有 `role`。返回的 `status`、`backend`、`model`、`elapsed_ms` 分别表示状态、后端、模型和耗时。总体结果见 `flagged`，每项结果见 `verdicts[调用 ID].flagged` 和可选的 `explanation`。分类器只评估传入的调用。

## 结构化结果与错误

协议版本 `2025-06-18` 起，`tools/list` 为每个工具带 `outputSchema`，`tools/call` 的成功结果在 `content` 之外带 `structuredContent`：

```json
{
  "structuredContent": {
    "final_url": "https://example.com/redirected",
    "title": "A page",
    "truncated": true,
    "total_chars": 128450,
    "next_offset": 24000,
    "outline": [{ "kind": "heading", "name": "Installation", "offset": 2640 }]
  }
}
```

网页正文在 `content[0].text`，抓取的结构化字段是页面和分页信息，字段可缺省。搜索和分类结果也可以从文本字段读取。

请求未带 `MCP-Protocol-Version` 或带了更早的版本时，服务端按 `2025-03-26` 回答，不输出上述两个字段。

调用失败的结果是 `isError: true`，正文为机器可读的错误对象：

```json
{ "ok": false, "error": { "code": "bad_response_status_code", "message": "websearch: fetch https://example.com/missing answered 404", "status_code": 404 } }
```

错误对象不写 `retryable`：目标站返回的状态码本身就是答案，换个渠道重试并不能让它存在。被目标站拦截的页面同样以 `isError: true` 返回，正文说明拦截原因；搜索没有结果与页面没有正文时，结果保持空 `content` 的 `isError: true`。

## 配置 MCP 客户端

在启动客户端的终端中设置 `NEW_API_KEY`，并将示例 URL 换成你本站的完整 `/mcp` 地址。

### Kimi Code

将入口合并到 `~/.kimi-code/mcp.json` 的 `mcpServers` 中。启动新会话后，用 `/mcp` 查看连接状态。参见 [Kimi Code 配置文档](https://www.kimi.com/code/docs/en/kimi-code-cli/customization/mcp.html)。

```json
{
  "mcpServers": {
    "new-api-web": {
      "url": "https://gateway.example.com/mcp",
      "bearerTokenEnvVar": "NEW_API_KEY"
    }
  }
}
```

### Claude Code

将 `NEW_API_KEY` 导出到环境变量后，运行 `claude mcp add` 添加服务器。单引号让配置只保存 `${NEW_API_KEY}` 引用，Claude Code 在连接时读取密钥。参见 [Claude Code 的环境变量说明](https://code.claude.com/docs/en/mcp#environment-variable-expansion-in-mcpjson)。

```bash
claude mcp add --transport http new-api-web https://gateway.example.com/mcp \
  --header 'Authorization: Bearer ${NEW_API_KEY}'
```

### Codex

在 `~/.codex/config.toml` 中加入服务器配置。参见 [Codex 配置文档](https://developers.openai.com/codex/mcp#configure-with-configtoml)。

```toml
[mcp_servers.new-api-web]
url = "https://gateway.example.com/mcp"
bearer_token_env_var = "NEW_API_KEY"
```
