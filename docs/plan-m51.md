# M51：Agent 输出里的内嵌与引用（实施计划）

> 状态：已落地（2026-12-11）。协议见 [`protocol.md`](protocol.md)「M51：Agent 输出里的内嵌与引用」。主人 2026-12-11 拍板：
>
> - 语法用标准 Markdown 加统一地址。
> - 图片、视频直接内嵌，不做成引用卡片。
> - 媒体用快照，其它文件用活指针（混合方案），快照上限 100 MiB。
> - 第一版至少覆盖输入框 `@` 能提及的全部类别，再加上线程、artifact、项目、box、事项、GitHub。
> - 非媒体引用按位置决定形态：在句中是药丸，独占一段是卡片。
> - 线程、密钥等控制面对象由控制面解析：新增按线程鉴权的批量解析接口。agent 用查询命令发现可引用的对象。可信线程可以列出命名密钥的名字。

## Context

agent 的回复只能是纯 Markdown。它想给主人看一张图、一段录屏、一个文件、一个线程、一把密钥时，只能写路径或 id，主人还要自己去找。

Web 现状如下：

- `href`/`src` 只放行 http(s)。
- `![](/home/…png)` 会显示破图。
- `[x](src/a.ts)` 会跳进错误的 SPA 路由。
- `$$IMG1$$` 被当成 KaTeX 公式。

Core（omp TUI）已经能把模型输出里的 `$$IMG1$$` 等渲染成药丸，Web 端没有接。

**没说出口的核心问题**：agent 写下的只是一个名字，被指的对象却分属三个持有者，寿命和可见性各不相同。

| 持有者 | 对象 | 寿命、可见性 | 谁负责解析 |
|---|---|---|---|
| orb / Runner 文件系统 | 图片、视频、音频、其它文件 | 随 orb 冻结、释放而不可达，内容会被改写；分享页（匿名）读不到 | orbd：说完时快照进控制面 blob；没有快照的走 `fs/file` 活读 |
| Core 会话 | `$$IMG/VID/ATT/MDL/SEC<n>$$` | 与会话分支同寿 | Web：按转录里用户消息的 richText 对号 |
| 控制面 | 线程、密钥（只有元数据）、artifact、项目、box、事项、模型 | 由控制面持有，并按线程鉴权（项目隔离、不可信线程） | 控制面：`refs/resolve` 按线程的可见性规则解析 |

所以本里程碑要做三件事：

1. 定一套 agent 好写、降级后仍可读的语法。
2. 让每类对象由它的持有者解析。
3. 让 agent 有办法知道可以引用什么。orb agent 目前拿不到项目 id、密钥名和模型 selector。

## 现状锚点（已核对代码）

- **助手正文渲染**：`web/src/components/transcript/MessageView.tsx` 的 `AssistantText`（约 :1560-1612），依次是 `useSmoothText` → `useFleetMentions` → `splitDrafts` → `Markdown`。
- **`Markdown`**（`web/src/components/markdown/Markdown.tsx`）：
  - react-markdown + remark-gfm + `rehypeSanitize(schema)`。`defaultSchema.protocols` 和 `defaultUrlTransform` 只放行 http(s)/mailto 等。
  - `MATH_RE` 会把 `$$…$$` 当公式。
  - 组件映射是 `MARKDOWN_COMPONENTS`，`MdLink`/`MdImage`/`MdSpan` 在其中。
  - `remarkMentions`（`markdown/mentions.ts`）是行内芯片的先例。
- **可复用零件**：
  - `lib/file-source.ts:350` `orbFileSource().downloadUrl`
  - `MessageView.tsx:1137` `threadOrbFileUrl`
  - `uiStore.openFile(threadId, absPath)`
  - `AskFormView.tsx` 的 `AskFormImage` 与 `lib/ask-form.ts:263` `resolveFormImageSource`（路径到图片的方案，含 SVG 清洗）
  - `ui/ImageViewer.tsx`、`files/preview/MediaPreview.tsx`、`tool-render/tools/desktop-record.tsx`（视频放映框）、`tts.tsx`（音频）
  - `ActivityLine.tsx:42` `ThreadChip`、`artifacts/ArtifactCard.tsx`
  - `ui/TokenPill.tsx`、`lib/token-style.ts`、`lib/composer-glyphs.ts`（`GLYPH`、`fileGlyph`、`modelGlyph`）
  - `UserText.tsx` 里的 `mentionView`（未导出）
  - `lib/asset-urls.tsx`：`blob(sha)`，分享页会覆盖它
- **写作块先例**：
  - 切分：`web/src/lib/draft-blocks.ts`
  - 提示：`schema/view-tools.json` 的 `writingGuide`，注入点有两处：
    - `internal/orbdrt/assets/oryn-orb.ts:2655`（只给 main agent）
    - `internal/coord/profile.go:219`（全局助手）
  - 两处都跟随「生成式 UI」开关。
- **转录入库**：
  - orbd 的 `internal/orbdrt/tailer.go` 把会话 JSONL 行经 ctl `entries.append`（`LinkCtlEntriesAppendParams`，`schema/openapi.yaml:23615`）发给控制面。
  - `internal/threads/entries.go` `ingestLocked` 在事务里入库，`internal/threads/ingest.go:20` `blobRefRe` 扫描 `blob:sha256:`，写 `blob_refs(sha256, thread_id)`（`store/queries/blobs_secrets.sql:12`），然后 `fetchBlobs` 经 ctl `blob.fetch` 拉取。
  - orb 一侧的 blob 在 `orbdrt/fsops.go:24` `blobFetch`，从 `<ompAgentDir>/blobs/<sha>` 发出。
  - 控制面落盘在 `<data_dir>/blobs/…`，上限 1 GiB；GC 见 `threads/blobgc.go`。
- **blob 与分享**：
  - `internal/api/blobs.go:36` 和 `api/shares.go:243` 只对 `share.InlineImage`（png/jpeg/gif/webp）内联。
  - 分享页按清洗后条目 payload 的子串 `blob:sha256:<sha>` 授权（`share/public.go:150-185` `sc.references`）。
- **摘要**：`internal/transcript/transcript.go:385` `Snippet` 用于推送、房间通知和 Bot 摘要，不处理链接和图片语法。
- **agent 能拿到的控制面 id**：
  - 有：自己的线程（`ORYN_THREAD_ID`，`orbdrt/agent.go:957`）、`oryn thread list` 列出的亲属与同项目线程、本项目的 `list_artifacts`、`oryn boxes ls` 的 box 名。
  - 没有：项目 id、对话密钥名、模型 selector、事项号。
  - Runner 没有 `oryn` CLI。`runner.sock` 的 link 白名单只放行 `artifact.call` 和 `library.put`（`orbs/runner.go:64-70`）。
  - orbsock 方法表在 `internal/orbsock/orbsock.go`，转发在 `orbdrt/threadsock.go:40-46`，控制面处理在 `coord/orbmethods.go:41-56`。
- **对话密钥解析**：
  - 解析顺序是：线程级 → 本项目 → 全局。
  - 不可信线程只解析 `pasted` 且绑定本线程的线程级密钥（`docs/protocol.md`「对话密钥」），实现在 `internal/secrets/chat.go`、`internal/threads/chatsecrets.go`。
- 最新迁移是 `0118_chat_secrets.sql`。
- 生成命令：`make gen`（openapi → apigen / web schema，sqlc）。
- 检查命令：`go build ./...`、`go test ./internal/<pkg>/...`、`cd web && bun run check && bunx vitest run <file>`。

## 契约（S0 冻结）

### 1. agent 写法

| 写法 | 含义 | 渲染 |
|---|---|---|
| `![说明](目标)`，目标是媒体文件 | 内嵌 | 图片显示图本身（灯箱）；视频显示播放器；音频显示播放条。不论位置都内嵌 |
| `![说明](目标)`，目标不是媒体 | 文件引用 | 同下一行的文件引用 |
| `[文字](目标)`，目标是本地媒体文件 | 文件引用 / 内嵌 | 句中同下一行的药丸；独占一段（含表格格子、列表项）时同 `![文字](目标)` 内嵌预览（不做快照，活读；只读页没有快照时仍是卡片） |
| `[文字](目标)`，目标是本地路径 | 文件引用 | 句中显示为药丸（按扩展名的 Nerd Font 图标 + 文字），点开在文件面板打开。独占一段显示为卡片：图标、文件名、大小，「打开」「下载」 |
| `[文字](oryn://<kind>/<id>)` 或 `<oryn://<kind>/<id>>` | 控制面对象 | 句中药丸，独占一段卡片；元数据来自 `refs/resolve` |
| `[文字](issue://…)`、`pr://`、`session://`、`git://`、`mcp://`、`ssh://` | Core 内部地址（同 `@` 提及） | 句中药丸，独占一段卡片（同类图标与颜色） |
| `$$IMG<n>$$`、`$$VID<n>$$` | 回指用户发来的图片 / 视频 | 独占一段时内嵌；句中是药丸，悬停显示缩略图 |
| `$$ATT<n>$$`、`$$MDL<n>$$`、`$$SEC<n>$$` | 回指粘贴块、模型、密钥 | 药丸（密钥只显示名字或 `#n`，不含值） |

- **本地路径**：绝对路径、`~/…`、`file://…`，或者相对路径（相对会话的工作目录，即 Core 的 cwd）。目标可以写成 `<带空格的路径>`，也可以 URL 编码；先去掉 `?query` 与 `#…` 片段、百分号解码一次，文件不存在时再按字面找。
- **媒体扩展名**（不区分大小写）：
  - 图片：png jpg jpeg gif webp avif svg
  - 视频：mp4 m4v webm mov ogv
  - 音频：mp3 wav ogg oga opus flac m4a aac
- **http(s) 目标**：`![](https://…)` 的图片维持现状。视频、音频扩展名的 http(s) 目标也内嵌成播放器（`referrerpolicy=no-referrer`）；`images={false}` 的面一律不发请求。
- **`oryn://` 的 kind**：
  - `thread/<T-…|self>`
  - `artifact/<art_…>`，可带 `?v=<版本>`
  - `secret/<对话密钥 id>`
  - `project/<prj_…|current>`
  - `box/<名字>`
  - `item/<编号>`
  - `model/<provider/id>`
  - 其它 kind 以及不合法的 id 按普通链接文字显示（不可点）。
- **「独占一段」**：段落里去掉空白之后只剩一个引用节点（链接、autolink、`$$…$$` 令牌、图片）时成立。列表项、表格格子、引用块里也按同样规则判断。代码块和行内代码里的内容一律不处理。
- **流式**：未闭合的语法照 Markdown 原样显示。`$$` 令牌在流式中途按 Core `stripPendingSecretPlaceholderSuffix` 的做法藏起未闭合的尾巴。卡片与内嵌在该段完成后才挂载。

### 2. 快照（orbd → 控制面）

- **时机**：orbd 的 tailer 每读到一行 `type: "message"` 且 `message.role == "assistant"` 的完整行（任何被复制的会话文件，含子 agent），就从该行的 `text` 块里提取 `![…](本地媒体路径)` 的目标，跳过围栏代码和行内代码。
- **路径解析**：先按「1. agent 写法」的规则解析，相对路径以线程的工作目录为基准。
  - 必须是普通文件，跟随符号链接。打开时用 `O_NONBLOCK`，防 FIFO。
  - 单个文件不超过 100 MiB，每行最多 16 个。
  - orb 不限制位置（能读到就行，`/tmp` 也可以）。Runner 只认线程工作目录之内的（与 `fs/file` 的 Runner 规则一致）。
- **复制**：边算 sha256 边写进 `<ompAgentDir>/blobs/<sha>`，先写临时文件再 rename；已经存在就跳过。同一个 tailer 用 `(path, size, mtime)` 缓存 sha，重发时不重复复制。
- **上报**：`entries.append` 新增可选字段 `embeds: [{line, target, sha256, size, mime}]`。
  - `line` 是该行在本批 `lines` 里的下标，`target` 是 agent 写的原始目标字符串。
  - `mime` 按扩展名，从上面的白名单取。
  - 不合格的目标（不存在、超限、类型不对）不上报。
- **控制面**：
  - 在入库事务里写 `entry_embeds(thread_id, entry_id, target, sha256, size, mime, created_at)`，主键 `(thread_id, entry_id, target)`，`ON CONFLICT DO NOTHING`：第一次快照为准，重发和 reset 都不覆盖。线程删除时级联删除。
  - 同一事务写 `blob_refs(sha256, thread_id)`，之后走现有的 `fetchBlobs`。
  - 不信任 orbd 给的值：sha 必须是 64 位 hex，`mime` 必须在白名单里，`size` 不超过 100 MiB，`target` 不超过 1024 字节；不合格的条目丢弃。
- **Entry 接口**：`Entry.embeds?: EntryEmbed[]`（`{target, sha256, size, mime}`），REST 分页和实时推送都带上。
- **blob 内联**：`GET /blobs/{sha}` 和分享页的 blob 接口，除了现有的栅格图片，再按 `entry_embeds.mime`（它在白名单里时）对视频、音频内联。SVG 永远不内联，Web 取回文本后清洗再显示。
- **分享页授权**：除了 payload 子串匹配，还放行「分享范围内的公开条目在 `entry_embeds` 里登记过的 sha」。公开条目同样带 `embeds`。
- **旧 orbd**：不发 `embeds`，Web 回落到活读；旧控制面会忽略这个未知字段。

### 3. 控制面对象：发现与解析

- **ctl `refs.list`**：`{threadId, kind?}` → `{items: [{ref, kind, title, detail?}]}`，按调用线程的权限给出：
  - `thread`：自己，以及 `thread.list` 能看到的线程。
  - `project`：所属项目。
  - `artifact`：同 `list_artifacts` 的范围。
  - `secret`：可信线程给出能解析到的命名密钥（本项目和全局）的 id 与 label；不可信线程只给它里面粘贴的。永远不含值。
  - `box`：`oryn boxes ls` 的范围；全自动 orb 为空。
  - `model`：当前可用的模型目录 selector 与名称。
  - 每类最多 100 项。
- **orbsock 方法 `refs.list`**：在 `orbd.sock` 和 `runner.sock` 上都提供（runner link 白名单加上 `refs.list`）。agent 侧入口是 Core 扩展命令 `list_refs [kind]`，挂在 `oryn-orb.ts`，与 `list_artifacts` 同一种挂法，orb 和 Runner 都能用；orb 里另有 `oryn refs [kind]` 作为 CLI 入口。
- **`POST /api/v1/threads/{id}/refs/resolve`**（`resolveThreadRefs`）：`{refs: string[]}`（最多 100 个，每个 ≤ 512 字节）→ `{refs: ThreadRef[]}`，与请求按位置一一对应。
  - `ThreadRef{ref, kind, status: ok|unavailable, id?, title?, detail?, state?, href?}`。
  - `href` 是站内路由：`/t/<id>`、`/artifacts/<id>`、`/projects/<id>`、`/boxes/<name>`、`/items/<n>`。
  - 规则按**该线程**的可见性：
    - `self`/`current` 是别名。
    - 密钥沿用注册时的优先级与不可信线程规则。
    - 不存在和无权的都回 `unavailable`，不区分。
  - 只给主人。全局助手策略为 read。
- **分享页**：不解析控制面对象，只显示 agent 写的文字（autolink 显示 kind 和 id），不可点。

### 4. 提示词

- `schema/view-tools.json` 新增 `embedGuide`（英文，约 250 词），讲清写法、`list_refs`、两个别名，以及「独占一段 = 卡片 / 内嵌」。
- 注入位置与 `writingGuide` 相同：
  - orb 和 Runner 的 main agent
  - 全局助手（`coord/profile.go`）
- 跟随「生成式 UI」开关。渲染本身不受开关影响。

### 5. 降级

- `transcript.Snippet`：
  - `![说明](目标)` 变成说明文字，没有说明时用文件名。
  - `[文字](目标)` 变成文字。
  - `<oryn://k/id>` 变成 `k/id`。
  - `$$IMG<n>$$` 等保持原样。
- Markdown 导出和复制保留原文（本身就是 Markdown）。

## 步骤

### S0 契约（本线程，先做）

- **依赖**：无。
- **文件**：
  - `schema/openapi.yaml`：`EntryEmbed`、`Entry.embeds`、`LinkCtlEntriesAppendParams.embeds`、`LinkCtlRefsListParams/Result`、`RefItem`、`ThreadRefsResolveRequest/Result`、`ThreadRef`、路径 `/api/v1/threads/{id}/refs/resolve`
  - `schema/view-tools.json`：`embedGuide`
  - 生成物：`internal/apigen`、`web/src/api/schema.d.ts`
- **验收**：`make gen && go build ./...` 退出码 0。

### S1 快照通路（Go：orbd + 入库 + blob + 分享）

- **依赖**：S0。
- **文件**：
  - 新建 `internal/embedref`（解析与路径规则，两端共用）
  - `internal/orbdrt/tailer.go`、`fsops.go` 附近
  - `internal/store/migrations/0119_entry_embeds.sql`、`store/queries/entry_embeds.sql`
  - `internal/threads/entries.go`、`ingest.go`
  - `internal/api/blobs.go`、`api/shares.go`、`internal/share/*`
- **验收**：`go test ./internal/embedref/... ./internal/orbdrt/... ./internal/threads/... ./internal/share/... ./internal/api/...` 通过，并新增用例：
  - tailer 对 assistant 行生成 `embeds`
  - 入库后 `Entry.embeds` 有值
  - 重发不覆盖已有快照
  - 超限、FIFO、Runner 越界的目标不上报
  - 分享页能取到快照 blob，非快照 blob 仍是 404

### S2 控制面对象（Go + 扩展：refs.list / resolve / 提示 / 摘要）

- **依赖**：S0。与 S1 可以并行：S1 改 tailer、入库、blob、分享，S2 改 coord、orbsock、api 新处理器、扩展、Snippet，手写文件不重叠；sqlc 生成物由各自 `make gen-sqlc` 整体重生成，SQL 都放在各自的新 `.sql` 文件里。
- **文件**：
  - 新建 `internal/refs`（解析与列举）
  - `internal/coord/orbmethods.go`（或同包新文件）
  - `internal/orbsock/orbsock.go`、`internal/orbdrt/threadsock.go`、`internal/orbs/runner.go`
  - `cmd/oryn/refs.go`
  - `internal/api/refs.go`、`internal/coord/apipolicy.go`
  - `internal/orbdrt/assets/oryn-orb.ts`、`internal/coord/profile.go`
  - `internal/transcript/transcript.go`
- **验收**：`go test ./internal/refs/... ./internal/coord/... ./internal/orbdrt/... ./internal/api/... ./internal/transcript/...` 通过，覆盖：
  - 密钥优先级，以及不可信线程只能看到粘贴的密钥
  - 无权、不存在都回 unavailable
  - `self`/`current` 别名
  - 提示随开关增减（`orbdrt/assets/testdata/view_tools.ts` 与 `coord/views_test.go`）
  - Snippet 降级

### S3 Web 渲染

- **依赖**：S0（类型）。与 S1、S2 并行：只改 `web/`，按契约对接；mock 在 `web/src/mock/server.ts` 里实现 `refs/resolve` 和 `embeds`。
- **文件**：
  - `web/src/components/markdown/*`（新建 `embeds.ts` remark 插件，扩展 `Markdown.tsx`）
  - 新建 `web/src/components/embeds/*`（`EmbedMedia`、`FileRef`、`ObjectRef`、`AtomRef`）
  - `web/src/lib/embed-target.ts`（与 Go 同规则）
  - `web/src/components/transcript/MessageView.tsx`（注入线程上下文、`Entry.embeds`、用户消息 atoms）
  - `web/src/api/refs-queries.ts`（批量合并请求）
  - `SharePage.tsx`（只读降级）
  - i18n、mock
- **验收**：`cd web && bun run check` 通过；新增 vitest 覆盖：
  - 目标分类
  - 独占一段的判定
  - `$$IMG1$$` 不再走 KaTeX
  - 自定义协议能穿过 sanitize，`javascript:` 仍被剥掉
  - 快照优先、活读回落
  - 分享页不解析控制面对象

### S4 集成与文档（本线程）

- **依赖**：S1–S3。
- **内容**：
  - `go build ./... && go vet ./...`，跑各包测试与 web 测试。
  - 浏览器里用 mock 实拍：内嵌图片、视频、文件卡、线程药丸。
  - 更新 `docs/protocol.md`（M51 章节）、`docs/features.md`（转录 › 内嵌与引用）、`README.md`。

## 非目标

- 文件引用不做行号定位（`#L42` 会被忽略），不显示文件内容预览缩略图（PDF、Office 只显示图标卡）。
- 不改 Core（omp TUI 已经能渲染 `$$…$$`；`oryn://` 在 TUI 里按普通链接显示）。
- 不做文件库、附件的 `oryn://` kind（主人第一版没有勾选）。
- Markdown 导出不内嵌快照。
- 事项只有 Bot 能发现（orb agent 没有事项），`refs.list` 不列事项。

## 风险

- **快照拖慢 tailer**：100 MiB 的视频要先复制完才发这一批。复制在 tailer 的 goroutine 里，带 ctx 取消，并受每行 16 个的上限约束；fsnotify 去抖之后才做。最坏情况是这条消息晚几秒入库。
- **磁盘**：每个快照会多占一份 orb 盘与控制面盘，靠 `blob_refs` GC 回收控制面一侧；orb 侧的 `~/.omp/agent/blobs` 与 Core 外置图片同目录、同寿命。
- **sanitize 放宽**：只放行固定的 scheme 集合（`oryn issue pr session git mcp ssh file`），`javascript:` 等仍被剥掉，有测试钉住。

## 执行记录

- 2026-12-11：计划落定。
- 偏离：主人选的是「新增 `oryn refs`」，但 Runner 没有 `oryn` CLI，所以发现入口以扩展命令 `list_refs` 为主（orb 和 Runner 通用），`oryn refs` 只作为 orb 内的 CLI 别名。
- S0：`LinkCtlMethod` 枚举补了 `refs.list`（`apigen.MethodRefsList`）。
- S1：`EntryEmbed.target` 定为 CommonMark 链接目的地的值（同 mdast `image.url`），不再是「未解码的原文」，Web 拿 mdast 节点的 url 精确比对。在契约之外还做了这些：
  - 控制面校验更严：mime 必须等于扩展名对应的类型，target 必须是合法 UTF-8，同一行里重复的 target 只取第一项。
  - 旧 orbd 入库的条目在重发时可以补上快照。
  - 分享页只放行仍出现在公开正文里的 target。
  - 已知限制：
    - 主键里没有 `file`，主会话与子 agent 的同 id 同 target 共用第一次快照。
    - 不认缩进代码块与引用式图片。
    - 工作目录未知时 Runner 不快照，orb 跳过相对路径。
- S2：
  - 列举里，自己的线程用真实 id 排第一；别名只写在 `embedGuide` 里。
  - `item` 不进 `refs.list`。
  - `list_refs` 注册成 essential。
  - 读取两份指引时都先去掉首尾空白再拼接。
- S3：
  - `<video>`/`<audio>` 没有 `referrerpolicy` 属性，靠页面的 `Referrer-Policy: same-origin` 达到同样效果。
  - 为了让外链音视频能播放，CSP 的 `media-src` 放行了 `https:`。
  - SVG 清洗后改用 `data:` 地址，放进 `<img>` 显示。
  - `SharePage.tsx` 不用改：转录上下文本来就是只读的，降级在 `AssistantText` 里完成。
- S4 验证：
  - `go build ./...` 与 vet 通过。
  - `go test` 通过：refs、embedref、coord、api、threads、share、transcript、orbs、orbsock、store、realtime、cmd/oryn、orbdrt、schema。
  - 跑测试时去掉了这台 orb 自带的 `ORYN_THREAD_ID`/`GH_CONFIG_DIR`/`ORYN_ORB`，并跳过 `TestRunnerWhoamiRejected`：它占用的 7811 端口被真 orbd 占着。基线提交上同样会失败，与本改动无关。
  - `bun run check` 通过；21 个相关 vitest 文件、239 个用例通过。
  - 用 mock 在浏览器里实拍，各形态都正常。
