# FeverBridge 当前架构设计与会话交接文档

> 目的：用于后续新开 ChatGPT 会话时，快速恢复 FeverBridge 的完整技术上下文，并结合 GitHub 当前代码继续优化。
>
> 文档基线日期：2026-08-14  
> GitHub：`nameN0tNULL/fever-bridge`  
> 本文核对的 `main` commit：`401d98a4068216de7e154b2bdc8af39e6262b0de`  
> 生产地址：`https://fever-bridge.onrender.com`  
> 部署：Render Free Web Service  
> 持久化：Aiven PostgreSQL（1 GB 免费层，当前作为权威配置/状态存储）  
> 主翻译：Gemini standard `generateContent` API  
> 默认模型：`gemini-3.1-flash-lite`  
> 默认全文引擎：`morss-lite`

---

## 0. 给下一次会话的使用说明

如果这是一个新的 ChatGPT 会话，建议先做以下动作：

1. 先完整阅读本文。
2. 然后检查 GitHub 仓库 `nameN0tNULL/fever-bridge` 当前 `main`。
3. 比较当前 `main` commit 与本文基线 `401d98a...` 是否一致。
4. 如果代码已经变化，以 GitHub 最新代码为准，并只把本文当设计历史/背景。
5. 不要只依据 `README.md`。当前 README 在本文基线时已经部分落后于代码，例如仍描述 database-free 架构和旧 Gemini 2.5 模型。
6. 不要要求用户把任何 token、API key、数据库 URI 或密码粘贴到聊天里。密钥只应配置在 Render / Cloudflare / Aiven 等服务端环境变量中。

### 推荐的新会话开场提示词

```text
请先读取我上传的 FEVERBRIDGE_ARCHITECTURE_HANDOFF.md，
然后检查 GitHub 仓库 nameN0tNULL/fever-bridge 当前 main 分支。

以 GitHub 最新代码为最终事实来源，比较 handoff 文档的基线 commit：
401d98a4068216de7e154b2bdc8af39e6262b0de

先告诉我：
1. 当前 main 相比 handoff 有哪些变化；
2. 当前生产架构；
3. 已知技术债和风险；
4. 最值得优先优化的 3~5 项。

不要让我粘贴任何 secret。需要修改时直接通过 GitHub 完成，并跑 CI / production smoke 验证。
```

---

# 1. 项目目标

FeverBridge 是一个小型、私有、低成本的 RSS + Fever API 聚合和加工服务。

核心目标：

- 为多个 RSS / Atom / 网站源提供一个统一的私有 Fever API。
- 为不支持 Fever 的客户端提供私有 RSS 2.0 输出。
- 对允许抓取正文的站点进行全文提取。
- 对英文全文源进行中英文对照加工。
- 支持特殊站点 / 特殊来源通过 source plugin 实现。
- 在 Render Free 上运行。
- 使用 Aiven 免费 PostgreSQL 持久化轻量状态，但避免把 1 GB 空间用在长正文上。
- 尽量只使用免费服务。
- 所有敏感接口必须先认证，再发生上游请求。

非目标：

- 不做完整 Tiny Tiny RSS / FreshRSS 替代品。
- 不做通用爬虫平台。
- 不运行 Chromium / Playwright。
- 不尝试绕过付费墙、登录、反爬权限或版权限制。
- PostgreSQL 不作为文章正文仓库。
- 当前不保证高可用、多实例或分布式任务一致性。

---

# 2. 当前整体架构

```text
                         ┌──────────────────────────────┐
                         │       RSS / Fever Client     │
                         └──────────────┬───────────────┘
                                        │
                  ┌─────────────────────┴─────────────────────┐
                  │            Render: FeverBridge             │
                  │                 Go 1.23                    │
                  │                                             │
                  │  /admin/     Admin CRUD + Probe            │
                  │  /fever/     Fever API                     │
                  │  /rss/...    Private RSS                   │
                  │  /healthz    Persistence/DB health         │
                  └───────┬────────────┬─────────────┬─────────┘
                          │            │             │
                 ┌────────▼───┐ ┌──────▼──────┐ ┌───▼──────────────┐
                 │ Source      │ │ Fulltext    │ │ Translation      │
                 │ Plugins     │ │ Plugins     │ │ Pipeline         │
                 │             │ │ morss-lite  │ │ Gemini primary   │
                 └──────┬──────┘ └──────┬──────┘ │ CF/Azure fallback│
                        │               │        └────────┬─────────┘
                        └───────┬───────┘                 │
                                │                         │
                         ┌──────▼─────────────────────────▼─────┐
                         │       Render process memory          │
                         │ RSS/XML cache, fulltext, translations│
                         │ processed feed, source job state     │
                         └──────────────────┬───────────────────┘
                                            │ metadata/status only
                                   ┌────────▼────────┐
                                   │ Aiven PostgreSQL│
                                   │ sources         │
                                   │ source_state    │
                                   │ feed_items      │
                                   │ item_state      │
                                   └─────────────────┘
```

外部数据源包括：

- 普通 RSS / Atom。
- 普通网站文章页。
- GDELT DOC 2.0。
- Google News RSS。
- TechCrunch。
- Hacker News / YC News 外链文章。
- Zaobao 公共 realtime 页面。
- Gemini API。
- 可选 Cloudflare Translator Worker。
- 可选 Azure Translator。

---

# 3. 当前代码结构

核心目录：

```text
cmd/server/main.go
config/sources.yaml
render.yaml

docs/
  fulltext.md
  postgresql.md

internal/
  admin/
    handler.go
    ui.go

  app/
    app.go
    processing.go
    processing_test.go

  catalog/
    catalog.go

  config/
    config.go

  database/
    store.go
    maintenance.go
    store_test.go

  feed/
    feed.go
    feed_test.go

  fetch/
    fetch.go

  fulltext/
    fulltext.go
    fulltext_test.go

  githubconfig/
    store.go

  sourceplugins/
    plugin.go
    reuterschina/
    reutersradar/
    techcrunch/
    ycnews/
    zaobaorealtime/

  translation/
    gemini.go
    batcher.go
    translation.go
    *_test.go

deploy/
  cloudflare-translator/

.github/workflows/
  ci.yml
  gemini-production-smoke.yml
  reuters-radar.yml
  techcrunch-smoke.yml
  ycombinator-news-smoke.yml
  zaobao-smoke.yml
```

主要依赖保持很少：

```text
github.com/jackc/pgx/v5 v5.7.6
golang.org/x/net v0.39.0
```

`pgx` 用于 PostgreSQL；`x/net/html` 用于 DOM 全文解析。

---

# 4. 启动过程与配置权威顺序

入口：`cmd/server/main.go`

启动过程大致如下：

```text
1. 读取 config/sources.yaml
       ↓
2. 如果 GitHub persistence 配置可用
   尝试读取 GitHub 最新 sources.yaml
       ↓
3. 如果 DATABASE_URL 存在
   连接 PostgreSQL
       ↓
4. migrate schema
       ↓
5. RecoverInterrupted()
   把上次因 Render 重启中断的 processing → failed/retry
       ↓
6. Prune()
       ↓
7. 如果 PostgreSQL sources 为空
   用 YAML/GitHub 配置 seed 一次
       ↓
8. PostgreSQL sources 变成 authoritative config
       ↓
9. 创建 app.Server
       ↓
10. admin.Handler 包住 app.Handler
       ↓
11. ListenAndServe
```

## 4.1 Catalog 的持久化优先级

`internal/catalog/catalog.go`：

```text
PostgreSQL configured
    → PostgreSQL authoritative

否则 GitHub persistence configured
    → GitHub config persistence

否则
    → 只读 memory/deployed config
```

数据库启用后：

- Admin 新增 / 修改 / 删除 source 直接写 PostgreSQL。
- 不需要 GitHub commit。
- 不需要 Render redeploy。
- Catalog 内存配置立即更新。

GitHub persistence 目前保留作为：

- 数据库启用前的 migration seed。
- DATABASE_URL 未配置时的 fallback。

---

# 5. Source 配置模型

`internal/config/config.go`：

```go
type Source struct {
    ID        string
    Title     string
    URL       string
    Group     string
    FullText  bool
    Selector  string
    Plugin    string
    Bilingual bool
}
```

语义：

- `ID`：稳定源 ID，也是私有 RSS 文件名的一部分。
- `Title`：显示名。
- `URL`：RSS/Atom 地址，或 source plugin 的 canonical URL。
- `Group`：Fever group。
- `FullText`：是否需要全文。
- `Selector`：全文 selector 预留字段。
- `Plugin`：source plugin ID，空字符串表示普通 feed。
- `Bilingual`：是否执行英文→中文双语处理。

当前 `config/sources.yaml` 共有 7 个源：

| ID | 类型 | FullText | Bilingual | Plugin |
|---|---|---:|---:|---|
| `cn-nytimes` | 普通 RSS | true | false | - |
| `cnbeta` | 普通 RSS | false | false | - |
| `go-blog` | Atom | false | false | - |
| `reuters-china` | Reuters Radar | false | true | `reuters-radar` |
| `techcrunch` | TechCrunch | true | true | `techcrunch-fulltext` |
| `ycombinator-news` | HN RSS | true | true | `yc-news-fulltext` |
| `zaobao` | Zaobao realtime | true | false | `zaobao-realtime` |

注意：数据库启用后，生产 source 配置以 PostgreSQL 为准，仓库的 YAML 只是 seed/fallback，因此未来可能与生产实际配置产生差异。

---

# 6. HTTP 接口

## 6.1 `/healthz`

由 `cmd/server/main.go` 外层 handler 实际接管。

返回安全 JSON，例如：

```json
{
  "status": "ok",
  "persistence": "postgresql",
  "database_ok": true,
  "database": {
    "database_bytes": 8443583,
    "sources": 7,
    "feed_items": 74,
    "item_states": 0
  }
}
```

不会输出：

- DATABASE_URL
- host
- username
- password
- Aiven token

最后一次已记录的生产验证快照约为：

```text
database_bytes ≈ 8.44 MB
sources = 7
feed_items = 74
item_states = 0
```

这是 2026-08-14 的验证快照，不应当被当作永久当前值。

## 6.2 `/admin/`

HTTP Basic Auth：

```text
ADMIN_USERNAME
ADMIN_PASSWORD
```

真正生效的外层实现是 `internal/admin/handler.go`。

支持：

```text
GET    /admin/
GET    /admin/app.js
GET    /admin/api/sources
GET    /admin/api/plugins
POST   /admin/api/probe
POST   /admin/api/sources
PUT    /admin/api/sources/<id>
DELETE /admin/api/sources/<id>
```

数据库模式下 CRUD 直接修改 PostgreSQL。

`GET /admin/api/sources` 还会把 `source_state` 一并返回，用于显示 idle/processing/ready/failed 等状态。

## 6.3 `/fever/`

Fever API endpoint：

```text
https://fever-bridge.onrender.com/fever/
```

认证规则：

```text
api_key = md5(FEVER_USERNAME + ":" + FEVER_PASSWORD)
```

目前支持：

- `api_version = 3`
- `feeds`
- `groups`
- `feeds_groups`
- `items`
- `since_id`
- `max_id`
- `with_ids`
- `unread_item_ids`（接口存在，但当前仍返回空）
- `saved_item_ids`（接口存在，但当前仍返回空）

默认非 `with_ids` 查询最多返回 50 个 item。

正在加工、尚未 READY 的 fulltext/bilingual source 会暂时从 `?items` 里跳过，避免一个慢源阻塞整个 Fever 同步。

## 6.4 `/rss/<RSS_TOKEN>/<source>.xml`

例如：

```text
/rss/<RSS_TOKEN>/techcrunch.xml
/rss/<RSS_TOKEN>/ycombinator-news.xml
/rss/<RSS_TOKEN>/zaobao.xml
```

Token 不匹配时返回 404，而不是 401/403，尽量不暴露 endpoint 存在性。

---

# 7. Feed 解析与稳定 ID

实现：`internal/feed/feed.go`

支持：

- RSS 2.0 风格 feed。
- Atom。
- 常见 RSS `content:encoded` / `description`。
- Atom `content` / `summary`。

Feed ID：

```text
SHA256("feed:" + sourceID)
取前 32 位并限制为正 int32 区间
```

Group ID：

```text
StableFeedID("group:" + group)
```

Item ID：

```text
(timestamp << 20) | 20-bit hash(sourceID + GUID)
```

并限制在 JavaScript safe integer 范围。

重要设计：

- 日期解析失败不会用 `time.Now()`。
- 会回退到 `Unix(1)`。
- 这样 Render 重启后不会因为“当前时间变化”导致同一文章生成不同 ID。

---

# 8. 上游 Fetcher 与 SSRF 防护

实现：`internal/fetch/fetch.go`

默认参数：

```text
HTTP total timeout: 15s
TLS handshake: 8s
response header timeout: 10s
redirect limit: 5
max body: 4 MiB
```

User-Agent：

```text
FeverBridge/0.1 (+https://github.com/nameN0tNULL/fever-bridge)
```

SSRF 防护：

- 只允许 http/https。
- 阻止 localhost。
- DNS 解析后拒绝 loopback/private/unspecified/multicast/link-local/reserved 等地址。
- redirect 后重新执行 URL 检查。
- safeDialer 直接连接已检查后的 IP。

### 已知安全技术债

当前 Transport 仍然使用：

```go
Proxy: http.ProxyFromEnvironment
```

这是一个值得优先处理的风险点。代理路径可能绕开原本基于 `safeDialer` 的直连安全假设。对于这个私有服务更合理的方案通常是：

```go
Proxy: nil
```

并增加代理环境变量相关 SSRF 回归测试。

---

# 9. 上游内存 Cache

`internal/app/app.go::cachedGet()`

设计：

```text
key = exact upstream URL
TTL = 5 minutes
body stored in Render memory
rough max map size = 128 entries
```

当 map > 128 时，只清理已过期项；它不是严格 LRU，也不是严格 128 上限。

缓存内容不会写 PostgreSQL。

---

# 10. Source Plugin 架构

接口：`internal/sourceplugins/plugin.go`

```go
type Plugin interface {
    ID() string
    Load(ctx context.Context, src config.Source, fetcher Fetcher) (feed.Parsed, error)
}
```

注册：

```go
sourceplugins.Register(plugin)
```

Source plugin 的重要安全原则：

> plugin 自己负责决定允许抓取什么。App 不会在 plugin 返回后再根据文章 URL 做隐式全文抓取。

因此：

```text
src.Plugin != ""
```

时，plugin 必须自己实现合法的正文策略。

---

# 11. 当前 Source Plugins

## 11.1 `reuters-radar`

目录：`internal/sourceplugins/reutersradar/`

目的：

- 提供 Reuters China 信息雷达。
- 不抓 Reuters 公共文章正文。
- 不镜像 Reuters full text。

Provider：

```text
GDELT DOC 2.0
+
Google News RSS fallback
```

两者并发请求。

GDELT 查询范围：

```text
domain:reuters.com
China / Beijing / Shanghai / Shenzhen / Taiwan / Hong Kong /
Xi Jinping / yuan / Chinese economy / trade / semiconductor...
timespan=24h
maxrecords=75
```

合并逻辑：

- headline-first dedupe。
- GDELT 优先于 Google News，因为 GDELT 通常有直接 publisher URL。
- 最新最多 30 条。

内容只包含：

- 标题。
- discovery provider。
- 时间。
- source link。
- “不是 Reuters 正文镜像”的提示。

`bilingual: true` 时翻译的是这些 metadata/title-like 内容，不是 Reuters article body。

## 11.2 `reuters-china`

这是另一个可选 plugin：

```text
reuters-china
```

它要求：

```text
REUTERS_CHINA_AUTHORIZED_FEED_URL
```

仅用于用户拥有 Reuters 授权 feed/API export 的情况。

如果没有授权 URL，明确报错，不会退回抓取 reuters.com 正文。

## 11.3 `techcrunch-fulltext`

目录：`internal/sourceplugins/techcrunch/`

行为：

```text
TechCrunch official RSS
       ↓
只保留最新 4 条
       ↓
最多 4 worker 抓文章页
       ↓
morss-lite 提取正文
       ↓
至少约 1200 rune 才认为是 full text
       ↓
App translation pipeline
```

如果选中的文章一篇全文都没有成功，会让整个 source job 失败，而不是假装成功。

只允许 TechCrunch host 的 article URL。

## 11.4 `yc-news-fulltext`

目录：`internal/sourceplugins/ycnews/`

行为：

```text
https://news.ycombinator.com/rss
       ↓
最多最新 8 条
       ↓
如果文章 URL 不是 news.ycombinator.com
       ↓
最多 6 worker 并发抓外链
       ↓
morss-lite
       ↓
Gemini 双语
```

HN 本身的讨论页不会作为文章正文抓取。

不同外链域可能有失败，单篇失败时保留 feed 原始内容，不必让全部条目失败。

## 11.5 `zaobao-realtime`

目录：`internal/sourceplugins/zaobaorealtime/`

目的：替代不稳定/403 的公共 RSSHub `zaobao/realtime/...` 依赖，直接从 Zaobao 公共 realtime 页面生成 feed。

支持 section：

```text
china
singapore
world
finance / zfinance
```

行为：

```text
/realtime/<section>/
       ↓
解析 story 链接
       ↓
最多 30 条
       ↓
从 story URL 推导日期
       ↓
FullText=false → metadata only，不抓文章
FullText=true  → 最多 6 worker 抓文章
       ↓
JSON-LD 取 headline/datePublished
       ↓
定位 articleBody/article-body
       ↓
morss-lite 二次清洗
```

单篇失败退化为标题+链接，不让全部 feed 失败。

不绕过登录、付费墙或权限控制。

---

# 12. Fulltext 插件架构

实现：`internal/fulltext/fulltext.go`

当前已经从旧 regex `<article>/<main>/<body>` 提取器重构为插件体系。

接口：

```go
type Extractor interface {
    ID() string
    Extract(raw []byte, pageURL, selector string) (string, error)
}
```

注册：

```go
fulltext.Register(...)
```

当前默认：

```text
morss-lite
```

全局环境变量：

```text
FULLTEXT_PLUGIN=morss-lite
```

兼容入口：

```go
fulltext.Extract(raw, pageURL)
```

因此 TechCrunch / YC / Zaobao 等原有代码不需要全部重写。

---

# 13. `morss-lite` 全文算法

`morss-lite` 不是把 `pictuga/morss` 源码翻译成 Go。

原因：morss 是 AGPL-3.0-or-later。为避免直接复制 AGPL 源码带来的许可证义务，当前实现只借鉴公开算法思路，Go 代码独立实现。

主要流程：

```text
HTML
 ↓
x/net/html DOM parse
 ↓
一次 post-order measure
  visible text units
  link text units
  image count
  element count
 ↓
节点 ownScore
  semantic tag bonus
  class/id/role/itemprop hint
  text-size bonus
  link-density penalty
 ↓
分数向 3~4 层祖先传播
 ↓
最高分候选
 ↓
必要时取 top-2 的近距离公共祖先
 ↓
semantic <article>/<main> fallback
 ↓
clone candidate
 ↓
安全清洗
 ↓
再次 measure
 ↓
最终质量门槛
```

## 13.1 Unicode / CJK

英文按 word-like unit 计算。

中文/日文/韩文：

```text
Han / Hiragana / Katakana / Hangul
```

按字符单位计数，避免中文没有空格导致正文评分过低。

## 13.2 正/负提示

正面 hint 示例：

```text
article
content
entry
post
story
editorial
main
body
text
reader
```

负面 hint 示例：

```text
comment
footer
sidebar
share
social
promo
related
recommend
advert
banner
nav
menu
cookie
modal
popup
subscribe
widget
```

## 13.3 最终质量门槛

最终 candidate 默认要求：

```text
units >= 45
link density <= 0.35
non-link units 至少达到 minUnits/2
```

这会主动拒绝菜单、推荐列表、link farm 和很短的非正文块。

## 13.4 HTML 清洗

直接删除：

```text
head
script
style
iframe
object
embed
link
meta
noscript
template
form
input
textarea
button
select
option
canvas
svg
nav
aside
footer
```

只保留少量 attribute：

```text
href
src
title
alt
width
height
```

拒绝 URL scheme：

```text
javascript:
data:
vbscript:
```

相对 href/src 会转为绝对地址。

`img[data-src]` 在没有 src 时会提升为 src。

---

# 14. Fulltext Selector 支持与当前缺口

`morss-lite` 引擎内部已经支持简单 selector：

```text
#id
.class
tag
tag.class
[attr=value]
tag[attr=value]
```

并且如果 selector：

- 不支持；
- 找不到；
- 找到了但候选明显不像正文；

会自动退回评分提取。

### 但当前有一个非常明确的未完成点

`Source.Selector` 已经存在，`morss-lite` 也支持 selector，但 `internal/app/processing.go::fillFullText()` 目前仍调用：

```go
fulltext.Extract(data, finalURL)
```

没有把 `src.Selector` 传进去。

`prepareContent()` 也一样。

因此当前 selector 字段在 generic source 路径上实际上没有真正生效。

这是后续非常适合优先修的一个小而明确的优化：

```text
fillFullText(ctx, src, items)
       ↓
fulltext.ExtractSelector(data, finalURL, src.Selector)
```

同时需要考虑 source plugin 是否自己消费 selector。

---

# 15. 异步 Source Processing Job

实现：`internal/app/processing.go`

凡是：

```text
FullText=true
或
Bilingual=true
```

都进入 source-level async job。

状态：

```text
idle
processing
ready
failed
```

关键参数：

```text
processedSourceTTL = 10 minutes
jobRetryDelay      = 20 seconds
jobTimeout         = 12 minutes
fullTextWorkers    = 6
fallbackWorkers    = 3
```

## 15.1 Job key

不是只按 source ID。

当前 fingerprint：

```text
ID
URL
Plugin
Selector
FullText
Bilingual
```

再取 SHA-256 前 8 bytes。

目的：Admin 修改 source 配置以后，即使 ID 不变，也不会继续返回旧配置的 READY 内存结果。

## 15.2 第一次访问

```text
RSS request
   ↓
没有 memory job
   ↓
state=processing
   ↓
后台 goroutine 开始加工
   ↓
立即返回合法 RSS：FeverBridge 正在加工
```

Response：

```text
HTTP 200
Cache-Control: no-store
Retry-After: 15
```

失败状态：

```text
FeverBridge 加工失败
Retry-After: 20
```

错误文本会做安全截断，最多约 600 rune，避免把长 provider response 全部暴露给客户端。

## 15.3 stale-while-revalidate

一旦曾经 READY：

```text
readyUntil 内
    → 直接返回

readyUntil 过期
    → 仍返回上一版 READY
    → 后台 refresh
```

如果 refresh 失败：

- 旧 READY 继续可读。
- 20 秒后再尝试刷新。

## 15.4 Render 重启

全文和译文不存 PostgreSQL，所以重启后：

```text
DB 记得 source 上次成功
但 memory body 丢失
       ↓
首次请求重新加工
```

数据库中的 `ready` 只表示历史上最近一次加工成功，不表示正文可以从 DB 恢复。

---

# 16. Fulltext generic processing

普通 source：

```text
Plugin == ""
FullText == true
```

处理路径：

```text
feed.Parse()
  ↓
最多 6 worker
  ↓
GET 每篇 item.URL
  ↓
fulltext.Extract()
  ↓
只有成功得到非空正文才替换 feed 原始 Content
```

所以 fulltext extractor 失败时不会把已有 feed content 清空。

---

# 17. 翻译总体架构

当前 translation 目标是：

```text
English full text
      ↓
Gemini batch translation
      ↓
Chinese HTML
      ↓
BilingualHTML(Chinese, original English HTML)
```

最终结构：

```html
<div class="feverbridge-bilingual">
  <section lang="zh-CN">
    <h3>中文</h3>
    ...
  </section>
  <hr>
  <section lang="en">
    <h3>English</h3>
    ...original full HTML...
  </section>
</div>
```

原英文 HTML 保持在 Render 内存，不发给 Gemini 作为 HTML；Gemini 收到的是清理后的 plain text。

---

# 18. 英文检测

`translation.LooksEnglishHTML()`：

- 先 HTML → plain text。
- 统计 Latin letters。
- 统计 Han characters。

当前规则：

```text
Latin < 24 → 不翻译
否则 Latin >= Han * 2 → 视为英文
```

它是启发式检测，不是完整语言识别库。

优点：轻量、免费、无额外外部请求。

风险：

- 中英混合内容可能误判。
- 其他拉丁语系也可能被当成英文。

---

# 19. Gemini 主翻译器

实现：`internal/translation/gemini.go`

默认：

```text
GEMINI_MODEL=gemini-3.1-flash-lite
```

API：标准 `generateContent`，不是 Google 独立 Batch API。

认证：

```text
x-goog-api-key: GEMINI_API_KEY
```

## 19.1 文档与 chunk

每篇文章：

```text
HTML
 ↓
plain text
 ↓
最多约 8000 rune / chunk
```

chunk ID：

```text
<document-id>::0000
<document-id>::0001
...
```

## 19.2 Pack

每个 Gemini request 大约控制在：

```text
geminiPackRunes = 28000
maxOutputTokens = 65536
```

目的是避免一个超大 source 依赖单次巨大输出。

## 19.3 Structured Output

Gemini 被要求返回：

```json
{
  "translations": [
    {
      "id": "...",
      "translated": "..."
    }
  ]
}
```

代码会验证：

- output ID 必须属于请求 ID。
- translated 不能为空。
- 所有预期 chunk 必须返回。

缺 chunk 会直接判定 incomplete，而不是静默接受。

## 19.4 Gemini 3 参数

当前使用：

```text
thinkingLevel = minimal
```

避免把大量 token / 延迟用在翻译任务的模型思考上。

---

# 20. Translation BatchCoordinator

实现：`internal/translation/batcher.go`

最初设计是多个 source 在 2 秒内合并，但后来遇到了 head-of-line blocking：一个很长的 TechCrunch source 会把短 Reuters source 一起卡住。

当前设计改为：

> 2 秒窗口只做 burst coalescing / bounded scheduling；每个 source 仍独立完成。

参数：

```text
aggregation window = 2 seconds
source workers      = 3
document workers    = 2
```

流程：

```text
Source A ─┐
Source B ─┼─ 2 sec collection window
Source C ─┘
           ↓
      每个 source 独立 executeRequest()
           ↓
      global sourceSlots = 3
```

对于一个 source：

```text
总 plain text <= 28000 rune
    → true multi-document Gemini request

总量 > 28000 rune
    → 最多 2 document worker
    → 每篇文章再走 Gemini 自己 chunk/pack
```

因此：

- 防止 API request 风暴。
- 又避免短 source 被长 source 的完整 batch 阻塞。

---

# 21. Gemini transient error 重试

针对：

```text
408
429
5xx
```

执行带 jitter 的指数退避：

```text
1s
2s
4s
8s
16s
32s
60s
```

每次额外随机最多约 500 ms jitter。

这也是采用 async source job 的主要价值：

- 客户端不用一直等住 HTTP。
- Provider 暂时 high demand 时可以后台慢慢重试。

每个 Gemini HTTP client 单请求 timeout：

```text
90 seconds
```

整个 source job 最长：

```text
12 minutes
```

---

# 22. 翻译 fallback 链

App 中顺序：

```text
Gemini
   ↓ missing/failed docs only
translation.FromEnv()
```

`translation.FromEnv()` 当前按以下顺序构造：

```text
Cloudflare Webhook
    ↓
Azure Translator
```

所以完整逻辑为：

```text
Gemini
 → Cloudflare Worker
 → Azure Translator
```

注意：fallback 只处理 Gemini 没有成功返回的 document，不会重复翻译已成功文档。

---

# 23. Cloudflare Translator

目录：

```text
deploy/cloudflare-translator/
```

Render 环境变量：

```text
TRANSLATION_WEBHOOK_URL
TRANSLATION_WEBHOOK_TOKEN
```

Worker 自己曾使用 Workers AI 模型，并且实际生产中遇到过 Cloudflare 每日 free neurons 配额耗尽。

FeverBridge 对这类“每日额度耗尽”错误有本机熔断：

```text
blockedUntil ≈ 1 hour
```

识别关键字包括：

```text
daily free allocation
10,000 neurons
4006
3036
```

目的是不要同一轮对几十篇文章重复撞已经确定的 quota failure。

---

# 24. Azure Translator fallback

环境变量：

```text
AZURE_TRANSLATOR_KEY
AZURE_TRANSLATOR_REGION
AZURE_TRANSLATOR_ENDPOINT
```

默认 endpoint：

```text
https://api.cognitive.microsofttranslator.com
```

处理：

- HTML → plain text。
- 约 4500 rune chunk。
- en → zh-Hans 映射。
- 输出转回 `<p>` HTML。

Azure / Cloudflare fallback 各自有内存 translation cache：

```text
TTL = 12 hours
max ≈ 512 entries
```

超过上限时会清除过期项；仍过大则直接重置 map。

---

# 25. PostgreSQL 设计原则

关键约束：Aiven 免费数据库只有约 1 GB 级别空间，因此 PostgreSQL 必须只做轻量持久化。

硬规则：数据库 **不存**：

```text
article HTML
article plain text
translated HTML
translated plain text
RSS/Atom raw XML
images
attachments
model prompts
model responses
binary blobs
```

数据库只存：

```text
source config
source processing metadata
bounded article identity/index metadata
Fever read/saved flags
```

---

# 26. PostgreSQL 连接池

实现：`internal/database/store.go`

```text
MaxOpenConns    = 4
MaxIdleConns    = 2
ConnMaxIdleTime = 5 minutes
ConnMaxLifetime = 30 minutes
```

这是故意为免费 PostgreSQL 服务做的小连接池。

---

# 27. PostgreSQL 表结构

## 27.1 `sources`

作用：source authoritative configuration。

主要列：

```text
id VARCHAR(64) PK
title VARCHAR(512)
url VARCHAR(2048)
group_name VARCHAR(128)
full_text BOOLEAN
selector VARCHAR(512)
plugin VARCHAR(128)
bilingual BOOLEAN
enabled BOOLEAN
created_at
updated_at
```

删除 source 时其他表通过 FK cascade 清理。

## 27.2 `source_state`

作用：持久化最近一次 source job 状态。

```text
source_id PK/FK
state: idle|processing|ready|failed
site_url
last_started_at
last_success_at
last_failure_at
retry_at
ready_until
last_error VARCHAR(1000)
item_count
updated_at
```

重要：

```text
ready != body persisted
```

`ready` 只是运行历史状态。

## 27.3 `feed_items`

轻量 article index：

```text
source_id
item_id
feed_id
url
title
published_at
content_hash CHAR(64)
content_bytes
fulltext_state
translation_state
first_seen_at
last_seen_at
```

主键：

```text
(source_id, item_id)
```

明确不存在：

```text
content_html
guid
author
```

migration 还会主动：

```sql
DROP COLUMN IF EXISTS content_html;
DROP COLUMN IF EXISTS guid;
DROP COLUMN IF EXISTS author;
```

这是为了避免旧设计留下大字段。

`content_hash` 是最终 `it.Content` 的 SHA-256。

`content_bytes` 只记正文/双语内容的字节数，不保存内容本身。

## 27.4 `item_state`

```text
source_id
item_id
is_read
is_saved
updated_at
```

当前已经有：

```go
SetItemState(...)
```

但是 Fever API 还没有真正接入 read/save 写操作，因此生产 `item_states` 目前可能仍为 0。

---

# 28. PostgreSQL 数据删除策略

当前常量：

```text
itemRetentionDays      = 14
maxItemsPerSource      = 120
readStateRetentionDays = 90
maxStoredError         = 1000
```

普通 `feed_items`：

```text
最多保留 14 天
并且
每个 source 最多保留 120 条
```

收藏 `is_saved=true` 的 item metadata 不受普通 prune 影响。

普通非收藏 `item_state`：

```text
90 天后清理
```

Prune 发生：

- 启动时全局一次。
- SaveProcessedSource 时针对当前 source 再执行限制。

### 长期容量风险

saved item 是目前唯一明确“可无限增长”的轻量数据路径。

如果未来大量长期收藏，应考虑：

- saved item 数量告警；
- 手工清理工具；
- 或设一个非常高但有限的 saved metadata cap。

---

# 29. PostgreSQL 重启恢复

`RecoverInterrupted()`：

服务启动时：

```text
source_state.state = processing
       ↓
改成 failed
retry_at = NOW()
last_failure_at = NOW()
```

错误：

```text
processing interrupted by application restart
```

目的：Render 重启后不留下永久 processing 状态。

---

# 30. 数据库可观测性

`database.Stats()` 使用：

```sql
pg_database_size(current_database())
pg_total_relation_size(...)
COUNT(*)
```

会得到：

```text
database bytes
sources table bytes
source_state bytes
feed_items bytes
item_state bytes
row counts
```

启动时会日志输出：

```text
database storage bytes=... sources=... feed_items=... item_states=...
```

生产 `/healthz` 也会暴露非敏感 stats。

---

# 31. RSS “加工中”交互

对于 FullText / Bilingual source：

第一次访问不是长时间阻塞 HTTP。

返回合法 RSS 2.0：

```text
Channel title: <source> · 加工中
Item title: FeverBridge 正在加工
```

双语 source 提示：

```text
正在抓取全文并生成中文翻译，请稍后刷新。
```

失败会变为：

```text
<source> · 加工失败，等待重试
FeverBridge 加工失败
```

这比 HTTP 202 更兼容传统 RSS client。

---

# 32. Fever 与 processing 的交互

Fever 协议没有标准 `processing` state。

所以当前策略：

```text
source processing
    → 不返回这个 source 的 items
    → 其他 READY source 继续正常同步
```

当 READY 后，再自然出现在 `?items` 中。

这样避免 TechCrunch/Gemini 慢任务造成整个 Fever API 502 / 超时。

---

# 33. Fever read/saved 当前状态

数据库层已经准备：

```text
item_state
SetItemState()
```

但 `internal/app/app.go` 目前仍：

```text
unread_item_ids = ""
saved_item_ids  = ""
```

输出 item 时也固定：

```text
is_saved = 0
is_read  = 0
```

因此这是当前非常明确的功能缺口。

下一步需要实现：

- 查询持久 read/save state。
- Fever mark/read API 兼容。
- save/unsave。
- unread IDs。
- saved IDs。
- item_state 清理语义测试。

---

# 34. Admin 架构

生产外层是：

```text
admin.New(srv.Handler(), catalog, username, password)
```

因此 `internal/admin/handler.go` 会优先拦截 `/admin/`。

当前 UI/API 能力：

- Source 列表。
- 状态。
- 添加。
- 编辑。
- 删除。
- Probe URL。
- Feed autodiscovery。
- Reuters plugin suggestion。
- 翻译 provider 是否已配置的布尔提示。

数据库模式：

```text
backend = postgresql
redeploying = false
```

---

# 35. Admin 当前技术债

## 35.1 App 内还有旧 Admin 实现

`internal/app/app.go` 自己仍然注册了：

```text
/admin/
```

以及旧 `/admin/api/...` 逻辑。

但生产外层 `internal/admin.Handler` 已经优先拦截 `/admin/`。

这意味着目前存在两套 Admin 代码，外层才是实际 source of truth。

建议后续删除/整合 app 内旧 admin，减少维护混乱。

## 35.2 Probe 对 Zaobao RSSHub 的智能 rewrite 尚未完成

目前 Reuters 有特殊 probe suggestion。

但旧：

```text
https://rsshub.app/zaobao/realtime/china
```

如果用户在 Probe 里输入，当前 handler 仍会直接 fetch，从而可能得到 RSSHub 403。

理想行为：

```text
识别 rsshub.app/zaobao/realtime/<section>
       ↓
直接建议
plugin = zaobao-realtime
url = https://www.zaobao.com.sg/realtime/<section>/
full_text = true
```

## 35.3 Admin plugin endpoint 只暴露 source plugins

目前：

```json
{
  "plugins": [...sourceplugins...],
  "translation_configured": true
}
```

还没有暴露：

```text
fulltext.IDs()
current FULLTEXT_PLUGIN
```

如果未来希望 UI 切 fulltext engine，应补这一层。

---

# 36. Plugin 注册技术债

当前 `app.go` blank-import：

```go
_ ".../sourceplugins/reuterschina"
```

而 `reuterschina/plugin.go` 内部又 blank-import：

```text
reutersradar
techcrunch
ycnews
zaobaorealtime
```

因此 `reuterschina` 现在还承担了“插件聚合注册入口”的副作用。

功能没问题，但结构不够清晰。

建议后续改为：

```text
internal/sourceplugins/all/
或
cmd/server/plugins.go
```

明确 blank-import 所有 plugin。

---

# 37. Render 环境变量

`render.yaml` 当前核心变量：

```text
ADMIN_USERNAME=admin
ADMIN_PASSWORD=<secret>

FEVER_USERNAME=rss
FEVER_PASSWORD=<secret>

RSS_TOKEN=<secret, >=24 chars>

DATABASE_URL=<Aiven PostgreSQL service URI>

GITHUB_REPOSITORY=nameN0tNULL/fever-bridge
GITHUB_BRANCH=main
GITHUB_CONFIG_PATH=config/sources.yaml
GITHUB_TOKEN=<optional fallback secret>

GEMINI_API_KEY=<secret>
GEMINI_MODEL=gemini-3.1-flash-lite

FULLTEXT_PLUGIN=morss-lite

TRANSLATION_WEBHOOK_URL=<optional>
TRANSLATION_WEBHOOK_TOKEN=<optional>

AZURE_TRANSLATOR_KEY=<optional>
AZURE_TRANSLATOR_REGION=<optional>
AZURE_TRANSLATOR_ENDPOINT=<optional>
```

注意：用户不需要把 Aiven API management token 给 FeverBridge。

只需要 PostgreSQL Service URI：

```text
DATABASE_URL
```

---

# 38. Secret 规则

绝对不要提交 / 粘贴到聊天：

```text
ADMIN_PASSWORD
FEVER_PASSWORD
RSS_TOKEN
DATABASE_URL
GITHUB_TOKEN
GEMINI_API_KEY
TRANSLATION_WEBHOOK_TOKEN
AZURE_TRANSLATOR_KEY
Cloudflare WEBHOOK_TOKEN
```

GitHub Actions 使用 secrets 做 production smoke。

任何调试接口都不能把这些 secret 返回。

---

# 39. 当前生产与 CI 验证体系

主 CI：`.github/workflows/ci.yml`

## 39.1 Test job

启动真实：

```text
postgres:16-alpine
```

然后执行：

```text
go test ./...
go build ./cmd/server
node --check deploy/cloudflare-translator/src/index.js
```

数据库测试会实际执行 migration / metadata / prune 相关 SQL。

## 39.2 Render smoke

Push main 后：

- 等 Render 部署。
- Fever auth + feeds/groups。
- `/healthz` 必须是 `persistence=postgresql`。
- DB 必须 `database_ok=true`。
- root 必须 404。
- admin 未认证必须 401。
- invalid RSS token 必须 404。
- invalid Fever key 必须 auth=0。
- Fever `?items` 必须有真实 item。
- 私有 RSS 必须能解析并有 item。

本文基线最新主 CI：

```text
run 31781976414
conclusion: success
head: 401d98a4068216de7e154b2bdc8af39e6262b0de
```

## 39.3 Source production smoke

另外还有：

```text
TechCrunch Smoke
Y Combinator News Smoke
Zaobao Direct Smoke
Reuters Radar
Gemini Production Smoke
```

在 morss-lite 重构后：

```text
TechCrunch ✅
YC News    ✅
Zaobao     ✅
```

都已经通过 production smoke。

---

# 40. 当前设计中“数据库”和“内存”的明确边界

这是后续优化时不要轻易破坏的原则。

```text
Aiven PostgreSQL
├─ source config
├─ source processing metadata
├─ article identity/hash/size/status
└─ Fever read/saved flags

Render memory
├─ upstream RSS/XML
├─ article full HTML
├─ translated content
├─ Gemini request/response working data
├─ processed feed bodies
└─ active source jobs
```

原因：

- Aiven free 只有约 1 GB。
- 正文几十 KB 到几百 KB/篇，很容易把 DB 塞满。
- 轻量索引几百 bytes/row 可长期控制。

代价：

- Render 重启会重新抓全文和重新翻译。
- PostgreSQL 无法直接恢复 READY 正文。

这是当前刻意选择，而不是遗漏。

---

# 41. 当前最大的技术债 / 优化机会

以下按建议优先级排列。

## P0-1：把 `Source.Selector` 真正接入 fulltext

现状：

- 数据模型有 selector。
- Admin 有 selector。
- morss-lite 支持 selector。
- processing 调用时没传。

这是最明确的小闭环缺口。

## P0-2：修 Fetcher proxy / SSRF 边界

将：

```go
Proxy: http.ProxyFromEnvironment
```

改为更安全的：

```go
Proxy: nil
```

除非未来明确有代理需求。

补：

- HTTP_PROXY / HTTPS_PROXY 环境测试。
- redirect + DNS rebinding 风险测试。

## P0-3：真正实现 Fever read/save 持久状态

DB 已经准备，API 还没接。

这是从“feed bridge”升级成真正可长期使用 Fever backend 最关键的一步。

## P0-4：删除重复 Admin 实现

避免：

```text
internal/app/app.go admin
+
internal/admin/handler.go admin
```

长期漂移。

---

# 42. P1 优化建议

## P1-1：Fulltext engine 可配置化

当前 fulltext plugin 是全局：

```text
FULLTEXT_PLUGIN=morss-lite
```

可以考虑 source-level 新字段：

```text
fulltext_plugin
```

但会涉及：

- config parser
- DB migration
- Admin UI
- sourceJobKey fingerprint

不要直接复用 `Source.Plugin`，因为 source plugin 和 fulltext plugin 是两个不同层次。

## P1-2：按 host 限制全文抓取并发

当前 YC 6 workers、generic 6 workers。

如果多个 item 指向同一个 host，可能短时间产生较高并发。

可以增加：

```text
global semaphore
+
per-host semaphore
```

## P1-3：translation 的 metrics / provider observability

目前失败错误会进入 source_state，但缺少结构化指标：

```text
provider=gemini
status=503
retry_count=...
duration=...
chunks=...
```

应只记录 metadata，不记录文章内容。

## P1-4：DB migration versioning

当前 migration 是启动时重复执行幂等 DDL。

项目继续变大后建议引入：

```text
schema_migrations
```

仍可自己实现，不一定需要 migration framework。

## P1-5：RSS HTML 输出兼容

当前 `<description>` 经 `encoding/xml` 正常实体转义。

标准 RSS reader 应该解码，但部分客户端可能显示：

```text
&lt;div&gt;
```

可考虑同时提供：

```text
content:encoded
```

或 CDATA 输出兼容层。

不要把 XML 合法转义和 UTF-8 乱码混为一谈。

---

# 43. P2 优化建议

- OPML import/export。
- Admin fulltext engine dropdown。
- Admin database size / table size UI。
- 手工“重新加工 source”按钮。
- source job cancel/retry endpoint。
- saved item metadata maintenance。
- source health history（只存小型 aggregate，不存正文）。
- 更完整语言识别。
- Generic source 自动决定 full_text + bilingual 默认策略。
- 更清晰的 plugin auto-detection。

---

# 44. 当前有意不做的事情

除非需求改变，不建议：

- PostgreSQL 保存所有正文。
- PostgreSQL 保存 Gemini request/response。
- Blob/image 入库。
- Playwright / browser scraping。
- Reuters public full body scraping。
- 通过伪造浏览器头绕过 403/访问控制。
- 让 public RSS endpoint 无认证。
- 把 Gemini/Aiven token 作为 Admin 页面输入并持久化。

---

# 45. 新增普通 RSS 的流程

如果普通 RSS/Atom：

```yaml
- id: "example"
  title: "Example"
  url: "https://example.com/feed.xml"
  group: "Subscriptions"
  full_text: true
  selector: ""
  plugin: ""
  bilingual: true
```

路径：

```text
feed.Parse
 → generic fulltext workers
 → morss-lite
 → LooksEnglishHTML
 → Gemini
 → BilingualHTML
 → RSS/Fever
```

数据库模式下建议通过 Admin 添加，而不是改 YAML。

---

# 46. 新增 Source Plugin 的开发 Checklist

1. 新建：

```text
internal/sourceplugins/<name>/plugin.go
```

2. 实现：

```go
ID() string
Load(ctx, src, fetcher) (feed.Parsed, error)
```

3. `init()` Register。
4. 确保被 blank-import 注册。
5. 明确：
   - 它是不是只 metadata？
   - 是否允许抓文章正文？
   - 哪些 host 可抓？
   - 单篇失败还是整源失败？
6. 控制 item 数量。
7. 控制 workers。
8. 保证 stable IDs。
9. 增加 unit test。
10. 增加 production smoke。
11. 不在 plugin 外让 App 隐式抓正文。

---

# 47. 新增 Fulltext Plugin 的开发 Checklist

1. 实现：

```go
type Extractor interface {
    ID() string
    Extract(raw []byte, pageURL, selector string) (string, error)
}
```

2. `fulltext.Register()`。
3. 保证输出已经安全清洗。
4. 相对 href/src 要规范化。
5. 不执行 JS。
6. 对菜单/link farm 做拒绝测试。
7. 加 CJK fixture。
8. 加 malformed HTML fixture。
9. 加 selector fallback fixture。
10. 通过已有 TechCrunch/YC/Zaobao production smoke。

---

# 48. Debug 一个 source 的推荐顺序

如果某个 RSS 有问题，按层定位，不要直接改一堆代码。

## Layer 1：Source config

检查：

```text
/admin/api/sources
```

- URL。
- plugin。
- full_text。
- bilingual。
- source_state。

## Layer 2：Upstream

看是否：

```text
403
404
5xx
timeout
body too large
SSRF rejected
```

## Layer 3：Source plugin / feed parse

确认 item 数量、URL、日期、GUID。

## Layer 4：Fulltext

确认：

```text
fulltext.Extract != empty
```

如果 empty：

- candidate 太短？
- link density 太高？
- 页面是 JS rendered？
- selector 是否需要？

## Layer 5：Language detection

检查是否 `LooksEnglishHTML()`。

## Layer 6：Gemini

区分：

```text
401/403 → key/config
404 → model name
429 → quota/rate
503 → high demand
incomplete → structured output/chunk missing
```

## Layer 7：Fallback

Cloudflare / Azure。

## Layer 8：Job state

查看 processing/failed/ready、last_error、retry_at。

## Layer 9：RSS / Fever presentation

确认真正是内容错误，还是 XML entity escaping / reader rendering 问题。

---

# 49. 当前生产上最重要的行为不变量

后续优化时尽量用测试保护这些行为：

1. 未认证请求不会先抓 upstream。
2. RSS_TOKEN 错误返回 404。
3. Fever invalid API key 返回 `auth=0`。
4. FullText/Bilingual 慢任务不会把 Fever 所有 source 一起卡住。
5. Processing RSS 始终是合法 XML + HTTP 200。
6. Plugin source 不会被 App 隐式抓 public article body。
7. Reuters Radar 不抓 Reuters public full text。
8. PostgreSQL 不保存正文或译文。
9. Render 重启后 processing 不永久卡死。
10. saved metadata prune 规则不会误删收藏。
11. fulltext 输出不保留 executable HTML。
12. stable item IDs 跨重启稳定。

---

# 50. 当前已知文档不一致

本文基线时 `README.md` 仍包含旧描述，例如：

```text
A small, private, database-free...
```

以及旧：

```text
GEMINI_MODEL=gemini-2.5-flash-lite
```

实际代码已经是：

```text
Aiven/PostgreSQL authoritative persistence
gemini-3.1-flash-lite
morss-lite fulltext plugin
```

因此下一步也值得把 README 更新成当前架构，避免新开发者/新会话先被旧说明误导。

---

# 51. 重要代码导航

| 主题 | 文件 |
|---|---|
| Server boot / DB init / health | `cmd/server/main.go` |
| HTTP / Fever / RSS | `internal/app/app.go` |
| Async jobs / fulltext / translation orchestration | `internal/app/processing.go` |
| Source catalog | `internal/catalog/catalog.go` |
| Config model | `internal/config/config.go` |
| PostgreSQL schema / CRUD | `internal/database/store.go` |
| DB prune / stats | `internal/database/maintenance.go` |
| RSS/Atom / stable IDs | `internal/feed/feed.go` |
| SSRF fetcher | `internal/fetch/fetch.go` |
| Fulltext plugin + morss-lite | `internal/fulltext/fulltext.go` |
| Source plugin registry | `internal/sourceplugins/plugin.go` |
| Reuters Radar | `internal/sourceplugins/reutersradar/` |
| TechCrunch | `internal/sourceplugins/techcrunch/plugin.go` |
| YC News | `internal/sourceplugins/ycnews/plugin.go` |
| Zaobao | `internal/sourceplugins/zaobaorealtime/plugin.go` |
| Admin | `internal/admin/handler.go`, `ui.go` |
| Gemini | `internal/translation/gemini.go` |
| Gemini coordinator | `internal/translation/batcher.go` |
| CF/Azure fallback | `internal/translation/translation.go` |
| Render | `render.yaml` |
| Main CI | `.github/workflows/ci.yml` |
| Gemini prod smoke | `.github/workflows/gemini-production-smoke.yml` |
| Source smoke | `.github/workflows/*-smoke.yml` |

---

# 52. 设计决策历史摘要

这些历史决定对理解当前代码很重要：

### Reuters

最初希望 Reuters China 全文，但出于授权/版权边界，最终明确：

```text
public Reuters → radar metadata only
licensed Reuters → reuters-china authorized plugin
```

### Zaobao

原公共 RSSHub 路由出现 403/不稳定，因此改成 direct Zaobao plugin，而不是继续伪装 browser header 绕过 RSSHub。

### HN / TechCrunch

同步逐篇全文 + 翻译导致 Render 请求过慢/502，因此改成 source async job。

### Translation

Cloudflare Workers AI 免费日额度实际被长文快速耗尽，因此 Gemini 成为主 provider；Cloudflare/Azure 只作为 fallback。

### Gemini batching

Google 真 Batch API 的免费可用性不满足目标，所以使用普通 `generateContent`，由 FeverBridge 自己实现 asynchronous job / chunk / pack / retry。

### PostgreSQL

纯内存导致 source 状态/配置重启丢失，因此接 Aiven PostgreSQL。但 1 GB 太小，所以只持久轻量 metadata，不持久正文/译文。

### Fulltext

旧 regex extractor 太粗糙，改为 plugin 化的 `morss-lite` DOM 评分器。由于 morss 本身 AGPL，当前实现是独立 Go 重写思路，不直接复制源码。

---

# 53. 后续优化时的判断原则

在提出新方案前，优先问这几个问题：

1. 会不会让 PostgreSQL 开始保存大文本？
2. 会不会让一个慢 source 阻塞整个 Fever？
3. 会不会增加 Render Free 冷启动 / CPU / memory 压力？
4. 会不会让 provider API 调用量成倍增长？
5. 会不会绕过 SSRF / 权限 / 版权边界？
6. 是否能通过 source plugin / fulltext plugin 局部实现，而不是把核心 app 变复杂？
7. 是否能通过现有 smoke 真实验证，而不是只看 unit test？
8. 是否会让数据库 source of truth 与 YAML/GitHub source of truth 冲突？

---

# 54. 推荐下一阶段路线

如果没有新的业务需求，推荐按以下顺序推进：

```text
1. Selector 真正接入 morss-lite
2. Fetcher Proxy=nil + SSRF tests
3. Fever read/save 持久状态
4. 清理重复 Admin implementation
5. Admin Zaobao/RSSHub smart probe
6. Admin 暴露 fulltext engine + DB stats
7. README 与当前架构同步
8. per-host fetch concurrency/rate control
9. structured translation metrics
10. OPML import/export
```

其中 1~4 都属于“已有设计闭环”，风险比继续加新功能低。

---

# 55. 本文的 source-of-truth 规则

本文不是永久真相。

以后任何新会话应该按以下优先级判断事实：

```text
1. GitHub 当前 main 代码
2. 当前 production smoke / health
3. docs/architecture-handoff.md（本文）
4. 专题 docs/fulltext.md / docs/postgresql.md
5. README.md
6. 历史聊天记录
```

如果本文与代码冲突：**代码优先**。

---

# 56. 基线状态总结

在 commit：

```text
401d98a4068216de7e154b2bdc8af39e6262b0de
```

FeverBridge 已经具备：

```text
Render Free deployment                 ✅
Aiven PostgreSQL authoritative config  ✅
PostgreSQL lightweight state/index     ✅
Private RSS                            ✅
Fever API                              ✅
Admin CRUD                             ✅
Async fulltext jobs                    ✅
Async Gemini bilingual translation     ✅
Gemini 3.1 Flash-Lite                  ✅
Cloudflare/Azure fallback              ✅
morss-lite fulltext plugin             ✅
Reuters Radar                          ✅
TechCrunch fulltext+bilingual          ✅
YC fulltext+bilingual                  ✅
Zaobao direct fulltext                 ✅
Real PostgreSQL CI                     ✅
Render production smoke                ✅
Source-specific smoke                  ✅
```

尚未闭环：

```text
Fever read/save persistence API wiring ❌
Source.Selector → fulltext wiring       ❌
Admin fulltext engine selection         ❌
Zaobao RSSHub smart probe               ❌
Fetcher ProxyFromEnvironment hardening  ❌
Duplicate Admin cleanup                 ❌
README architecture sync               ❌
```

这几个就是下一轮新会话最容易继续推进的切入点。
