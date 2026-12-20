# MCP 服务端接入指南

MCP（Model Context Protocol）客户端通过同一个 Streamable HTTP 端点调用网关的两个工具：

| 工具 | 参数 | 用途 |
| --- | --- | --- |
| `web_search` | 必填 `query`，可选 `count`（最多 20） | 搜索网页，每个结果的片段限 400 字符 |
| `web_fetch` | 必填 `url`，可选 `offset`、`max_chars`（1..400000）、`include_links`（默认 `false`） | 获取指定网页的内容，可分范围读取 |

`web_fetch` 只给 `url` 且目标是源码文件时，返回一页大小的范围与代码大纲；大纲每条给出 `line`、`offset`、`len`，用这组 `offset`/`max_chars` 读取单个声明即可。页脚给出继续读取的 `Next` offset。参数默认值写在描述里，响应 schema 不写 JSON Schema 的 `default` 关键字。

客户端将每条 JSON-RPC 2.0 消息发送到 `POST /mcp`，并在每次请求中携带 `Authorization: Bearer <API 密钥>`。请使用本站的 API 密钥。若密钥限制了可用模型，请按需允许 `tools-search` 和 `tools-fetch`；MCP 请求不传 `model`。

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

下例执行网页搜索。要读取网页，请将 `params` 换成 `{"name":"web_fetch","arguments":{"url":"https://example.com/"}}`。从 `result.content` 读取工具结果。

```bash
curl --max-time 60 https://gateway.example.com/mcp \
  -H "Authorization: Bearer $NEW_API_KEY" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-06-18' \
  -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"web_search","arguments":{"query":"BIRD routing daemon configuration","count":5}}}'
```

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

正文仍在 `content[0].text`，调用方不读结构化字段时行为不变。schema 的每个字段都可缺省，`additionalProperties` 为 `true`，所以整页回答、上游原生转发和分页之前的回答都落在同一份 schema 内。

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
