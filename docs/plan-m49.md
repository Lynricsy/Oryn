# M49：事项、主动与记忆、上手（实施计划）

> 状态：已落地（2026-12-05）。协议见 [`protocol.md`](protocol.md#m49事项主动与记忆上手)「M49：事项、主动与记忆、上手」。来源：[`research/research-OrcaBots.md`](research/research-OrcaBots.md) 第 4 节与第 6 节的 C3、C4、C5。主人 2026-12-05 拍板「C3 也做，三个阶段一起排」。前置：M48「现场」（[`plan-m48.md`](plan-m48.md)，`protocol.md`「M48：现场」）。调研（三份只读调研，2026-12-05）：C3 对照 Orca 的 items 实现与 Oryn 的待办、PR、worker、卡片、宿主工具；C4 对照 Orca 的 look-around、memory tidy-up、history，以及 Oryn 的 M26 引擎、M17 主人记忆、M44 私有日志、`main_notes`；C5 对照 Orca 的首轮规则与模板，以及 Oryn 的 M47 模板、主线提示词组装、GitHub 触发策略。

## Context

M48 之后，Bot 在等你什么、派出去的活在哪、接下来会发生什么都能看见了，还缺三样：

- **C3 事项**：跨线程的承诺与交付物没有对象。「这周把 X 修好并合并」可能横跨几个工作线程、几次回报和一个 PR，现在只能散落在主线消息和备忘里。主线每段从空上下文开始，Bot 醒来不知道自己还欠什么。
- **C4 主动与记忆**：后台研究只看「话题有没有新东西」，不看「Bot 负责的那摊事里什么在等主人」。记忆整理改了什么看不见，也撤不回。私有工作日志没有界面。备忘每次整体改写，不留旧版。
- **C5 上手**：新 Bot 建好后是空对话，第一轮没有规则。模板只有 4 个，没有「什么时候汇报」，也没有「要接什么触发」。

## 现状锚点（已核对代码）

- **承诺**：`thread_reports` 在回报送达后就被删掉（`coord/reports.go`）；M40 承诺核查（`coord/promise.go`）只做提醒，不建对象；`main_notes` 是整段改写的文本；`mainBrief`（`coord/main.go`）只带备忘和最近对话。
- **待办**：`project_todos`（0088）挂在项目上，只有一段文本，线程交付（`shipped_at`）后自动完成，orb 内 agent 可以写（`coord/todos.go`）。它与事项不重叠，两者只用链接互相引用。
- **PR 与 worker**：`github_pulls`（`checks` 只有 pending、success、failure）、`thread_pulls`（0028）、`threads.origin_bot_id`（0110），以及查询 `ListAttentionWorkers`（`queries/attention.sql`）。只有 Oryn 监听过的 PR 才在缓存里，所以「没读到」不能当成「没有 PR」。
- **宿主工具**：不论加载方式，每次请求都带完整 schema（见 `coord/toolgroups.go` 头部注释），所以工具宜少而宽。按需组定义在 `toolgroups.go`；信任分级用 `toolCtx.OwnerTurn`，自动回合改身份要出卡（`coord/bot.go`）；意图日志 `toolIntentClass` 要求每个工具都显式归类（`coord/intents.go`）。
- **ask**：Core 原生 `ask` 帧已经带 `questions[].recommended`，Web 也显示「推荐」徽章；但 `uiprompt` 的单题单选路径没处理 `recommended`（`internal/uiprompt/uiprompt.go`），Oryn 也改不了 Core `ask` 的工具结果。
- **M26 引擎**（`internal/research`）：四条管线共用一个私有研究员，`spentToday` 按当天累计设上限；`PostFinding` 把发现硬编码投给主 Bot。约束 `research_runs.pipeline` 与 `assistant_inbox.kind` 都有 CHECK，要加新值就得重建表（照 0054 的写法）。
- **主人记忆**（`internal/ownermem`）：每日整理只做两件事，一是主题的新建、归档、保留，二是触发主题刷新；它不改事实。`last_curation` 只覆盖保存一份 JSON，不留历史。主题文本存在 Hindsight 里，orynd 不能改写；网关故意不把 Hindsight 的 `/history` 交给 Core（`memory/gateway.go`），因为旧全文里可能还留着已被遗忘的事实。
- **私有日志**：Bot 用 `remember scope=self` 写进 `oryn-bot-<短 id>` bank，每条是一个 document（id 为 `journal:<日期>:<bj_ULID>`，tag 为 `src:bot-journal`）。Hindsight 能按 tag 列出 document，也能逐条删除（`memory/admin.go`）。
- **备忘**：所有写入都经 `bots.Service.SetNotes`（`bots/bots.go`）这一个窄口，有四个调用方：`update_main_notes` 工具、`PUT assistant/main/notes`、`PUT bots/{id}/notes`、导入。
- **首轮**：`bots` 表没有首轮相关的列；新 Bot 没有 kickoff，第一条消息总是主人发的；系统提示词按段固定（`main.go`：静止 10 分钟或满 8 回合才换段）；`checkMainTurn` 在每个主人回合结束后运行（自动回合不走），`lastMainChain` 能判断最后一条是不是主人亲发。
- **模板**：`internal/bots/templates/*.oryn-bot.json` 加 `templates.go` 里的 `Order`；`oryn.bot` 包的版本校验要求严格等于 1，未知字段只警告；`TestTemplatesNormalize` 写死了 4 个模板、无警告。
- **GitHub 触发**：Bot 已经能建，`createGitHubTrigger` 是 `opWrite`，过守门人，并把触发钉在发起的 Bot 上（`PinBot`）。事件只有 `issue_opened`、`issue_reopened`、`issue_labeled`、`mention`、`pull_request_opened`；`workflow_run_completed` 专给发布哨兵用，不对 Bot 开放。没有 `review_requested`，也没有 CI 失败事件。

## 计划作者定的默认（随实现可调，改动记入执行记录）

**C3**
1. **命名**：产品上叫「事项」，代码叫 `workitems`（表 `work_items`，Web 目录 `components/workitems`），工具叫 `item_*`。理由：`item` 在 Web 里已经指转录项（`mainline.ts` 的 `itemEvents`）。
2. **只存 Bot 声明的 5 种状态**：`planned`、`working`、`waiting`、`done`、`canceled`。`needs_you`、stale、worker 状态、PR 状态都在读取时现算，不存。这样「等你的」仍只有卡片这一个事实源，事项与卡片不会出现两套状态。
3. **关闭守卫**认三类未完成的工作：open 或 draft 的 PR（缓存显示 open 时保守地拒绝关闭）、还活着的线程（`provisioning`、`working`、`awaiting_input`）、已启用的关联定时。`force` 必须带 `reason`。写入事务里复核关联集合，期间有新链接加入就报 `item_changed`（照 Orca 的 `checkedLinks`）。
4. **自动回合的权限**：普通写入直接生效。以下三种在自动回合（`!OwnerTurn`）里要出确认卡：`force` 关闭、取消主人建的事项、重开主人取消的事项。
5. **工具 3 个**：`item_list`、`item_add`、`item_update`，放进新的按需组 `items`。`create_thread` 加可选参数 `item`（事项编号），派出的线程自动挂上去。工作线程里的 agent 本期不能写事项，不加 ctl 方法。
6. **事项不绑定项目**，归属由链接决定。链接种类：`thread`、`pr`、`url`、`file`、`todo`、`schedule`、`card`。
7. **主人改事项后通知 Bot**：主人改字段、改状态或评论时，给 Bot 主线发一条自动消息，首行 `[Oryn item · automatic]`。同一次写入只发一封，失败重投（照 M40 `thread_reports` 的 `attempts` / `next_at`）。这个回合标为自动回合，不触发承诺核查。
8. **结构化提问只做三件**：一是纯函数 `AskAdvice`（移植 Orca 的 5 个 Tip 码与阈值）；二是 `item_update` 写等待说明或评论时，`tell_owner` 文本命中规则时，在工具结果里附 Tip；三是 `uiprompt` 单题单选路径认 `recommended`，一触作答按钮写「（推荐）」。宿主 ask 卡 `ask_owner` 本期不做。
9. **链接形态**：路由 `/items/:n`，打开事项所属 Bot 的主线并弹出事项对话框。不另做事项页面；Bot 在 `tell_owner` 里写 `[#12 标题](/items/12)`。
10. **小睡与「待办一键提升为事项」本期都不做**，待办与事项只用 `todo` 链接关联。

**C4**
11. **巡视（patrol）按规则生成，不调模型**：零成本，不占研究员。每 30 分钟算一次候选，代码决定去重键，措辞用模板。候选种类：
    - Bot 派出的线程关联的 PR CI 失败；
    - Bot 派出的线程关联的 PR 已绿但超过 1 天没合并；
    - Bot 派出的线程出错，或超过 24 小时一直在 working、没有动静；
    - 该 Bot 的定时最近一次运行失败；
    - 该 Bot 在做的事项（C3）超过 3 天没动静，且没有活着的 worker。
12. **巡视给哪些 Bot**（回答报告第 7 节第 3 问）：专职 Bot 默认开，只在有范围（派出过线程、有定时或有事项）时才跑；主 Bot 默认关。主 Bot 已有 M26 的内部关联与 MCP 检查，视角重叠。每个 Bot 可在 Bot 详情里单独开关。这个开关与「后台研究」总开关无关，因为巡视零成本。
13. **建议**：`bot_suggestions` 表，状态 `open`、`accepted`、`dismissed`、`expired`。去重键由代码按 ref 生成。open 3 天后过期，条件不再成立时也过期。被拒的同键 30 天内不再提；已开始的保留 14 天。
14. **「开始」的语义**：把建议的 `ask` 以自动消息投进该 Bot 主线，首行 `[Oryn suggestion · started by owner]`，经 `assistant_inbox` 新 kind `suggestion` 投递。它不算主人原话，`remember` 的 `ownerQuote`、`follow add --quote` 都不认它。卡片上展示 `ask` 的全文，主人看过再点。
15. **出口**：并进 `GET assistant/attention` 的 `upcoming`，新增 `kind: suggestion`，事件复用 `attention.changed`。右栏和收件箱的「接下来」会自动带上。
16. **整理清单**：新表 `owner_memory_changes`，一次整理里的各条改动共用同一个 `run_id`；保留 90 天、最多 1000 行。
    - 可撤销：主题新建（撤销即归档）、主题归档（撤销即恢复，恢复后若超过 12 个则拒绝）、事实失效与恢复。
    - 只记录、不可撤：按来源遗忘、排除项。UI 上如实标「无法恢复」。
17. **主题文本版本与固定**：
    - 刷新前读一次当前文本，存入 `owner_memory_topic_versions`；读到新版本时按哈希补存。每个主题留 8 版、60 天。
    - 「撤销文本」的含义是**固定旧版用于注入**，不回滚 Hindsight 里的内容。之后有新版时固定仍然生效，只提示「有新版」。
    - **底线**：任何遗忘或失效动作之后，清空全部版本的正文，同时清掉固定与快照。旧版本可能含刚被遗忘的事实，否则撤销功能就成了泄漏通道。
18. **私有日志**：Bot 详情加列表和逐条删除。删除前弹确认，删了不可撤。只允许删 tag 为 `src:bot-journal`、id 以 `journal:` 开头的 document。核对导入时是否会重复加日期前缀，是就顺手修。
19. **备忘旧版**：`bot_notes_versions`，每个 Bot 留最近 10 次被覆盖的文本，记下是谁覆盖的（`owner`、`bot`、`import`、`restore`）。恢复本身也会留版本，所以可以再撤。右栏备忘和设置页都能查看历史、恢复。
20. **apipolicy**：
    - 对 Bot deny：巡视设置、建议的开始与不要了、私有日志的列表与删除、备忘恢复。理由同 `putBotNotes`。
    - 对 Bot 为 read：备忘版本列表、整理清单、主题版本。
    - 对 Bot 走确认卡（`opConfirm`）：整理撤销、固定主题版本，口径同 `forgetOwnerMemorySource`。

**C5**
21. **首轮标志**：`bots.first_run`，缺省 0，不回填。只有 Web「新建 Bot」和模板创建这两条路径写 1；`create_bot` 工具、旧助手导入、主 Bot 都不写。
22. **首轮规则**：插在 `mainGuide` 与 `mainBrief` 之间，开头写明「只管第一轮」。主人第一个回合结束时，在 `checkMainTurn` 里清掉标志并结束本段（只在主线静止、没有待答卡时结束），下一段就不再带规则。规则要点：
    - 只问一句「先做什么」，不自我介绍，不列能力。
    - 主人回答后做一小块真实工作，用几行展示结果。
    - 需要的连接、触发、定时，一次只提一个，主人同意了才建。
    - 做完用 `update_profile` 改 `title`，写一句用途；用 `update_main_notes` 写「我怎么工作」。不改 persona，因为 persona 是整段替换，容易丢内容。
23. **不做 kickoff 回合**：Web 在 `first_run` 且对话为空时，显示一个空状态：模板的 `firstChat` 文案，加 2 到 3 个起手句（点了只填进输入框，不发送）。
24. **`oryn.bot` 加可选对象 `onboarding`**（`firstChat`、`reports`、`triggers[]`），版本号仍是 1，导出不带。
    - `triggers` 永远只是建议：首轮由 Bot 问主人，主人同意后 Bot 用现有的 `createGitHubTrigger` 建（必须带 `handToAssistant: true`）。
    - 导入包里带的 `triggers` 是不可信数据，注入提示词时放进 `<untrusted-…>` 数据块。
    - 运行时经 `bot_imports` 台账反查模板 id 读 `onboarding`，不在 `bots` 上加列。
25. **模板扩到 14 个**：保留现有 4 个，新增 10 个：CI 失败分诊（定时）、PR 评审（`pull_request_opened`）、依赖升级、发布说明、文档同步、周报、Issue 分诊（`issue_opened`）、发布就绪、安全巡检（定时）、Bug 复现。
    - 每个模板都写明「先报告，你说了再动手」，例程导入后是暂停的（沿用 M47）。
    - 没有对应事件的，文案如实写成「每周看一次，不会实时盯」。
    - 分类用 `templates.go` 里的 Go 常量表，不进包格式。
    - 不扩 GitHub 事件种类。
26. **模板卡片**按分类分组，模板超过 8 个时加搜索。卡片上加「什么时候汇报」「建议接的触发」，以及「先报告再动手」的标记。模板只建了一个 Bot 时，主按钮是「去和它说话」；「新建 Bot」对话框建好后直接进主线。

## 方案

### 1. 事项后端（S1，C3）

- **迁移 `0111_work_items.sql`**：
  - `work_items`：`id`（`wit_`）、`number`（全库自增，取号用计数表，不用 `MAX+1`，不物理删除）、`bot_id`（显式存 `bot_primary`）、`title`、`description`、`done_means`、`status`、`wait_note`、`close_note`、`version`、`last_event_id`、`others_last_event_id`、`created_by ∈ {bot, owner}`、`origin_thread_id`、各时间戳。
  - `work_item_links(item_id, kind, ref, added_event)`。
  - `work_item_events`：`kind ∈ {made, edited, status, commented, linked, unlinked}`、`actor_kind ∈ {bot, owner, oryn}`、`data` JSON、`mail ∈ {owed, sent}`、`action`、`attempts`、`next_at`。
  - 迁移的 Down 按反序删表。
- **包 `internal/workitems`**（叶子包，仿 `internal/todos`）：`Add`、`Update`（同一事务里依次做 CAS、字段与状态规则、写事件、更新 `others_last_event_id`）、`Comment`、`Link`、`Unlink`、`Get`、`List`、`Events`，回调 `Changed(botID)`。
  - 规则：waiting 必须带单行、200 字以内的 note；`canceled` 必须带 reason；`force` 必须带 reason；只有所属 Bot 和主人能写。
- **`coord/workitem_view.go`**：
  - 读取时现算链接视图：线程状态映射为 working、等你、failed、completed、delivered、stopped、missing；PR 经 `thread_pulls ⋈ github_pulls`，显式的 `owner/repo#n` 走新查询 `GetGithubPullByName`，没读到就是「未读取」，不当成没有 PR；卡片状态。
  - 现算 `openWork` 和派生的 `needsYou`（链接里有待答卡，或有 `awaiting_input` 的线程），再做关闭守卫。
- **`coord/items.go`**：
  - 三个工具，结果里的标题与评论用 `wrapUntrusted` 包起来。
  - `create_thread` 支持 `item` 参数；线程回报里补一行「linked item #N」。
  - 意图日志归类：`item_add`、`item_update` 是 `verify`；`item_list` 也显式归类。
  - 新增审计动作 `add_item`、`update_item`；限速每 10 分钟 60 次。
  - 受限的一段只放行 `item_list`。
  - 主人改事项的通知（`coord/item_mail.go`）挂在现有 `retryReports` 周期上，经 `Deliver` 投递，标签 `itm_<首事件 id>`，并标为自动回合；受限的一段沿用 `inr_` 排队。
- **提示词**：
  - `mainGuide` 加 5 行纪律：一件交付物一个事项；承诺必须建事项；工作状态写进事项，不写进备忘；waiting 要写明在等什么，并确保有东西会叫醒自己；关闭前对照 `done_means`。
  - `mainBrief` 加「在做的事项」，最多 8 条，每条截断。
  - 组的 `guide` 写详细用法；在 `oryn-orb.ts` 的待办说明里写清待办与事项的边界。
- **REST**：
  - `GET /api/v1/work-items?botId=&status=open|closed&limit=&cursor=`
  - `GET /api/v1/work-items/{ref}`，`ref` 可以是 `wit_` id 或编号
  - `GET /api/v1/work-items/{ref}/events?after=`
  - `PATCH /api/v1/work-items/{ref}`，带 `expectedVersion`
  - `POST /api/v1/work-items/{ref}/comments`
  - 全部对 Bot deny，Bot 改走 `item_*` 工具。
- **WS**：`work_items.changed{botId}`；重连时让查询整体失效。不新增 `attention.changed` 的触发源。
- **AskAdvice**：放在 `internal/uiprompt/advice.go`，表驱动测试照 Orca 的用例。`uiprompt` 单题单选认 `recommended`。`tell_owner` 和 `item_update` 的结果里附 `tip`。

### 2. 事项 Web（S2，C3）

- `api/workitem-queries.ts`：`useWorkItems(botId, status)`、`useWorkItem(ref)`、`useWorkItemEvents`；在 `work_items.changed`、`index.patch`、重连时失效。
- **右栏 `BotSide`**：在「它的电脑」和「接下来」之间加「事项」。
  - 分三组：在做的（working 加 waiting）、计划的、已关闭的。只有「在做的」默认展开；每组先显示 5 行，其余点「再显示 N 个」。
  - 行内显示编号、标题、状态点、`done_means` 一行、链接摘要（N 个线程在跑、PR 状态）、「N 天没动静」，以及派生的「在等你」chip。点 chip 滚到右栏里对应的等你卡，对不上就退成深链。
  - 不列 worker。
- **`WorkItemDialog`**：字段、链接视图、事件时间线、评论框，以及改状态和取消（`expectedVersion` 冲突时提示刷新）。主人也能新建事项。窄屏「现场」标签里同样可用。
- **路由 `/items/:n`**：解析出所属 Bot，跳到它的主线并打开对话框。转录里的 `/items/N` 链接走站内导航。
- **活动行**：`mainline.ts` 识别 `item_add`、`item_update`，合并成「建了事项 #12」「#12 进入等待：…」「关闭了 #12」，结果未到时显示占位；`[Oryn item · automatic]` 显示为「你改了 #12」。
- mock：`mock/workitems.ts`，加夹具。

### 3. 巡视与建议后端（S3，C4）

- **迁移 `0112_patrol.sql`**：
  - `bots` 加 `patrol INTEGER`（NULL 表示按默认）。
  - 新表 `bot_patrol_state(bot_id, last_run_at, seen_at)`。
  - 新表 `bot_suggestions`：`id`（`bsg_`）、`bot_id`、`key`、`kind`、`title` ≤80、`why` ≤400、`ask` ≤2000、`link`、`ref_thread_id`、`ref_project_id`、`status`、`created_at`、`resolved_at`。唯一索引 `(bot_id, key) WHERE status='open'`。
  - 重建 `assistant_inbox`，`kind` 加 `suggestion`，照 0054 的暂存表写法。迁移的 Down 先删 `suggestion` 行再重建。
- **包 `internal/patrol`**：每 30 分钟跑一轮。
  - 对每个开着巡视、且有范围的 Bot，用 SQL 算候选，候选种类见默认 11。
  - 规则：跳过 30 天内被拒过的同键；条件不再成立的 open 建议改为 `expired`；超过 3 天的 open 建议改为 `expired`；每个 Bot 最多 5 条 open。
  - 标题、PR 标题、作者都按不可信文本处理：截断、过 `redact`，不放进任何提示词，只显示在卡上。
  - 建议有变化时触发 `attention.changed`。
- **attention**：`upcoming` 加 `kind: suggestion`，字段为 `id`、`title`、`why`、`ask`、`link`、`createdAt`、`expiresAt`、`kindDetail`。
- **REST**：
  - `GET` / `PUT /api/v1/bots/{id}/patrol`，返回 `{on, default, lastRunAt, nextAt, scope}`。
  - `POST /api/v1/bots/{id}/suggestions/{sid}/start`、`POST /api/v1/bots/{id}/suggestions/{sid}/dismiss`：只能从 open 转一次，重复调用返回 409。
  - `POST /api/v1/bots/{id}/patrol/run`：手动「现在看一眼」。
  - 以上全部对 Bot deny。
- **开始**：写入 `assistant_inbox(kind=suggestion, bot_id)`，由 `flushBotInbox` 按 kind 渲染首行，再投进该 Bot 主线。

### 4. 记忆可审可撤（S4，C4）

- **迁移 `0113_memory_history.sql`**：
  - `owner_memory_changes`：`kind` 取 `topic_created`、`topic_archived`、`topic_restored`、`topic_kept`、`topic_refreshed`、`fact_invalidated`、`fact_restored`、`source_forgotten`；`by` 取 `daily`、`owner`、`bot`、`undo`；另有 `before`、`after`、`undoable`、`undone_at`。
  - `owner_memory_topic_versions`：`model_id`、`content`（遗忘时清空）、`content_hash`、`captured_at`、`source`、`purged_at`。
  - `owner_memory_topics` 加 `pinned_version_id`。
  - `bot_notes_versions`：`bot_id`（`ON DELETE CASCADE`）、`text`、`notes_updated_at`、`saved_at`、`by`、`thread_id`。
- **`ownermem`**：
  - `Curate`：按 created、archived、kept 各写一条改动记录，`last_curation` 保留。
  - `refresh`：刷新前存当前版本；`Topics()` 和 `aboutOwner` 读到新哈希时补存一版。
  - `aboutOwner` 优先注入被固定的版本。
  - `SetFactState`：写改动记录。
  - 新私有函数 `purgeVersions`，由 `SetFactState`、`ForgetSource`、`PutExclusion`、`forgetStale`、删除明确记忆这几处调用，清空全部版本正文、固定和快照。
  - `Undo(changeID)`：恢复主题时检查不超过 12 个。
- **私有日志**：`BotJournalList`（分页，最多 20 条）、`DeleteBotJournal`（先核对 tag 和 id 前缀）。
- **备忘**：`SetNotes(ctx, id, text, by, threadID)`，在事务里先存旧版、再更新、再修剪到 10 版；四个调用方都传 `by`。新增 `RestoreNotes`。
- **REST**：
  - `GET /owner-memory/changes`
  - `POST /owner-memory/changes/{id}/undo`
  - `GET /owner-memory/topics/{id}/versions`
  - `PUT /owner-memory/topics/{id}/pin`
  - `GET /bots/{id}/journal`
  - `DELETE /bots/{id}/journal/{docId}`
  - `GET /bots/{id}/notes/versions`
  - `POST /bots/{id}/notes/restore`
  - 各端点对 Bot 的策略见默认 20。

### 5. 主动与记忆 Web（S5，C4）

- **`UpcomingList` 加「建议」组**，排在最后：标题、`why`、链接 chip，「开始」「不要了」两个按钮，展开可看 `ask` 全文。先显示 3 条；处理过的离场，沿用 `useListPresence`。
- **活动行**：识别 `[Oryn suggestion · started by owner]`，显示为「你从建议开始了：<标题>」。
- **Bot 详情**：
  - `BotPatrolCard`：开关（写明默认值）、上次与下次时间、能看到哪些范围、「现在看一眼」、近期建议记录。
  - `BotJournalCard`：只有专职 Bot 有。分页列出，逐条删除前弹确认；主 Bot 显示一行说明，链到主人记忆。
  - 备忘「历史」：右栏备忘和 `BotNotesCard` 共用一个 `NotesHistory` 组件，可以查看、恢复。
- **设置 → 主人记忆**：
  - 主题卡下面加「整理记录」：按 `run_id` 分组，每条可撤销；不可撤的写明原因。
  - 主题行加「历史版本」：查看，或固定为注入内容；被固定的显示「已固定旧版」，有新版时提示。

### 6. 上手后端（S6，C5）

- **迁移 `0114_bot_first_run.sql`**：`bots` 加 `first_run`，`InsertBot` 加参数，新增 `EndBotFirstRun :execrows`。API `Bot` 加 `firstRun`。
- **首轮规则段**：在 `coord/main.go` 的 `mainProfile` 里生成，要点见默认 22。模板 Bot 经台账反查模板，把 `onboarding` 放进数据块：`reports` 用于告诉主人什么时候汇报，`triggers` 作为建议的触发。另写清 `createGitHubTrigger` 的用法：先用 `getGitHubStatus` 和 `list_projects` 确认有连接、有项目；没有就告诉主人缺什么，不许诺。
- **`checkMainTurn`**：主人回合结束且 `first_run=1` 时，执行 `EndBotFirstRun`；影响行数大于 0 就结束本段，原因记为 `first_run`。
- **`importer`**：`Bot.Onboarding` 进白名单并归一化。上限：`firstChat` 400 字、`reports` 200 字、`triggers` 最多 5 条、事件限五种 GitHub 事件之一、`prompt` 不超过 4000 字。预览 schema 带上 `onboarding`；导出不带。
- **模板**：10 个新的中文 JSON 加技能（每个 1 到 2 个），`templates.go` 补 `Order` 和 `Category`，`BotTemplate` 加 `category`。`TestTemplatesNormalize` 改成表驱动。

### 7. 上手 Web（S7，C5）

- **模板库**：按分类分组，超过 8 个时显示搜索框；卡片加「什么时候汇报」「建议接的触发」徽标、「先报告再动手」标记。
- **建好之后**：模板只建了一个 Bot 时，主按钮是「去和它说话」；`CreateBotDialog` 建好后直接跳到主线。
- **主线空状态**：`firstRun` 且对话为空时显示 `firstChat`（手写的 Bot 用通用文案）和 2 到 3 个起手句，点了只填进输入框。

## 步骤

| 步 | 内容 | 依赖 | 验收 |
|---|---|---|---|
| S1 | 事项后端 + AskAdvice | — | `go test ./internal/workitems/ ./internal/uiprompt/ ./internal/store/ -run …`；`coord` 相关测试；`make gen` |
| S3 | 巡视与建议后端 | — | `go test ./internal/patrol/ ./internal/coord/ -run 'Patrol\|Suggest\|Attention\|APIPolicy\|APISpec'` |
| S4 | 记忆可审可撤后端 | — | `go test ./internal/ownermem/ ./internal/bots/ ./internal/store/` |
| S6 | 上手后端与模板 | — | `go test ./internal/bots/... ./internal/coord/ -run 'FirstRun\|Main\|Template'` |
| S2 | 事项 Web | S1 | vitest；截图 1280 / 390 |
| S5 | 主动与记忆 Web | S3、S4 | vitest；截图 |
| S7 | 上手 Web | S6 | vitest；截图 |
| S8 | `TestE2EM49` | 全部后端 | `go test ./internal/server/ -run TestE2EM49` |
| S9 | 文档：`protocol` M49 章、`features`、README、调研报告路线表 | 全部 | 链接核对 |

后端 S1、S3、S4、S6 并行开工。它们都要改 `schema/openapi.yaml`、`apipolicy.go` 和计数测试，所以各改各的段落，计数以合并后的结果为准。迁移编号预先分好（0111 到 0114）。`coord/main.go` 由 S1（纪律、事项摘要）和 S6（首轮段）两边同时改，改之前先读最新内容。Web 的 S2、S5、S7 并行；`BotSide.tsx` 由 S2（事项组）和 S5（建议、备忘历史）两边改，`mainline.ts` 也是这两个步骤一起改。

## 非目标

- 宿主 ask 卡 `ask_owner`、事项小睡、待办一键提升为事项、工作线程里的 agent 写事项。
- 用量上限把事项自动置为 waiting：没有结构化的用量上限信号。
- 巡视调模型、读线程内容生成建议；扩 GitHub 事件种类（`review_requested`、CI 失败）。
- 回滚 Hindsight 里的主题内容；恢复已删除的来源或日志原文。
- 团队入口（Slack / Linear、Who can ask）。
- 首轮 kickoff 回合。

## 风险

- **纪律只能靠模型遵守**：代码能强制的只有 waiting 必须写 note、关闭要过守卫、取消必须写 reason、版本 CAS。「承诺必须建事项」强制不了，靠 `mainBrief` 把现有事项摆出来，让 Bot 自然接上。
- **`mainBrief` 变长**：限制条数与单条长度。
- **PR 覆盖不全**：「未读取」和「没有 PR」必须区分，否则守卫会误放行。
- **遗忘泄漏**：任何新存的文本副本都可能让「遗忘」失效。主题版本在遗忘后清空，这是底线，要有专门测试。备忘版本不受影响，因为备忘本来就是主人和 Bot 都能看到的明文。
- **建议的文本来自外部**：PR 标题、作者可能被外部控制。截断、脱敏、只做展示；「开始」投递的是代码模板拼出的 `ask`，带首行标记，不能当成主人原话。
- **首轮结束换段**：如果 Bot 正在多步干活，换段可能打断它。所以只在主线静止、没有待答卡时才结束本段，否则顺延到下一个主人回合结束。
- **迁移会重建 `assistant_inbox`**：照 0054 / 0106 的暂存表写法；`store_test` 里的表清单要补上新表。

## 执行记录

- **S1 事项后端与 AskAdvice（2026-12-05，`05177eea`）**：
  - **新增 `POST /work-items`**（`createWorkItem`，201）：Web 要让主人自己建事项，计划只列了读、改、评论。列表的 `status` 另收 `all`。
  - **回报里的 `linkedItems` 字段**：线程回报不另写「linked item #N」一行，而是在回报 JSON 包裹里加 `linkedItems: [N…]`，因为 Web 的回报解析要求首行之后就是包裹。
  - **事项通知在受限段内顺延，不进 inbox**：主人改动的通知不走 `inr_` 排队；主线在受限的一段时保持 `owed`，下一分钟再查。触发也不挂在 `retryReports` 上：写入后立即试投一次，另由 `Run` 启动时与每分钟的收件计时器重扫。第 8 次失败后放弃（退避同 M40）。
  - **Tip 只在文本真在问时给**：`tell_owner` 与 `item_update`（评论、等待说明）走 `MessageAdvice`，先判定文本在提问（选项写在正文里，或以问号结尾），再去掉 `no_question` 与 `long_context` 两个码；不在提问的消息不附 Tip。结构化 `ask` 的分支已实现，暂无调用方。
  - **事项工具在所有助手对话可用**：`items` 组不限主线，任何助手对话（`kind = assistant`）都能读写所属 Bot 的事项；Space 协调者与工作线程没有。受限的一段只放行 `item_list`。
  - **守卫也管取消**：`canceled` 与 `done` 同属关闭态，一样过关闭守卫；只有 `force`（必须带理由）绕过。
  - **409 `item_has_open_work` 的错误体不带 `openWork`**：错误体只有 `code` 与 `message`（消息里列出各项）；Web 用事项的现算 `openWork` 显示清单，并重拉一次事项。
  - 其余与计划一致：自动回合三种写入出卡（动作 `update_item`）、`item_list` 结果整体包进不可信数据块、限速每对话 10 分钟 60 次、`mainGuide` 5 条事项纪律外另加 1 条提问纪律、`mainBrief` 在做的事项 working / waiting 在前。「没动静」不是事项字段，Web 自算、巡视另算。
- **S3 巡视与建议后端（`05177eea`，时钟 `758f0503`）**：
  - **`bot_patrol_state.seen_at` 未建**：只有 `last_run_at`，没有用到「看过」的语义。`bot_suggestions.kind` 不加 CHECK。
  - **title / ask 只用可信内容**：两者只由代码模板拼出（编号、过白名单的 `owner/repo#n`、短 sha、id、固定文案）；PR 标题、作者、线程与事项标题、定时名、运行错误只进 `why`，脱敏、截断、只做展示。
  - **同键已开始 / 超时过期 14 天不再提**：除被拒 30 天外，`accepted` 与「满 3 天才过期」的同键 14 天内也不再提；条件消失、巡视关掉或无范围而过期的不挡，条件回来可再提。行按同样期限删除。
  - 每分钟 `Tick`，关着、归档或无范围的 Bot 立即过期它的 open 建议；`run` 关着时 409 `patrol_off`，归档 409 `bot_archived`；`GET patrol` 多 `custom` 与 `recent`（最近 20 条）。「开始」写收件后立即唤醒投递，每条建议单独成组。不算主人原话靠统一的 `[Oryn ` 前缀口径，没有另加排除。
  - **巡视改用与其它服务同一时钟**（`758f0503`）：`patrol.Config.Now` 接 `scheduleNow`，与定时、协调层、事项同一个，否则 e2e 注入时钟后「接下来」的 3 天截止与巡视用的时间不一致。
- **S4 记忆可审可撤后端（`05177eea`）**：
  - **`actor` 列名**：`owner_memory_changes` 与 `bot_notes_versions` 的列叫 `actor`（`BY` 是 SQL 关键字），API 的 JSON 名仍是 `by`。`bot_notes_versions.id` 是自增整数。
  - **清单不存事实正文**：`subject` 只存主题名或来源标题，`before` / `after` 只存状态；`topic_refreshed` 的 `before` 只存刷新前那一版的 `versionId`（Web 据此给「固定刷新前的版本」）。
  - **更多清洗点**：`purgeVersions` 除计划列的几处外，还在改写已生效的明确记忆、重写来源时删掉已不存在的段之后调用；`ForgetSource`、`PutExclusion`、`forgetStale` 都经 `forgetLocked` 统一调用。另加清洗代数，读 Hindsight 期间发生过清洗的补存整批丢弃。
  - **撤销以 `by: undo` 的普通记录表示**：撤销另写一条 `actor = undo` 的改动（不可再撤），原记录记 `undone_at`；不另加「撤销」种类。`topic_restored`（整理时延续已归档主题）也可撤。
  - **导入双日期前缀已修**：导出的日志原文带 `[日期] `，导入再写会叠出两个日期；现在导入前去掉合法的日期前缀，导入的日志取导入日期。
  - 私有日志列表的 `limit` 超过 20 静默钳到 20；删除先核对 id 前缀再查 tag，删除失败进重试队列仍回 204。备忘恢复对 Bot deny，版本列表对 Bot 为 read。
  - **快照写入纳入代数**（收尾修复）：`Brief` 先生成记忆段再写快照，清洗若插在两者之间，含固定旧版或已遗忘内容的结果会写回刚删掉的快照并沿用一小时。现在清洗与固定变化都推进快照代数 `snapGen`；`Brief` 生成前取代数，写快照时在 `verMu` 里比对，变了就作废重新生成（至多 3 次，仍被打断则这次不注入、不写快照）。回归测试 `TestBriefSnapshotForgetRace` 在生成之后、写快照之前触发遗忘。
- **S6 上手后端（`05177eea`；`reportFirst` `8912ee0a`）**：
  - **`Bot.onboarding` 字段**：除首轮提示词外，`GET /bots` 与 `GET /bots/{id}` 在首轮未结束且来自内置模板时也返回 `onboarding`（同样经台账反查），供 Web 空状态显示 `firstChat`；`bots` 上仍不加列。
  - **`reportFirst` 显式布尔**（`8912ee0a`）：`onboarding` 加 `reportFirst`，Web 的「先报告再动手」徽标据此显示，不再按文本匹配；只是模板的承诺，代码不强制。10 个新模板写 `true`，原有 4 个不写。
  - **首轮遇追问也顺延**：`checkMainTurn` 只在本回合不再追问（不触发「干了活没汇报」与承诺核查）时结束首轮；另要求主线 `idle`，只剩确认卡的 `awaiting_input` 顺延到下一个主人回合。首轮段位置是 `mainGuide` 之后、近况之前。
  - **`bug-repro` 用 `issue_labeled`**（`label: bug`）：计划没写它接什么事件；只有 `pr-review`（`pull_request_opened`）、`issue-triage`（`issue_opened`）与它带建议触发，其余靠例程。`docs-sync` 归 `general` 类。
- **S2、S5、S7 Web（`e19a03cc`）**：
  - **主线页内事项链接只改 `?item=`**：`/items/:n` 解析所属 Bot 后替换到主线 `?item=N`；已在主线页内时链接只改当前地址的查询参数，关对话框时有站内来源就后退，否则替换掉参数，免得来回跳页。
  - **事项列表一次读 50 条**，每组先显示 5 行，读满一页时组头写 `N+`，不做翻页；新建事项缺省「在做」。缓存另在 `attention.changed` 与被链接线程的状态变化时失效。409 `item_has_open_work` 时用现算 `openWork` 列清单并重拉事项。
  - **起手句为固定文案**：模板不带起手句；模板 Bot 2–3 句（有建议触发才有「帮我接上建议的触发」），手写 Bot 3 句。空状态另要求转录已到、没有在途或待发消息。
  - **新建 Bot 对话框直达主线，20 个上限提示改为 toast**：建好关对话框后直接进它的主线（首轮空状态）；超过 20 个专职 Bot 的 `warning` 改为 toast。模板搜索在多于 8 个时出现。
  - 建议处理后本地隐藏 15 秒，收件箱里的「已开始」toast 才带「去看看」；备忘恢复不弹确认（恢复前的文本也留一版，可以再换回来）；整理记录每页 30，相邻同 `runId` 并组。
  - **截图验收**：无头 Chromium 截有大量 glass 卡片的页面时，需加 `--force-gpu-mem-available-mb=2048`。
- **S8（`758f0503`）**：`TestE2EM49`（真实 orynd + 协调宿主 fakeomp + 假 Hindsight）：首轮规则段与主人回合后换段；事项的守卫、主人改动通知、CAS 冲突、自动回合出卡；巡视生成建议、开始后投进主线、主 Bot 默认不巡视；备忘版本与恢复；模板分类与 `onboarding`；私有日志列表与删除；整理清单。
- **S9**：protocol「M49：事项、主动与记忆、上手」章、features（事项、巡视与建议、新 Bot 的第一轮、记忆的整理记录与历史版本、私有日志、备忘历史、模板库）、README、两份调研报告的路线表。
