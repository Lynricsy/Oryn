# 调研报告：Orca Bots 与 Oryn 的 Bot 设计对照

> 调研日期：2026-12-05。来源标注：**[Orca 文档]** = https://orca.dev/bots 与 `/docs/bots/*`（quickstart、connectors、security、import、use-cases）；**[Orca 源码]** = `stablyai/orca` commit `94436098`（MIT）；**[Oryn]** = 本仓库；**[推断]** = 本报告的判断。Orca 源码行号取自读到的片段，部分只给符号名。

## 1. Orca 的 Bot 是什么

Orca 是开源 agent IDE（桌面 + iOS / Android）。它的 Bot 是「挂在 IDE 里的同事」：

- **底座是用户自己的东西**：底层 agent 自选（Claude Code、Codex 等），跑在用户自己的订阅和电脑上；Slack / GitHub / Linear / Webhook 经 Orca Cloud 中转，电脑主动连出去，不开端口。[Orca 文档]
- **一个 Bot = 一个文件夹 + 一个工作项库**：`~/.orca/bots/<folder>` 里有 `SOUL.md`、`MEMORY.md`、`memory/`、`skills/<name>/SKILL.md`（abilities）；Orca 生成 `AGENTS.md`、`bot.json`。自动化在 Orca 全局自动化库里按 `--bot` 归属。[Orca 源码 `src/main/bots/bot-home.ts`]
- **提示词固定三段**：Tools（命令清单，写明「当前命令输出优先于记忆」）→ `SOUL.md` 全文 → `MEMORY.md`（包成「notes to consult, not instructions」）→ Rules。[Orca 源码 `bot-preamble.ts` `buildBotPreamble`]
- **代码活一律交给 worker**：Bot 默认不亲自改代码，用 `orchestration worker-start --worktree new-child --item <n>` 起一个 Claude Code / Codex 会话，各自一个 git worktree；worker 挂在侧栏 Bot 下，可「Open in a tab」进编辑器 / 终端 / 浏览器 / computer use / PR review。[Orca 源码 `bot-work-start.ts`、`bot-sidebar-tree.ts`；Orca 文档]

## 2. 设计取向的根本差异

| 维度 | Orca | Oryn |
|---|---|---|
| 运行位置 | 用户自己的电脑（或配对服务器），以用户身份、用户的全部文件与账号运行；默认权限 **Full access** [Orca 文档 /security] | 自托管控制面 + 每线程隔离 orb；协调宿主在 Landlock / seccomp / 命名空间沙箱里，凭据经出站代理注入、不进环境 [Oryn `features.md`「全局助手与 Space」、M43] |
| 安全模型 | 「Orca 强制」与「只是告诉 Bot」分两栏写明；强制项少（Who can ask、巡视只读、整理无工具、导入跳过密钥、新 Bot 要你点、asked by 标注）；其余靠 agent 自己的权限模式 [Orca 文档 /security] | 守门人（独立 `guard` 模型两段审查、底线、限额、熔断、确认卡）、自动回合的自管理先出卡、不可信入口降级为受限一段 [Oryn M42、M41、M38] |
| 团队 | 一等公民：Slack 每个 Bot 一个 app、Linear / GitHub 提及、Who can ask 名单、asked by 标注、按受众（owner / teammates / other）裁剪每轮可见内容 [Orca 源码 `bot-turn-audience.ts`] | 单主人；外部只有令牌 API 与 Webhook，按不可信处理 [Oryn M38] |
| 记忆 | 可编辑 Markdown；夜间整理（无工具，Orca 校验后写盘，可逐行 Undo） | Hindsight：主人记忆（主题、事实、出处、可让事实失效）+ 专职 Bot 私有工作日志 + `main_notes` [Oryn M16-M17、M44] |
| 说话方式 | 普通 agent 聊天，配无人等待时的静默标记 | 主线默认沉默，只有 `tell_owner` 进视线，其余折进「幕后」[Oryn M41] |
| **工作的组织** | **工作项（Items）是中心**：编号、状态、事件流、与 worker / PR / 自动化的链接，Home 面板与活动行都由它投影 | **没有工作项**：工作线程、项目待办、确认卡、守门人卡、研究话题各有各的 id 与状态，散在收件箱、转录、自动化页、项目页、设置 |

**核心结论 [推断]**：两边的差距不在「Bot 能做什么」，而在「主人怎么看清 Bot 在做什么」。Oryn 在隔离、凭据、守门人、每 Bot 一块屏、房间仲裁、演示学技能上明显更重；Orca 用一个「工作项」对象把承诺、提问、worker、PR、自动化串起来，所以它的 Home 面板、聊天活动行、手机 Needs you、Up next 都是同一份数据的不同投影。Oryn 缺的正是这个对象。

## 3. UI 上可以借鉴的

### 3.1 Bot 页右侧面板（Home / Connectors / Chats / Files）

Orca 的 Bot 页 = 左聊天 + 右面板。Home 头部「1 needs you · 2 working」，下面按 **Needs you / In progress / Planned / Closed**（源码里还有 Waiting、Snoozed、Stale）分组列出带编号的工作项，最后是 **Automations**（名称 + 触发条件 / 时间）。[Orca 文档截图 `needs-you.webp`；Orca 源码 `bot-item-groups.ts`]

Oryn 现状：

- **右栏本来就有，规则是「右栏 = 这个对象的现场」**：工作线程的右栏是工程面板（信息 / 改动 / 文件 / 终端 / Portal / 桌面 / Artifacts）[Oryn `features.md`「工程面板」]；Space 页右侧 320px 纸面自上而下是进度图 → 定时 → 线程四段（需要你 / 运行中 / 已停下 / 近 7 天已归档）[Oryn `docs/design/ui-redesign.md`「Space 空间」]，已经和 Orca 的 Home 同构。
- **唯一没有右栏的是 Bot 主线**（协调者变体）：页头 + 转录 + 输入框，备忘 / 提醒 / 跟进各是动作菜单里的一个弹窗；等主人的卡只在发起它的转录里，Bot 的定时在设置 → 自动化页且不能按 Bot 筛选，GitHub 触发在项目设置。[Oryn `AssistantPage.tsx`、`lib/inbox.ts:36` 排除助手对话、`ScheduleRow.tsx`]

**借鉴**：不是照搬 Orca 的四个页签，而是把 Space 右列的做法补到 Bot 主线上，只要一列「现场」、不分页签。

**左右分工**（与 Orca 一致，同一样东西只出现在一处）：左侧栏管**导航**——去哪里：主线、助手对话、房间、电脑，以及它派出的 worker（见 3.4，任何页面都能直接进 worker 的工作区）；右栏管**现场**——要你注意什么、接下来会发生什么。Orca 的 Home 也不列 worker，worker 在侧栏，Home 列的是工作项。所以右栏不再单列「在跑的」，只在顶部一行摘要「1 件等你 · 2 个在跑」，点「在跑」展开侧栏里该 Bot 的 worker。

右栏判断标准：聊天时想瞟一眼、会随时变化、属于这个 Bot、点进去就能处理。自上而下：

- **等你的**：这个 Bot 的待答确认卡、守门人卡、ask 卡、`awaiting_input` 的 worker；深链回原卡，按钮走原审批接口。worker 只有在等你时才在这里出现一次。
- **它的电脑**：屏的状态（空闲 / 休眠 / 正在用 / 主人接管 / 录演示中），点开进电脑页。这是 Oryn 独有、Orca 没有的一块。
- **接下来**：分两种时间语义，不混排：
  - **定时**：有 `nextRunAt`，按下次运行时间排，写「明天 9:00」。
  - **在等的事件**：GitHub 触发是事件驱动的，只有 `event`、`label`、`lastRunAt`、`runCount`，没有下次运行时间 [Oryn `schema/openapi.yaml` 的 `GitHubTrigger`]；写「等 owner/repo 有新 PR」，附上次运行时间，不进时间排序。
  - 研究话题与（C4 之后的）巡视建议放在这一段末尾。
- **备忘**：`main_notes`，现在藏在菜单弹窗里，放到底部可折叠。

不放的：Orca 的 Connectors（是配置，进设置 → Bots 详情）、Chats（左侧栏已列主线、助手对话与房间）、Files（页头已有文件库按钮）；persona、模型、守门人档位等设置；记忆全文（长，放设置页）。窄屏不做右栏：页头一个按钮开右侧抽屉，与线程页的右抽屉一致。

### 3.2 聊天里的结构化活动行

Orca 聊天里有一行行的「Added and moved X to In progress」「Linked acme/web#1287 to X」「Asked you about X」，工作项、worker、PR 渲染成可点的 chip。它们**不是模型输出**，而是工作项事件流的展示投影：同一次写入的多个事件折成一个动作（`ask / done / move / link / update`），往返不算 move，再按动作选一句翻译好的整句；Bot 读不到这些行。[Orca 源码 `bot-item-note-acts.ts`、`bot-item-note-lines.ts`]

Oryn 现状：主线用 `foldMainline` 把过程整块折进「幕后」，派工是带原始 JSON 的工具卡。[Oryn `mainline.ts`、`tool-render/tools/oryn.tsx`]

**借鉴**：保留「默认沉默」，但把幕后里的结构化事件（派出线程、线程回报、关联 PR、出卡问你、建 / 改定时）渲染成一行摘要 + chip，点开再看原始工具卡。

### 3.3 手机「Needs you」与「Up next」

Orca 手机端首屏是跨 Bot 的 **Needs you**：每行一个问题，选项是行下的 chip，一键作答；答案先扣住、显示 Undo toast，过了窗口才发出（因为「no host can take an approval back」）；问题带 `questionId`，Bot 已改问别的就返回 `item_changed`。**Up next** 列出巡视建议（Start / Dismiss）与即将运行的自动化。[Orca 源码 `needs-you-held-answers.ts`、`MobileBotUpNext.tsx`]

Oryn 现状：推送上的一键作答已经很扎实（批准 / 拒绝、是 / 否、2–3 个选项单选，后台调用 `notifications/{id}/answer`）[Oryn `docs/mobile.md`]；但没有跨 Bot 的「等你的」页，收件箱不收助手对话的卡，也没有按 `nextRunAt` 排序的「接下来」。

**借鉴**：收件箱（含手机下沉侧栏）加「Bot 等你的」一组，聚合所有 Bot 的待答卡；加一个跨自动化的「接下来」视图：定时按 `nextRunAt` 排序，GitHub 触发单列为「在等的事件」（事件驱动，没有下次运行时间）。数据都已在库里，不需要新协议。答案「先扣住 + 撤销」可用于批准类按钮。

### 3.4 侧栏：worker 挂在 Bot 下

Orca 侧栏 Bot 下列它的聊天，聊天下挂它的 worker 工作区，活的优先、其余「Show N more」。[Orca 源码 `bot-sidebar-tree.ts`]

Oryn 现状：Bot 派出的工作线程与主人自己开的混在线程分区里；`Thread` 没有「由哪个 Bot 派出」的字段，只能经 `thread_reports.report_to` 间接反查。[Oryn `schema.d.ts` 的 `Thread`、`ThreadsPane.tsx`]

**借鉴**：建线程时记 `origin_bot_id`；助手分区当前 Bot 下列它派出的 worker，活的在前、其余「再显示 N 个」。这是 worker 唯一的列表位置，右栏只给数量摘要。

### 3.5 安全说明的写法

Orca 设置页有 **What it can reach**（按连接器与权限算出，Full access 或开了 Google 时标红），文档把「Orca 强制」和「只是告诉 Bot」分两栏。[Orca 源码 `bot-access-reach.ts`；Orca 文档 /security]

**借鉴**：Bot 详情加一张「这个 Bot 能碰到什么」：电脑绑定、能用的凭据（GitHub、SSH、MCP、密钥名）、守门人档位、哪些规则是控制面强制的、哪些只写在 persona 里。Oryn 的强制项比 Orca 多，现在却没让主人看见。

## 4. 功能上可以借鉴的

### 4.1 工作项（跨线程的承诺与交付物）

Orca 的 `items` 表：全库自增 `number`（#41，永不复用）、`owner_bot_id`、`title`、`done_means`、`status ∈ planned | working | waiting | needs_you | done | canceled`、`question_event`、`snoozed_until`；`item_links(kind ∈ dispatch | pr | url | file | automation)`；追加式 `item_events`（actor 区分 bot / owner / orca，`mail owed|sent` 表示还欠不欠所属聊天一封通知）；`version` 乐观并发；worker 与 PR 状态**读取时现算，不复制到 item 上**。[Orca 源码 `bot-items-schema.ts`、`bot-items.ts`]

纪律写在规则里，关键几条由代码强制：

- 每个交付物、主人在意的决定、每一个承诺都要有 item；工作状态（PR 号、SHA、worker id）放 item，不放记忆。
- Needs you 必须带问题；`waiting` 必须写明在等什么（≤200 字）；有打开的 PR、活的 worker 或活的 wait 时不能 `done`，除非 `--force --reason`。[Orca 源码 `bot-items-edits.ts`、`bot-item-close-guard.ts`]
- 所有 worker 撞到用量上限时，Orca 自己把 item 置为 waiting（actor = orca）。

**对 Oryn [推断]**：M40 已经有「说到做到」的机制（回报不丢、提醒、意图日志），但**跨线程的承诺和交付物**本身没有对象：「这周把 X 修好并合并」这类事可能跨多个工作线程、几次回报和一个 PR，现在只能散在主线消息与备忘里。工作项只该承担这一块：编号、`done_means`、`dispatch` / `pr` 链接、事件流与关闭守卫。

**边界**：确认卡、守门人卡、ask 卡已经有各自的状态机与审批动作（过期、至多执行一次、底线、限额），工作项**不复制也不接管**它们的状态；需要时只以链接引用（「这个事项正在等某张卡」），「等你的」列表仍从卡片自身的事实源读取。否则会出现两套状态，卡片批了而事项还停在 Needs you 之类的不一致。

### 4.2 Needs you 的结构化提问

Bot 写 `--ask '<≤140 字、以 ? 结尾>' --option … --recommended <n>`（最多 5 问、每问 8 个选项、可多选）；写入后 Orca 检查「选项写在正文里 / 没有问号 / 问题太长 / 术语」只回一句 Tip，不拦截；主人的回答就是一条评论，回到 Bot 的聊天并把 item 拉回 In progress。[Orca 源码 `bot-item-ask.ts`、`bot-item-ask-advice.ts`]

**对 Oryn**：借鉴的是提问的**形状**——ask 卡（`ui_request`）加「推荐项」，写入时对「选项写在正文里 / 没有问号 / 太长」回一句 Tip；状态与审批仍归卡片自己，沿用已有的推送一键作答。

### 4.3 Look around（定时只读巡视 → 建议清单）

- 默认工作日 8–20 点每 4 小时一次；首次对话之后才开始；只补当天、离上次 1 小时内跳过；用量上限期间暂停。
- **只读是代码强制的**：命令白名单（`gh pr|issue|run view/list`、`git log/diff/status`、`bot item list` 等），拒绝管道、`$(…)`、重定向、危险参数，再叠加 agent 的只读启动选项。拒绝文案：「Looking around can only read. Suggest this as a next step instead.」
- 产出是 `bot suggest --title --why --ask [--link]`：按链接去重，被拒的 30 天内不再出现、未处理的 3 天后丢弃。[Orca 源码 `bot-look-around-*.ts`]

**与现有的关系**：这不是新能力，是 M26 后台研究的延伸。M26 已有四条管线：公网话题跟进、自动挖掘、内部关联（工作线程有新消息时至多每 2 小时找跨线程的矛盾、重复、卡住）、MCP 检查（每 60 分钟看邮件、日历等）；来自外部的发现交给工具受限的主线（只读 + `tell_owner`），与 Orca 的代码强制只读同一思路。[Oryn `features.md`「后台研究」] 差别有三处：

- **视角**：M26 问「话题有没有新东西、线程之间有没有矛盾」；Orca 问「什么在等主人」（等评审的 PR、失败的 CI、卡住的事）。
- **对象**：M26 只给主 Bot；Orca 按 Bot 跑，看的是这个 Bot 负责的范围。
- **出口**：M26 的发现进主线自动消息，由主线决定说不说；Orca 的是一张可点的建议清单（开始 / 不要了），拒绝过的 30 天内不再提。

**借鉴**：在 M26 里加一条「工作现场」管线（看 Bot 负责的项目：失败的 CI、等评审的 PR、卡住的工作线程、到期待办），允许按专职 Bot 开；加一个「建议」出口，显示在右栏「接下来」，记住被拒的建议。复用现有的引擎、预算与受限一段，不另起调度。

### 4.4 记忆整理可审可撤

Orca 夜里整理：会话**无工具**（只回草稿），Orca 校验上限（索引 ≤60 条、新增 ≤6 条）后写盘；先写 `memory/` 再改 `MEMORY.md`，「丢掉的行总在别处留着」；每次改动记在 Bot 自己改不到的历史文件里，可逐行 Undo；Bot 删事实只能走 `memory forget`，别的方式删掉的行会被加回去。[Orca 源码 `bot-memory-tidy-up*.ts`、`bot-memory-history.ts`、`bot-memory-readd-guard.ts`]

**与现有的关系**：Oryn 的记忆比 Orca 厚。Orca 每个 Bot 只有一份 `MEMORY.md`；Oryn 有三层：主人记忆（Hindsight `oryn-owner`，所有 Bot 共享，每天整理出「主人画像」加至多 12 个动态主题，设置页能看主题、事实、出处，能让事实失效、按来源遗忘）、专职 Bot 的私有工作日志（`oryn-bot-<短 id>`，最近 5 条进提示词）、每个 Bot 的主线备忘 `main_notes`。[Oryn `features.md`「主人记忆」、M44] 缺的是**看得见、撤得回**：

- 每日整理没有「这次改了什么」，也不能撤销；Orca 每次改动都有记录、可逐行 Undo。
- 私有工作日志没有界面，只能随导出带走。
- 备忘整体改写，不留旧版。

**借鉴**：每日整理加改动清单与撤销；私有工作日志补浏览与删除；`main_notes` 保留最近几版。都挂在现有模块上，不新增记忆体系。

### 4.5 首轮上手

Orca 在「第一条主人消息处理完之前」每轮附加 `FIRST_RUN_RULES`：刚建好只问一句「先做什么？」，不自我介绍、不列能力；主人回答后立刻做一小块真实工作并用几行展示；连接器到用时一次一个地提；做完再把一句用途和 `## How I work` 写进 SOUL。[Orca 源码 `bot-preamble.ts`]

**借鉴**：新 Bot 的主线首轮附加同类规则，做完后用 `update_profile` 写一句用途、用 `update_main_notes` 写工作方式（自动回合照旧出卡）。

### 4.6 模板写法

24 个模板，字段有 `firstChat / watches / does / reports / connectors / schedules[] / events[] / skills[] / example[2]`；13 个共享技能；「先报告、你说了再动手」写进每个模板的提示词与技能，不是通用开关；定时创建时关闭，事件触发只在首轮**提议**（因为要主人才知道是哪个仓库、哪个频道）。[Orca 源码 `bot-templates.ts`、`bot-template-create.ts`]

**借鉴**：M47 的 4 个模板扩到十来个面向开发的（CI 失败分诊、PR 评审、依赖升级、发布说明、文档同步、周报、Issue 分诊），沿用已有的「例程导入后暂停」；模板加 `reports`（什么时候报告）与「要接什么触发」，在首轮提议建 GitHub 触发。

### 4.7 其它小点

- **asked by**：判定不靠模型（来自会话启动时记录的发起人）。Oryn 是单主人，暂无用处；若以后接团队入口再做。
- **外来文本围栏**：`fenceQuotedText` 用比内容里最长 `>` 串更长的围栏，内容无法提前闭合。Oryn 的 `<untrusted-…-content>` 数据块思路相同，可核对一下是否防得住内容里伪造闭合标签。[Orca 源码 `quoted-text-fence.ts`]
- **Bot 提议建 Bot**：Orca 要主人点「Create bot」；Oryn 自动回合出确认卡，已经更严。

## 5. 不建议照搬的

- **Bot = 文件夹 + Markdown**：Oryn 的 persona、技能、备忘是服务端对象，有版本、确认卡与守门人保护，换成文件会丢掉审计。可读可改的直观性用 4.4 的界面补。
- **默认 Full access、以主人身份做一切**：与 Oryn「凭据不进环境、隔离 orb」的基本立场相反。
- **Slack / Linear 入口与 Who can ask**：成本最高，而且会打破单主人假设（谁的话能指挥 Bot、谁能批准）。要做得先单独定团队模型；在此之前，GitHub 触发 + Webhook + Telegram 作答已覆盖单人场景。
- **导入靠 LLM 读旧 app 的文件夹**：Oryn 是服务端，没有「本机」可扫；M47 的「导出提示词 + JSON 包 + 台账」更确定。

## 6. 融入路线 [判断]

3.1–3.4 需要的数据大多已有事实源：待答卡（`assistant_confirmations`、`gate_reviews`、`ui_request`）、`awaiting_input` 的线程、`Schedule.botId` / `nextRunAt`、`GitHubTrigger.botId`、研究话题。所以先做**只读聚合**，深链回原卡片、沿用原有的审批动作；编号工作项放到后面，只管跨线程的承诺与交付物。

| 阶段 | 内容 | 依赖 |
|---|---|---|
| **C1 等你的与接下来（只读聚合）** | **已落地（2026-12-05，M48）**，见 [`plan-m48.md`](../plan-m48.md) 与 [`protocol.md`](../protocol.md#m48现场)「M48：现场」。收件箱与手机的跨 Bot「等你的」（深链到原卡片、按钮走原审批接口，不新增状态）；跨自动化「接下来」（定时按 `nextRunAt`，GitHub 触发单列为「在等的事件」）；派出线程记 `origin_bot_id`（聚合与侧栏都要用）。实现时定时口径收紧为「交给助手，或 agent 建且无 `space_id`」；`GET assistant/attention` 与 WS `attention.changed`（节流 1 秒）只给主人 | 现有数据 |
| **C2 Bot 主线右栏 + 侧栏 worker** | **已落地（2026-12-05，M48）**，见 [`plan-m48.md`](../plan-m48.md) 与 [`protocol.md`](../protocol.md#m48现场)「M48：现场」。左侧栏当前 Bot 下列它派出的 worker（worker 唯一的列表位置）；Bot 主线右栏一列「现场」（摘要「N 件等你 · N 个在跑」/ 等你的 / 它的电脑 / 接下来 / 备忘），即 C1 聚合按 Bot 过滤，不分页签、不重复列 worker；Bot 详情「这个 Bot 能碰到什么」（`GET bots/{id}/reach`，代码强制 / 只写在提示词里两栏，密钥只给名字）；聊天活动行先覆盖现有结构化事件（派出线程、回报、出卡、建 / 改定时） | C1 |
| **C3 工作项（承诺与交付物）** | **已落地（2026-12-05，M49）**，见 [`plan-m49.md`](../plan-m49.md) 与 [`protocol.md`](../protocol.md#m49事项主动与记忆上手)「M49：事项、主动与记忆、上手」。产品名「事项」（代码 `workitems`、工具 `item_list` / `item_add` / `item_update`，按需组 `items`）：全库编号、`doneMeans`、链接（线程、PR、网址、文件、待办、定时、卡片）、事件流、版本 CAS；只存 Bot 声明的 5 种状态，「在等你」、线程与 PR 状态读取时现算（没读到的 PR 记「未读取」）；关闭守卫（done 与取消都管，`force` 须带理由）；自动回合里强制关闭、取消主人建的、重开主人取消的出确认卡；`create_thread` 可挂事项；主人改动以 `[Oryn item · automatic]` 通知 Bot 并重投；右栏「在做的 / 计划的 / 已关闭的」、事项对话框、`/items/:n`、活动行 | C2 |
| **C4 主动与记忆（延伸 M26 / M17 / M44）** | **已落地（2026-12-05，M49）**，见 [`plan-m49.md`](../plan-m49.md) 与 [`protocol.md`](../protocol.md#m49事项主动与记忆上手)「M49：事项、主动与记忆、上手」。「工作现场」管线改为不调模型的巡视（`internal/patrol`，每 30 分钟按规则：PR CI 失败或绿了不合、线程出错或卡住、定时失败、事项没动静），专职 Bot 默认开、主 Bot 默认关，与后台研究开关无关；建议进「接下来」，被拒 30 天、开始过 14 天不再提，「开始」以不算主人原话的自动消息投进主线。每日整理留改动清单（可撤的撤销、不可撤的写明），主题文本留本地版本可固定，任何遗忘后清空全部版本正文；私有工作日志列表与删除；备忘留最近 10 版可恢复 | C2 |
| **C5 上手** | **已落地（2026-12-05，M49）**，见 [`plan-m49.md`](../plan-m49.md) 与 [`protocol.md`](../protocol.md#m49事项主动与记忆上手)「M49：事项、主动与记忆、上手」。`bots.first_run` 与首轮规则段（只问先做什么、做一小块、触发一次提一个且主人同意才建，主人第一个回合结束后换段）；`oryn.bot` 加可选 `onboarding`（`firstChat`、`reports`、`reportFirst`、建议 `triggers`，不可信数据，不自动建）；模板扩到 14 个并分类；Web 首轮空状态与起手句 | 可独立 |

C1 不改任何状态机，风险最低、收益立见；C5 不依赖其它阶段，可以并行。

## 7. 需要主人拍板的

1. **要不要引入「工作项」对象**（C3）。范围限定为跨线程的承诺与交付物，不接管卡片状态；在 C1、C2 落地后再看主线里还有多少承诺没处安放，再决定。**结论（2026-12-05）**：做，与 C4、C5 一起排进 M49；产品上叫「事项」，卡片只以链接引用，不并入其状态。
2. **团队入口（Slack / Linear、Who can ask）做不做**。建议暂不做。
3. **巡视给哪些 Bot**：只给专职 Bot，还是主 Bot 也合并进现有后台研究。**结论（2026-12-05）**：专职 Bot 默认开（只在派出过线程、有定时或有事项时才跑），主 Bot 默认关（已有 M26 的内部关联与 MCP 检查）；每个 Bot 可在 Bot 详情里单独开关。巡视不调模型，所以不并进后台研究，也不受它的总开关管。
