# M48 — 现场：跨 Bot「等你的 / 接下来」、Bot 主线右栏与侧栏 worker：实施计划

> 状态：已落地（2026-12-05）。协议见 [`protocol.md`](protocol.md#m48现场)「M48：现场」。来源：[`research/research-OrcaBots.md`](research/research-OrcaBots.md) 第 3 节与第 6 节的 C1、C2（主人 2026-12-05 拍板「按这个路线开始做 C1 和 C2」）。调研：后端数据源（建线程路径、卡片与通知、定时 / 触发 / 话题、apipolicy）、Web 落点（Space 右列、助手页、侧栏、收件箱、卡片、主线折叠、mock）、电脑状态与「能碰到什么」。

## Context

Bot 的工作散在收件箱、各条对话的输入坞、自动化页、项目设置和弹窗里，主人看不清「哪个 Bot 在等我、它派出去的活在哪、接下来会发生什么」。Orca 用一个工作项对象把这些串起来；我们先不建新对象（C3 另议），只把**已有事实源**聚合出来、放到对的位置：

- **左侧栏 = 导航**：Bot 下列它派出的 worker。
- **右栏 = 现场**：要你注意什么、接下来会发生什么。
- **收件箱 / 手机**：跨 Bot 的「等你的」与「接下来」。

原则：**只读聚合，不新增状态**。卡片的状态与作答仍归卡片自己（确认卡、守门人卡、ask）；聚合只读、深链、作答走原接口。

### 现状锚点（已核对代码）

- 建线程最终都落在 `threads.Service.Create`（`internal/threads/threads.go:183`）；`CreateParams` 没有 Bot 字段。能拿到 Bot 的路径：宿主工具 `create_thread`（`coord/tools.go:447`，`threadBotID`）、orb 内 `thread.create`（`coord/orbmethods.go:233`，继承调用方）、定时 `new_thread`（`schedule/loop.go:560`，`sc.BotID`）、GitHub 触发 `fire` / `startRelease`（`github/triggers.go:683`、`release.go:434`，`trig.BotID`）、fork 子线程（`threads.go:1390`）。Space 协调者的 `create_thread` 不是 Bot（`threadBot` 会把它错算成主 Bot，要先判 `kind`）。
- `thread_reports(report_to)` 会被消费删除，不能做归属来源；回填靠 `parent_thread_id` 指向的助手对话、`schedule_id`、`thread_issues`。
- 确认卡 / 守门人卡在回合进行中不把线程改成 `awaiting_input`（`threads/live.go` `Status`），只看线程状态会漏；待答卡的原文只在线程的 `pendingUi`（`thread.snapshot`），没有跨线程列表。通知表不能当唯一事实源（主人正看着时丢弃、去抖、保留期清理、没有 Bot 归属，一触作答只覆盖 2–3 个短选项）。
- 定时的 `botId` NULL 表示主 Bot，主人在项目里建的普通定时也会显示成主 Bot 的；「这个 Bot 的」要按 `handToAssistant || createdBy == 'agent' || 主线上的提醒` 判断。GitHub 触发只有按项目的列表，没有下次运行时间，`handToAssistant && enabled` 才算这个 Bot 的。研究话题没有 `botId`，只属于主 Bot。
- Web：Space 页 expanded 是 `ThreadScreen variant="coordinator" edgeRight={false}` + `aside w-80` 纸面（`SpacePage.tsx:279-296`），medium / compact 是「聊天 | 线程」标签，聊天层用透明 + `inert` 保活（不能 `display:none`）。**线程页没有右抽屉**，研究报告里「与线程页右抽屉一致」不成立，窄屏照 Space 做标签。
- 卡片 body（`ConfirmBody`、`SelectBody`、`GateReviewBody`…，`UiRequestCard.tsx`）的作答是回调，统一走 `answerUi(threadId, response)`（WS `ui.response`，不要求已订阅该线程）；外壳是输入坞语义，不能直接搬。
- 主线折叠在 `components/transcript/mainline.ts`（`foldSpeech`），可识别：`create_thread` 结果 `details.threadIds`、线程回报 `[Oryn thread report · automatic]`、确认结果 `[Oryn confirmation · automatic]`、工具结果 `{status:"awaiting_owner", confirmationId}`（工具名不固定）、`set_schedule`。
- 电脑一行状态：`useBotComputer`（只读库，不唤醒）+ `useLiveOrbs()` 的屏 `control` / `demo`；`screenStatus` 需要 `OrbScreen`，没有 `screens[]` 时要本地合成 main 项。
- 「能碰到什么」：联网、MCP、守门人档位与规则、GitHub、SSH、密钥、文件库都是全局的；按 Bot 区分的只有电脑绑定、技能白名单、私有记忆、自管理范围、`guardOwnBot` / `PinBot`、守门人按 Bot 的限额计数。工具组清单只能在后端算（`assistantToolSet` + `ToolDefs` + `splitTools`；**不要**调 `episodeGroups`，它会写库）。

## 计划作者定的默认（随实现可调，改动记入执行记录）

1. **worker 在侧栏两处出现是允许的**：侧栏的「线程」分区是全部工作线程的总表（按项目分组），「助手」分区是 Bot 视角；两者是不同的分区页签，不同时在屏。M48 只保证**同一屏上不重复**：右栏不列 worker，只给数量。
2. **收件箱角标计入「Bot 等你的」卡数**；托盘 `host-status` 口径不动。
3. **窄屏（medium / compact）**：Bot 主线页头下一行「聊天 | 现场」标签，照 Space；双段视口右段常驻现场。
4. **备忘与提醒搬进右栏**：页头的「备忘」「提醒」按钮去掉（同一样东西只一处）；右栏「备忘」可就地编辑（沿用 `NotesDialog` 的上限与保存），「接下来」里的主线提醒带「新建提醒」。「跟进」（研究话题）在主 Bot 的「接下来」末尾，带「管理」打开 `FollowUpsDialog`；页头的「跟进」按钮也去掉。
5. **聚合端点与「能碰到什么」端点对 Bot 一律 deny**（主人视角；守门人审查记录本来就对 Bot deny）。
6. **实时**：新增 WS 事件 `attention.changed`（无载荷，卡片挂出 / 解决、worker 状态变化时发，节流 1 秒）；Web 另在 `index.patch`、`schedules.changed`、`github.changed`、`bots.changed`、重连时失效。不靠轮询。

## 方案

### 1. 存储与线程归属（S1）

- 迁移 `0110_origin_bot.sql`：`threads.origin_bot_id TEXT REFERENCES bots(id)`（可空；**NULL = 没有 Bot 来源**，与 0106 `bot_id` 的 NULL = 主 Bot 相反，注释写明；主 Bot 存 `bot_primary`）；索引 `(origin_bot_id)`；回填：
  - `parent_thread_id` 指向 `kind='assistant'` 的线程、`forked_from_entry_id IS NULL`、`kind='work'` → 父的 `COALESCE(bot_id,'bot_primary')`；再递归一层 `thread.create` 的孙线程（深度 ≤3）。
  - `schedule_id` JOIN `schedules`，`hand_to_assistant=1 OR created_by='agent'` → `COALESCE(bot_id,'bot_primary')`。
  - `thread_issues` JOIN `github_triggers`，`hand_to_assistant=1` → 同上。
  - Down：先删索引再删列。回放测试照 `store/m47_test.go`。
- 写入点：`create_thread`（非 Space）、`thread.create`（继承调用方）、定时（同回填谓词）、GitHub 触发与发布（`handToAssistant`）、fork（继承源线程）。
- API：`Thread.originBotId`；`GET /api/v1/threads` 加 `originBot` 过滤（Go 内存过滤）。

### 2. 聚合端点（S2）

`GET /api/v1/assistant/attention?botId=`（省略 = 全部 Bot；主人专用），`coord/attention.go`：

```
waiting[]  {kind: confirm | gate | gate_queued | ask | desktop_ask | worker,
            botId, threadId, requestId?, confirmationId?, notificationId?, quickAnswer?,
            request?   // 原始 extension_ui_request（confirm / gate / ask），Web 用它渲染紧凑卡并经 ui.response 作答
            title, summary, createdAt}
running    {botId: 数量}           // origin_bot_id 且 working / provisioning
upcoming[] {kind: schedule | trigger | topic, botId, id, name,
            nextRunAt?             // 只有 schedule / topic 有
            event?, label?, repo?, lastRunAt?, runCount?}   // trigger：等待的事件
```

- **来源**：确认卡 / 守门人卡以 `assistant_confirmations` 为准（过滤 24 小时内、未过期），守门人排队以 `gate_reviews`（`queued`）为准；`request` 原文与 ask 卡取线程服务内存里的 `pendingUi`（实现时核实跨线程访问口；拿不到原文的项只给深链）；`desktop_ask_user` 取电脑 orb 的 `control.ask`；worker 取 `origin_bot_id` 且 `awaiting_input` / `error` 的线程。LEFT JOIN 开着的通知行补 `notificationId` / `quickAnswer`。
- **归属**：卡片所在线程 `kind='assistant'` 的 `COALESCE(bot_id,'bot_primary')`；排除 Space 协调者线程、已归档 Bot、已归档 / 隐藏线程；房间里的只读卡不重复计。
- **接下来**：定时按第 Context 节谓词、`enabled && nextRunAt` 排序；GitHub 触发一条 JOIN `projects` 取 repo 的跨项目查询，`handToAssistant && enabled`；研究话题只给主 Bot（`state=active`）。
- WS `attention.changed`（openapi `WsServerMessage`、`realtime`、`server.go`、Web socket、mock）。
- apipolicy：`getAssistantAttention` deny（domain `assistant`），计数测试同步。

### 3. 收件箱与手机（S3）

- `web/src/api/attention-queries.ts`：`useAttention(botId?)`，失效规则见默认 6。
- **紧凑卡**：把 `UiRequestCard.tsx` 的 body 组件导出（不改行为），新 `components/attention/WaitingCard.tsx`：标题（Bot 头像 + 名字 + 卡的动作）、摘要、作答区：
  - 有 `request` 且是 confirm / select / gate：复用 body，作答 `answerUi(threadId, response)`；
  - 只有 `quickAnswer`：复用收件箱现有的一触作答；
  - 其余（多问题 ask、表单、编辑器、desktop_ask）：「去处理」深链到该对话（`assistantThreadPath`），desktop_ask 深链到电脑页。
  - 已解决的卡收到 `attention.changed` 后离场（沿用 `useInboxPresence` 的进出动画写法）。
- **收件箱**：`you` 节之后新开「Bot 等你的」（卡片形态，键用 `confirmationId` / `requestId`），页面末尾「接下来」（定时按时间）与「在等的事件」（GitHub 触发）两段，不进 `INBOX_ORDER`。角标与空态计入 Bot 卡。`inboxStateOf` 不改。
- **助手分区入口**：`AssistantPane` 顶部一行「N 件等你」→ `/inbox`（只在 N>0 时），手机下沉侧栏同树。
- mock：attention 端点、夹具（每类卡至少一张、worker、定时、触发、话题）、`attention.changed`。

### 4. 侧栏 worker（S4）

- `AssistantPane` 在主线行 / 电脑行之下加「它派出的」分组：`useIndex` 精确选择 `originBotId === 当前 Bot` 的未归档工作线程，复用 `ThreadsPane` 的 `ThreadRow`（不传 `childMap`）；活的（`working / provisioning / awaiting_input / error`）在前按状态排序，其余按最近活动；默认显示活的 + 最多 3 条其余，末尾「再显示 N 个」（局部状态展开，复数 i18n）。
- 遵守链接 `textContent` 只等于标题的约束。没有 worker 时不渲染分组。

### 5. Bot 主线右栏（S5）

新 `components/assistant/BotSide.tsx`（照 `SpaceSide`），`AssistantThread` 在主线（`main === true`）时挂：

- **摘要**：「N 件等你 · N 个在跑」，「在跑」点击让侧栏该 Bot 的 worker 分组展开并滚入视野（compact 打开下沉侧栏）。
- **等你的**：`useAttention(botId).waiting` 的紧凑卡（与收件箱同组件）。
- **它的电脑**：一行状态（判定顺序：不用电脑 → 没有 / 已不在 → 录演示中 → 主人接管 / 等你操作 → 正在用 → 空闲 → 休眠 → 启动中 / 失败），共享电脑写明是共享的；点开 `botComputerPath`。不唤醒。
- **接下来**：定时（按时间，「明天 9:00」）→ 在等的事件（「等 owner/repo 有新 PR」+ 上次运行）→ 主 Bot 的研究话题（带「管理」）；主线提醒带「新建提醒」（`ScheduleDialog target={{mode:"thread"}}`）。
- **备忘**：就地显示与编辑 `main_notes`，底部可折叠。
- 布局：expanded `aside w-80`（`edgeRight={false}`，核对 Windows / Linux 自绘窗口按钮不丢）；medium / compact 「聊天 | 现场」标签，聊天层透明 + `inert` 保活，换 Bot 回到聊天；`BotLandingShell` 不挂。页头去掉备忘 / 提醒 / 跟进按钮。

### 6. 这个 Bot 能碰到什么（S6）

- `GET /api/v1/bots/{id}/reach`（`coord/reach.go`，deny）：`computer`（绑定、共享、屏、借用的 Profile）、`toolGroups[{name, tools[], loadedByDefault, note?}]`（电脑组未启动过时注「首次启动后出现」）、`skills{pattern, count}`、`memory{private}`、`web`（全局）、`mcp[{name, enabled, usable, untrusted}]`（全局，走 `MCPServers()`，不读 `mcp.json`）、`gate{mode, quotaHourly, totalQuotaHourly, ruleCounts}`（全局，不给规则明细）、`github{user?, agent?, automationIdentity}`、`ssh{hosts, allowAutomation}`、`secrets{names[]}`（只名字）、`enforced[]` / `advisory[]`（两栏说明，后端写一份表）、`warn[]`（联网开、`allow` 档、`toolRules` 有 allow、借了带登录态的 Profile、有 `allowAutomation` 的 SSH）。
- Web `BotReachCard` 插在 `BotComputerCard` 之后：电脑 → 凭据（写「能调用、拿不到值」）→ 守门人 → 两栏说明；全局项标「所有 Bot 共用」并链到对应设置页；只读。

### 7. 主线活动行（S7）

- `foldSpeech` 里从「幕后」拆出结构化事件，新 `MainlineRow` 类型 `kind: "activity"`，一行摘要 + chip，点开看原始项（`items` 仍含原始行，`rowOfItem` 定位不失灵）：
  - 派出线程：`create_thread` 结果 `details.threadIds` → 「派出了 <线程 chip>」；
  - 线程回报：`[Oryn thread report]` → 「<线程 chip> 完成 / 出错 / 等你」；
  - 出卡：结果 `status:"awaiting_owner"`（按结果识别，不按工具名）→ 「就 <动作> 问了你」；确认结果 → 「你批准了 / 拒绝了 / 已过期」；
  - 定时：`set_schedule` → 「新建 / 修改了定时 <名字>」。
- 只做渲染投影，不写回转录；流式中结果未到时显示占位；同一回合内连续事件合并成一行（如「派出了 3 个线程」）。没有结构化事件的幕后仍是原来的折叠行。

## 步骤

| # | 内容 | 验收 |
|---|---|---|
| S1 | 0110、写入点、回填、`Thread.originBotId`、`originBot` 过滤 | 回放测试；各写入点单测（含 Space 协调者不写、fork 继承、定时谓词） |
| S2 | attention 端点、WS 事件、apipolicy | 表驱动：每类卡、归属、排除规则、定时谓词、触发跨项目；API 测试 |
| S6b | reach 端点 | 主 / 专职 / 不用电脑三种 Bot；不调用 `episodeGroups`；不含凭据值 |
| S3 | 紧凑卡、收件箱两节、角标、助手分区入口、mock | vitest；截图 |
| S4 | 侧栏 worker 分组 | vitest；截图 |
| S5 | 右栏与窄屏标签、页头精简 | vitest；截图 1280 / 390 / 双段 |
| S6 | `BotReachCard` | vitest；截图 |
| S7 | 主线活动行 | `mainline` 单测（每类事件、合并、定位、流式占位）；截图 |
| S8 | `TestE2EM48`：Bot 派线程后 `originBotId` 与 attention；主人回合 / 自动回合出卡后 attention 与 WS 事件；作答后消失；定时与触发进 upcoming | `go test ./internal/server/ -run TestE2EM48` |
| S9 | protocol「M48」、features、README、调研报告 C1 / C2 标为已落地 | — |

## 非目标

- 工作项对象（C3）；巡视与记忆整理（C4）；首轮上手与模板（C5）。
- 改变卡片的状态机、过期规则或作答接口；通知表加 Bot 归属。
- 从「线程」分区隐藏 Bot 派出的线程。
- 按 Bot 的守门人 / 联网 / MCP 设置（全局设置的拆分另议）。

## 风险

- **聚合读内存 `pendingUi`**：控制面重启后卡会经 `restoreConfirmations` 重新挂出，中间窗口里聚合可能少一张；以卡片表为准兜底，只少 `request` 原文（仍可深链）。
- **右栏挤占宽度**：expanded 下聊天区少 328px；Space 已验证可用。截图核对 1280 下转录与输入坞。
- **活动行与旧行为**：`mainline.test.tsx` 的形状断言会变，按新行为更新；定位（命令面板命中、分享扫描）要回归。

## 执行记录

- **S1、S2、S6b 后端（2026-12-05，`fd2b4aa3`）**：
  - 线程归属：`0110_origin_bot.sql` 与写入点照计划。**定时口径从「agent 建」收紧为「agent 建且无 `space_id`」**（写入、回填与「接下来」同一谓词）：agent 建的 `new_thread` 定时只来自协调层的 `set_schedule`（orb 内 `schedule.*` 只能建 `thread` 模式），Space 协调者一定写 `space_id`、助手一定不写，而主 Bot 的定时 `bot_id` 存 NULL，只看 `created_by = agent` 会把协调者建的定时算成主 Bot 的。已知边界：删除 Space 时 `schedules.space_id` 被置空，那之后协调者的定时会算成主 Bot 的。发布哨兵建的线程照写入点写，但没记规则，不回填。
  - 「接下来」的定时另收「agent 建且 `bot_id` 非空」（专职 Bot 在别的线程上设的线程内定时）；主 Bot 在非主线线程上设的线程内定时与 orb 内定时分不开，不列（已知缺口）。GitHub 触发不计已归档的项目，`repo` 只在项目地址是 github.com 的 `owner/repo` 时给。
  - 待答请求的跨线程访问口是新加的 `threads.Service.PendingRequests()`（只看已加载线程的内存，不读库、不唤醒）。拿不到帧原文的 ask（重启后、orbd 重放前）按「对话 `awaiting_input` 且没有确认卡」给一项只有深链的兜底。共享电脑的 orbd 不支持多屏时，`main` 上的 `desktop_ask_user` 只算给主 Bot。
  - **通知按线程查而不是 LEFT JOIN**：一个线程可能有几条开着的 `input` 通知，要按请求 id 挑与卡片对应的那条，没有请求 id 的项（worker、兜底 ask）取最新一条；一次聚合内按线程缓存。通知只补 `notificationId` / `quickAnswer`，`notify.quickAnswerAPI` 导出为 `QuickAnswer` 供复用。
  - **新增响应字段**：`AttentionWaiting.reviewId`（`gate` / `gate_queued`）、`state`（worker）、`askKind`（`desktop_ask`）；`AttentionUpcoming.threadId`（线程内定时）、`projectId`（触发）。`running` 是 Bot id → 数量的对象；`gate_queued` 与 worker 没有 `requestId`。
  - `attention.changed` 的触发源比计划多两处：守门人卡排队与排队被拒（排队的卡没有卡帧，不经 `InputRequested`），以及电脑屏上 `desktop_ask_user` 的变化（`coord.OrbEvent` 比较快照，只在真变时发）。
  - **reach**：`secrets` 分 `names`（proxy，拿不到值）与新增的 `envNames`（env 模式以环境变量下发到 orb，电脑上读得到值，不能一并写成「拿不到值」）；联网开关只管 Bot 的对话（协调宿主的出站代理），不管它的电脑，`web_proxy` 一条与卡面都写明；SSH 全局主机对每个 Bot 的电脑都可达（经网关），不按 Bot 区分，项目主机不列。另加顶层 `profile{…, signedIn}` 与 `memory.enabled`；工具组的注是枚举 `after_first_start`。为了用合成主线行算工具表，`botMemoryOn` 改取行里的 `bot_id`。
- **S3、S4、S6、S7 Web（`0d65020a`）**：
  - **入口「N 件等你」含 worker，收件箱「Bot 等你的」节不含**：worker 本来就是收件箱「等你处理」节里的线程（行上另写派出它的 Bot），节里与角标都只计 Bot 卡，免得重复；助手分区顶部是跨 Bot 的总数，worker 也算在内。
  - 「Bot 等你的」只在不筛选或筛「等你处理」时出现，按项目分组时在最前。作答发出后卡先行离场，服务端仍列着就重新显示。
  - **英文 `inbox.pending` 文案变更**：「thread(s) need(s) you」改为「item(s) need(s) you」（待处理数里有了 Bot 卡）；中英空态说明都加上 Bot 的卡片，中文空态标题改为「没有需要你处理的」。
  - **「能碰到什么」的技能行不显示模式串**：只写「只装载 Oryn 内置技能与它自己的技能」（主 Bot 写「专职 Bot 的不装载」）与现有数量，不显示 `skills.pattern` 的 glob（接口仍返回）。
  - 活动行的定时事件除新建 / 修改外还认暂停、恢复、删除；结果出错或调用被打断的不算事件；每组最多 3 个线程 chip，其余「+N」。
- **S8（`b46b0027`）**：`TestE2EM48`（真实 orynd + 协调宿主 fakeomp）：专职 Bot 派出线程的 `originBotId`、`listThreads?originBot=` 与 fork 继承；待答 worker 只进它的「等你的」；回合进行中的确认卡立即出现（带 `request` 原文）、发 `attention.changed`、作答后消失；守门人卡与排队的卡归该 Bot，拒绝后排队的亮出；主 Bot 用 `set_schedule` 建的定时进「接下来」且跑出的线程归主 Bot，主人建的不进、没有归属；交给专职 Bot 的 GitHub 触发进它的「接下来」；reach 不含密钥值、不改主线已加载的工具组；Bot 经 `oryn` 调两个端点被拒。
- **S5 Bot 主线右栏**：
  - **并排时不重复**：主线自己输入坞里的卡与在等你 / 出错的派出线程不成卡，各写一行计数（后者点开展开侧栏分组），摘要仍计入；窄屏「现场」标签全部列出。原因：第一版截图里同一张守门人卡左右并排出现两次。
  - **已暂停的提醒**：「接下来」只列有下次时间的，所以另加一行「N 个提醒已暂停」打开 `RemindersDialog`，否则暂停后无处恢复。
  - 主 Bot 的「跟进」组总在（页头按钮去掉后它是唯一入口）。
  - 电脑行「还没有电脑」改为「还没开过，第一次用时创建」（共享电脑尚未创建时与「共享」标记连读不矛盾）。
  - 页头的备忘 / 提醒 / 跟进按钮与 `NotesDialog` 删除，`RemindersDialog` 移到 `components/assistant/`；设置页 `BotNotesCard` 不变。
  - **双段视口验收**：桌面 Chromium 158 上 `Emulation.setDisplayFeaturesOverride` 被接受但不产生两段（`viewport.segments` 仍是 1 段），改用 `Emulation.setDeviceMetricsOverride` 带 `displayFeature`（竖向、居中、铰链 20px）注入。1180 与 900 宽两组实测：聊天 `[0,580]` / `[0,440]` 恰在第一段内，现场 `[600,1180]` / `[460,900]` 恰从第二段开始，都不跨铰链，不出标签；截图 `primary-dual-1180.png`、`researcher-dual-900.png`。`AssistantPage.test.tsx` 补了双段布局用例。
- **S9**：protocol「M48：现场」章、features（收件箱、「现场」、主线活动行）、README、两份调研报告的路线表。
