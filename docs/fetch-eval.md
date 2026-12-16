# Fetch 离线评测语料

Fetch 工具（Local Fetch）把网页正文抽成 Markdown。真实站点的版面各不相同，改动抽取规则后只靠单元测试判断「没抽错」，需要一批真实抓取、可离线的页面作为回归基线。

`service/websearch/request/testdata/fetch-eval/` 存放这些页面，`eval_corpus_test.go` 把它们送进真实抽取路径并按 `gold.json` 打分。抓取只做一次，之后完全离线运行，不访问网络。

## 快照格式

一个快照是一个目录，目录名就是快照名：

| 文件 | 内容 |
| --- | --- |
| `meta.json` | 请求的 URL `url`、抓取结束时的 URL `final_url`、状态码 `status`、`content_type`、`content_encoding`、抓取日期 `captured_at`、来源站点 `source`、该页检验什么 `note` |
| `body.raw` | 应答正文的原始字节，压缩过的保持压缩状态 |
| `gold.json` | 期望抽取结果，见下 |

`body.raw` 保存线上真实的压缩字节（gzip、br），回放时由 `readLocalBody` 解压、`decodeLocalHTML` 解码、`extractLocalHTML` 抽取，三步都跑真实实现。抽取器解析相对链接、图片地址和标题站点后缀所用的基准是重定向结束后的 URL，`localRequester.extract` 从 `resp.Request.URL` 取它。`meta.json` 的 `final_url` 记录抓取跳到了哪里；回放的 `RoundTripper` 返回的请求就是请求时的 URL，所以回放里 `resp.Request.URL` 等于 `url`，重定向过的快照在回放中按请求时的 URL 解析相对地址。`final_url` 与 `url` 不同的快照，只在该页相对地址在两种基准下解析结果相同的时候才能作数。

### gold.json

```json
{
  "kind": "content",
  "title": "HTTP caching - HTTP | MDN",
  "must_contain": ["The HTTP cache stores a response associated with a request", "Cache-Control: private"],
  "must_not_contain": ["Skip to main content", "MDN Plus"],
  "structure": {"headings": 20, "fences": 20, "table_rows": 8, "links": 30}
}
```

`kind` 取三种值：

- `content`：源站返回正常页面。按 `must_contain` 计算正文召回率，按 `must_not_contain` 计算噪声泄漏，按 `structure` 检查 Markdown 结构下限，并检查 `title`。
- `http_error`：源站返回非 2xx（例如 403）。抽取必须如实报错并保留状态码 `status`，不能把错误页当正文返回。这一类不看召回率。
- `refused`：源站返回 200，但正文是机器人校验页（例如 Cloudflare Turnstile）。抽取必须报告读不到内容，不能把校验页当页面返回。

`must_not_contain` 里的每一条都必须真的出现在抓下来的源文件里、且不出现在抽取结果里，否则这条断言起不到作用。加词之前先用 `grep` 在解压后的 `body.raw` 里确认它存在。要钉住剪枝，还得再确认一步：它出现在关掉剪枝后的结果里。满足这三点的短语才受 `pruneLocalChrome` 保护；只满足前两点的短语（标题后缀、页脚备案号等）可以留作通用噪声检查，但不能当作剪枝的回归断言。

`structure` 是下限不是精确值：`headings` 统计标题行数，`fences` 统计代码块数，`table_rows` 统计表格行数，`links` 统计链接数，为 0 的项不检查。阈值写在实测值以下，抽取结果变好不会让测试意外失败，变差会。

`known_gap` 记录一个当前确实存在、本仓库不负责修的缺陷。写法固定为「期望值写在顶层，实际值写在 `known_gap.observed` 里」：

```json
{
  "kind": "refused",
  "must_not_contain": ["turnstile", "challenge-platform"],
  "known_gap": {
    "observed": {"kind": "content", "title": "nowsecure.nl", "must_contain": ["NOWSECURE"], "must_not_contain": ["turnstile"]},
    "reason": "200 状态的人机校验页被当成 60 字符的页面返回，修复属于抽取器规则文件的改动"
  }
}
```

- 顶层写的是**期望的正确行为**，不要为了迁就现状把它改掉。
- `known_gap.observed` 写的是**当前实际行为**，测试在有这个字段时按它打分，所以测试今天是绿的。
- 测试日志会同时打印顶层期望「差在哪里」（`desired outcome`），缺陷一直可见，不会被绿测试掩盖。
- 缺陷修复后标记会失效，有两条路径，命中任一条该快照立刻失败：实际行为不再等于 `observed`（提示「不再匹配 known_gap.observed」），或者实际行为已经满足顶层期望（提示「defect is gone」）。第二条专门覆盖「只删掉泄漏文字」的修复：这种修复不会改变 `observed` 里的任何 `must_contain`，只让它在 `must_not_contain` 上继续成立，因此只能靠顶层期望发现。失败后把顶层期望变成唯一期望、删掉 `known_gap` 字段即可。
- `reason` 写清楚缺陷是什么、由哪段代码负责。

## 打分维度

测试按快照逐个打印一行：

```
mdn-http-caching   content   41337 chars  recall 5/5  noise 2/2  title "HTTP caching - HTTP | MDN"  structure 36 headings/39 fences/11 rows/84 links  clean
```

- **正文召回率**（recall）：`must_contain` 命中的条数。用来发现抽出来的正文缺了段落。
- **噪声泄漏**（noise）：`must_not_contain` 里出现在结果中的条数，会逐个列出。这些短语必须来自**当前抽取会剪掉的块**：放在原文里存在、正常抽取结果里没有、把 `pruneLocalChrome` 关掉就会出现的文字，才能钉住剪枝这一步。单纯在原文里存在、正常抽取结果里也没有的短语（例如标题后缀、页脚备案号）只能证明某个其它环节没把它带进来，证明不了剪枝在工作。
- **Markdown 结构**（structure）：标题、代码块、表格行、链接的数量。用来发现代码块的缩进被吃掉、表格被摊平成一段文字、链接丢失。
- **标题**（title）：`extractLocalHTML` 报出的文档标题与 `gold.json` 的 `title` 逐字相等。站点后缀只有在本站域名匹配时才被去掉，所以 `go.dev` 的页面保留 `- The Go Programming Language`，`kubernetes.io` 的页面只留 `概述`。
- **诚实失败**：`http_error` 与 `refused` 两类不看上面四项，只看是否如实报错。

内容类快照还会把整个 fetch 路径与分步调用 `readLocalBody` → `decodeLocalHTML` → `extractLocalHTML` 的结果做比对，两者必须完全一致，保证语料确实覆盖线上那条组合路径。

## 运行

评测用例带 `fetch_eval` 构建标签，普通 `go test ./...` 不会编译它，日常测试保持原速。

```bash
GOWORK=off go test -tags fetch_eval ./service/websearch/request/ -run TestFetchEvalCorpus -v
```

`TestFetchEvalScorer` 用人工构造的输入检查打分规则本身，确认召回、噪声、标题、诚实失败四类判定不会失效；`TestFetchEvalKnownGap` 检查 `known_gap` 的判定：有它时按 `observed` 打分，没有它时按顶层期望打分，缺陷修好后旧标记必然匹配不上，无论修复是改变行为还是只删掉泄漏文字。

## 扩充语料

`testdata/fetch-eval/seeds.json` 列出要抓的页面，一项一个：

```json
{"name": "mdn-http-caching", "url": "https://developer.mozilla.org/en-US/docs/Web/HTTP/Guides/Caching",
 "note": "A documentation page with code fences and a table.", "source": "MDN Web Docs"}
```

`name` 就是快照目录名，由人给定，不从 URL 推导：跳转目标或查询串会把手写的目录名变成一串乱码。

抓取入口只在设置 `FETCH_EVAL_CAPTURE=1` 时才运行：

```bash
FETCH_EVAL_CAPTURE=1 GOWORK=off go test -tags fetch_eval ./service/websearch/request/ -run TestFetchEvalCapture -v
```

它按 Fetch 线上发送的同一组请求头（`Accept`、`Accept-Language`、`Accept-Encoding`、`User-Agent`）抓取，保留压缩后的字节，写入 `body.raw` 与 `meta.json`。已经存在的目录会跳过，重跑不会覆盖已评审过的快照。新抓的目录没有 `gold.json`，还需要人工补上：

1. 临时写一个只读用例，把该快照回放后打印标题、正文和结构计数，或者直接对抓下来的 `body.raw` 解压后比对。
2. 从抽取结果里挑 4～6 条稳定且关键的正文短语写进 `must_contain`，不要挑会随站点改版消失的日期或数字。
3. 从源文件里挑几条确实存在、但属于页眉、侧栏、页脚的短语，确认抽取结果里没有之后写进 `must_not_contain`。
4. `structure` 按实测值往下降一点写。
5. `title` 写抽取器输出的标题；如果这个标题本身不对，先别写 `gold.json` 的 title 去迁就它，而是按缺陷处理。

现有九页种子覆盖下面五类，扩充时按类别补齐，语料保持在十几页、总量几 MB 以内：

- **静态文章页**：博客、发布公告（`go-blog-go1-24`）。检验正文识别与段落切分。
- **带代码和表格的文档页**：MDN、Python、Vue、Kubernetes（`mdn-http-caching`、`python-asyncio-tasks`、`cn-vue-introduction`、`k8s-zh-overview`）。检验代码块缩进、表格结构、长目录与侧栏的裁剪。
- **CJK 页面**：中文文档与新闻站（`cn-vue-introduction`、`k8s-zh-overview`、`jxnews-home`）。检验中文字符不被吞；`jxnews-home` 以 GB2312 返回且请求头不带 charset，检验按页面 meta 标签解码。
- **仓库落地页**：GitHub 一类的 README 加文件列表（`github-golang-go`）。检验 `<article>` 旁的表格不被丢掉。
- **被拒绝或挑战的页面**：返回 403 的站点（`zhihu-question-403`）、Cloudflare 人机校验页（`nowsecure-challenge`）。检验失败是如实报告还是被当成正文。

找候选站点可以用 Tranco 或 Cloudflare Radar 的 TOP 榜单，按上面的类别各挑几页。榜单本身会变，`seeds.json` 里的条目是固定 URL 的一次抓取，站点改版后重新抓一份覆盖对应目录即可。

## 相关规则

抽取规则本身见 `.agents/rules/websearch.md` 的 Antigravity and Local Fetch 一节。本语料只负责发现「抽错了」，修复抽取规则是抽取器规则文件的改动，按阶段分布在 `service/websearch/request/` 下的 `local_chrome.go`（剪枝与隐藏规则）、`local_math.go`（公式）、`local_code.go`（代码块）、`local_roots.go`（正文容器）、`local_markdown.go`（Markdown 输出）与 `local_table.go`（表格）。
