# M44 — 专职 Bot（B3）：多 Bot、各自的主线与记忆、定时归属、电脑绑定：实施计划

> 状态：实施中（2026-12-04）。来源：[`docs/research/research-GrokBotFamily.md`](research/research-GrokBotFamily.md) 4.1、4.4 与第 6 节的 B3；E3、E4 已定，见第 7 节。前置：M41（[`plan-m41.md`](plan-m41.md)，主 Bot）、M42（[`plan-m42.md`](plan-m42.md)，守门人）。
> 调研底稿：`agent://B3MainThread`（主线与主 Bot 的单例假设）、`agent://B3Schedules`（自动来料、定时、通知、守门人）、`agent://B3Computer`（助手的电脑与桌面）、`agent://B3MemoryWeb`（记忆、Web、原生壳）。Core 行为核对自 `Lynricsy/oryn-core@oryn-v19.2.0-7`。
> 行号只作提示，动手前按符号重读。本文自包含。工作区由多个会话共用，提交时只带本步骤改的行。

## Context

### 核心问题

M41 把全局助手变成了主 Bot，但「只有一个 Bot、一条主线」写死在很多地方：库里的唯一索引、`GetPrimaryBot` 这一个入口、`coord` 上的单份内存状态，以及全账号一份的备忘、收件、技能、电脑和记忆 bank。B3 要让主人拥有多个专职 Bot（同事）：

1. 每个 Bot 有自己的主线（分段运行，用 `tell_owner` 说话）、备忘、技能和私有记忆。
2. 自动来料能交给指定的 Bot。
3. 电脑可以按 Bot 绑定，绑定的电脑不可用时报错，不悄悄换一台。
4. 守门人按 Bot 审查和计数。

工具、`oryn` 技能、MCP 和文件库仍是账号级共享。

### 现状锚点（已核对代码）

- **唯一性**：
  - `threads_main` 保证全库至多一条 `main = 1`（`0041_assistant_m19.sql:50`）。
  - `bots_primary` 保证全库只有一个主 Bot（`0094_bots.sql:21`）。
  - `threads` 表没有 `bot_id`。
  - `GetMainThread` 的实现是 `SELECT … WHERE main = 1`（`queries/assistant.sql:77`）。
- **coord 的单份状态**：
  - `Service` 上的 `mainID`、`mainEp`、`restrict`、`inbox`、`promiseKey`（`coord.go:175-190`、`main.go:274-366`、`restricted.go:57-203`）。
  - `EnsureMain(ctx)` 全库只建一条主线（`spaces.go:274-305`）。
  - `keepWarm` 只让这一条常驻（`coord.go:353`）。
  - `isMain` 只看 `row.Main == 1`（`main.go:73`）。
- **取 Bot 的入口只有「取主 Bot」**：
  - `bots.Primary` / `Speech`（`bots/bots.go:41,76`）。
  - coord 里的调用点：`bot.go:49,66,75,119`、`tell.go:84,185`、`gate.go:258`、`profile.go botIdentity`。
  - 其它调用点：`notify/avatar.go:80`、`notify/notify.go:603`、`api/main_messages.go:49`。
  - 搜索触发器写死 `bots b WHERE b.is_primary = 1`（`0095_main_speech_search.sql:37`）。
- **备忘**：`assistant_settings.main_notes` 是单行单列（`main.go:80-123`）。
- **收件**：
  - `assistant_inbox` 没有 `bot_id`。
  - `PostToMain` / `PostFinding` 投进收件，`flushInbox` 再投给唯一的主线（`main.go:452-560`）。
  - 收件来源有三处：定时 `schedule.handOff`（`schedule/loop.go:795`）、GitHub 触发 `github/tasks.go:426-449`、研究 `restricted.go:92`。
  - 三处都在 `server.go:481,516` 接到 `Coord.PostToMain`。
- **定时**：
  - `schedules` 没有 Bot 归属，只有 `hand_to_assistant` 布尔（`0066_schedule_webhooks.sql:50-90`）。
  - `paused_reason ∈ user|failures|archived|done`，项目归档时暂停、恢复时取消暂停，已有先例。
  - 主线提醒就是 `mode = thread` 且 `thread_id = 主线` 的定时，按线程判断（`schedule/service.go:830-875`）。
- **线程回报与 M40**：
  - `thread_reports.report_to`、`host_tool_intents.thread_id` 都按线程 id 存，天然支持多主线。
  - `recovery.go:40` 与 `promise.go:83` 只认 `mainID`。
- **技能**：
  - Bot 技能下发为 `skills/bot-<name>/SKILL.md`，由 `bots.SkillFiles` 产出，只含主 Bot 的技能。
  - 协调宿主每个对话一个 omp 进程，以 `--skills <白名单>` 启动（`orbdrt/coordinator.go:174-184`）。
  - Core 把 `--skills` 当作 `includeSkills` 覆盖，按 glob 匹配技能名。`skill://` 只解析已加载的技能（`oryn-core packages/coding-agent/src/main.ts:1946`、`extensibility/skills.ts:374`、`internal-urls/skill-protocol.ts:70-90`）。
  - 2026-12-04 修复：白名单原来不含 `bot-*`，M41 的 Bot 技能从未进会话（`4398bf18`）。
- **记忆**：
  - 主人记忆 bank 是常量 `oryn-owner`（`ownermem/service.go:21`）。
  - `remember` 的落点写死（`coord/memory.go:78,225`，`ownermem/explicit.go:93`）。
  - `memory.Service.Bank(id)` 能操作任意 bank（`memory/bank.go:21`）。
  - 没有「删除整个 bank」的实现。
  - 协调宿主不走 `/memory/` 网关（`orbs/egress.go:331`），私有 bank 只由 orynd 访问。
- **电脑**：
  - 全库至多一台 `orbs.computer = 1`（`0041:52`，`orbs/service.go:875,996`）。
  - `useComputer` 用单飞锁，`Machines.Computer(ctx)` 不带参数（`coord/computer.go:131-199`）。
  - 工具定义缓存在 `assistant_settings.computer_tools` 这一行。
  - orbd 只有一块显示 `:1`，多处写死（`orbdrt/desktop.go:34` 等）。
- **守门人**：
  - `gate_reviews`、`gate_recipients`、卡片队列和限额计数都已带 `bot_id`。
  - `gateReview` 开头用 `GetPrimaryBot` 取 Bot（`gate.go:258`）。
  - 设置 `gate_settings` 是全局单行。
- **Web**：
  - `useAssistantMain` 取「第一个 main」。
  - `AssistantPane` 置顶一行主线。
  - `identityKeys.assistant` 与 `AssistantAvatar` 不带参数。
  - `/assistant/computer` 是单例页。
  - `ScheduleDialog` 的「交给助手」是布尔。
  - 原生壳只有一个 Tauri 工程，界面来自服务器。推送头像只缓存主 Bot 的一份（`web/src-tauri`）。

## 已定决策（2026-12-04 主人确认）

- **D1 每 Bot 一块屏幕拆到 M45**。M44 只做电脑绑定：
  - 绑定有三种：`shared`、独立 orb、`none`。显式绑定的电脑不可用时报错，不换一台。
  - 共享电脑上加跨 Bot 的运行时互斥：同一时间只有一个 Bot 在用，其它排队，排队超时报 `computer_busy`。
- **D2 Bot 归档后它的定时暂停**（`paused_reason = 'bot_archived'`），取消归档时恢复。与项目归档的处理一致。
- **D3 守门人限额**：每个 Bot 各自按现有限额计数。另加账号总上限兜底，缺省每小时 300 条对外消息、每天 100 个新收件人，可调。
- **D4 各 Bot 的技能互不可见，做成硬隔离**：
  - 不需要改 Core：Core 已支持按会话的 `--skills` glob 白名单，`skill://` 也只解析已加载的技能。
  - 控制面按对话所属 Bot 算出白名单，经协调宿主启动参数下发；orbd 照用。
  - 专职 Bot 的技能命名为 `b<短 id>-<名字>`，主 Bot 保持 `bot-<名字>`，两套前缀互不匹配。

## 计划作者定的默认（随实现可调，改动记入执行记录）

- **对话归属**：
  - `threads.bot_id` 只对 `kind = assistant` 的对话有值，主线与主人手动开的助手对话都填，其它种类为 NULL。
  - 新建助手对话时可带 `botId`，缺省为主 Bot。
  - 对话用所属 Bot 的身份、persona、技能、备忘和私有记忆。
  - 备用对话（`spare.go`）只给主 Bot 预热，专职 Bot 的对话按需新建。
- **建与归档**：
  - `create_bot` 在主人回合直接生效，在自动回合出确认卡。
  - `archive_bot` 只能归档自己建的 Bot（`bots.created_by = 'bot:<id>'`），在主人回合直接生效，在自动回合出确认卡。
  - 主人经 REST 可以建、归档、取消归档任意专职 Bot。主 Bot 不能被归档。
  - 没有删除：bank 与记录随归档保留，删除留到以后。
  - 超过 20 个专职 Bot 时只在结果里提醒，不拦截。
- **归档的连带效果**：
  - 主线随 Bot 一起归档，取消归档时恢复。这一条放开了 `threads.go:727` 「主线不能归档」的限制。
  - 这个 Bot 的手动对话不动。
  - 指向它的线程回报照旧走 `drop`，主人可以从工作线程里看结果。
  - 在途的确认卡与守门人卡按过期处理。
- **自动来料的归属**：
  - 定时与 GitHub 触发规则加 `bot_id`。`hand_to_assistant` 保留，含义改为「交给 `bot_id` 那条主线」，`bot_id` 为空时取主 Bot。
  - 研究发现（M26）一律交给主 Bot，研究话题本期不按 Bot 分。
  - 入站 Webhook 跟随它所属的定时。
- **Bot 自己设的定时**：
  - 主线上的提醒归该 Bot，按线程判断，不用改。
  - `new_thread` 定时与「交给助手」默认归设定它的 Bot。
- **备忘**：`main_notes` 搬到 `bots` 表，每个 Bot 一份，各自上限 1500 字。这份备忘就是研究报告 4.4 里说的「常驻小 profile」，不再另加列。
- **私有记忆**：
  - 每个专职 Bot 一个 Hindsight bank `oryn-bot-<短 id>`，首次写入时惰性创建。
  - 只存 Bot 用工具写的工作日志，不抽取转录。
  - `remember` 加 `scope: owner | self`，缺省 `owner`，行为不变。`self` 直接写进私有 bank，不需要主人原话。
  - `recall_memory` 合并检索主人记忆与私有记忆，结果标明来源。
  - 主 Bot 没有私有 bank：它的私有记忆就是主人记忆，`scope = self` 时报错并说明。
  - 专职 Bot 主线的转录照样进主人记忆，主人记忆继续共享。
  - 每日整理不覆盖私有 bank。
- **守门人**：Bot 取对话所属的 Bot。设置、允许说明和禁止说明仍是全局的。
- **通知**：推送标题与头像取对话所属 Bot。点击跳转 `/assistant/b/<botId>`，原生壳仍按 `/assistant` 前缀归类。专职 Bot 的推送头像由服务端在 payload 里带，原生壳没有缓存时退回字形，不改壳。
- **REST**：
  - 新增 `/api/v1/bots` 资源。
  - 旧的单例路径保留，作主 Bot 的别名：`/assistant/main`、`/assistant/main/notes`、`/assistant/skills*`、`/settings/assistant-identity`、`/assistant/computer*`。
  - 新增操作都要登记 `apiPolicy`。建、归档走确认，改别的 Bot 的身份一律 `opDeny`，Bot 只能经工具改自己。

## 方案

### 1. 存储（`0106_bots_multi.sql`）

- **`threads.bot_id`**：`TEXT REFERENCES bots (id)`，可空。
  - 迁移把现有主线与全部 `kind = assistant` 的对话回填为 `bot_primary`。
  - `threads_main` 改为 `UNIQUE (bot_id) WHERE main = 1`，在同一迁移里先删旧索引再建新索引。
- **`bots` 加列**：
  - `created_by TEXT NOT NULL DEFAULT 'owner'`，取值 `owner` 或 `bot:<id>`。
  - `main_notes TEXT NOT NULL DEFAULT ''` 与 `main_notes_updated_at INTEGER`，从 `assistant_settings` 搬到主 Bot。
  - `computer_binding TEXT NOT NULL DEFAULT 'shared'`，取值 `shared`、`none` 或 orb id。
  - `short_id TEXT NOT NULL UNIQUE`：8 位小写 base32，主 Bot 为 `primary`，用于技能前缀与 bank 名。
- **`assistant_inbox.bot_id`**、**`schedules.bot_id`**、**`github_triggers.bot_id`**：都可空，NULL 表示主 Bot。
  - `schedules` 的 `paused_reason` CHECK 加 `bot_archived`，要重建表，照 `0066` 的写法。
- **`orbs.computer_bot_id`**：可空。独立电脑的唯一性改为 `UNIQUE (computer_bot_id) WHERE computer = 1 AND computer_bot_id IS NOT NULL`。共享电脑仍是 `computer = 1 AND computer_bot_id IS NULL`，至多一台。
- **`gate_settings` 加列**：`quota_total_hourly INTEGER NOT NULL DEFAULT 300`、`quota_total_new_recipients_daily INTEGER NOT NULL DEFAULT 100`。
- **搜索**：重建 `search_main_messages_ai` 与 `search_source` 视图里取 `speech_since` 的部分，改为 `JOIN bots b ON b.id = t.bot_id`。
- **Down**：对称还原。Down 前若存在专职 Bot 的主线，按「最后一条」处理：Down 只允许在没有专职 Bot 时执行，否则失败，并在迁移注释里写明。

### 2. Bot 服务、身份与 REST

- **`internal/bots`**：
  - 新增 `Get(id)`、`List(includeArchived)`、`Create(name, title, persona, avatar, createdBy)`、`Archive(id)`、`Unarchive(id)`、`OfThread(threadID)`（主线与助手对话取 `threads.bot_id`，否则返回 not found）、`SetIdentity(id, …)`。
  - `Speech(thread)` 改按线程所属 Bot 取。
  - `SkillFiles` 返回全部未归档 Bot 的现行技能：主 Bot 用 `skills/bot-<名字>/`，专职 Bot 用 `skills/b<短 id>-<名字>/`，frontmatter 的 name 同目录名。
- **REST**：
  - `GET /bots`、`POST /bots`（主人建）、`GET /bots/{id}`、`PUT /bots/{id}/identity`、`POST /bots/{id}/archive`、`POST /bots/{id}/unarchive`。
  - `GET|PUT /bots/{id}/notes`、`GET /bots/{id}/main`（确保并返回主线）、`GET /bots/{id}/skills*`、`PUT /bots/{id}/computer`（绑定）。
  - 旧路径转主 Bot。
  - 建 Bot 的结果在超过 20 个时带 `warning`。
- **WS**：`assistant.identity.changed` 加 `botId`，旧客户端忽略这个字段、照旧重拉主 Bot。新增 `bots.changed {}`，在列表、归档状态变化时发。

### 3. 每个 Bot 一条主线（coord）

- `EnsureMain(ctx, botID)`：按 Bot 单飞，建线程时 `CoordinatorParams` 带 `BotID`。建专职 Bot 时同步确保主线。
- **按线程或 Bot 分片的状态**：`mainEp`、`restrict`、`inbox` 的定时器与 `sending`、`promiseKey`。
  - `mainID` 换成 `mainIDs map[threadID]botID`，`isMainID(id)` 查这张表。
  - `inboxMu` 改为每个 Bot 一把锁，一个 Bot 的受限投递不拖慢别的 Bot。
- **`keepWarm`**：只让主 Bot 的主线常驻。专职 Bot 的主线在收到来料或主人打开时启动，空闲按现有规则退出（见风险「常驻进程」）。
- **`flushInbox`**：按 `bot_id` 分组，各投各的主线。
- **`tell_owner`、送达兜底、收尾提醒、承诺核查、恢复提示**：Bot 与 `speech_since` 都按线程取。
- **备忘工具**：`update_main_notes`、`mainBrief` 与 REST 都读写所属 Bot 的 `main_notes`。
- **`OnBotChanged`**：只刷新该 Bot 的对话，不再刷新全部。

### 4. 提示词、技能与自管理

- `AgentProfile` 的身份、persona、技能说明按对话所属 Bot 取。专职 Bot 的主线说明里列出同事：其它 Bot 的名字与头衔，供它在需要时让主人转交。本期 Bot 之间不能直接对话，那是 B4。
- **技能白名单**：
  - 控制面在协调宿主启动参数里加 `skills`（字符串数组）。
  - 主 Bot 的对话为 `oryn,oryn-docs,bot-*`，专职 Bot 的对话为 `oryn,oryn-docs,b<短 id>-*`。
  - orbd 收到时照用，没收到时退回内置缺省 `oryn,oryn-docs,bot-*`，兼容旧控制面。
  - apigen 协议加字段，`protocol.md` 同步。
- **自管理工具**：`update_profile`、`set_effort`、`write_skill` 的作用对象改为对话所属 Bot；`confirmUpdateProfile` 改读 `row.Target`。
- **新工具 `create_bot`、`archive_bot`**：
  - 归入 `self` 组。
  - 意图分级：`create_bot` 为 `verify`，`archive_bot` 为 `redo`。
  - 确认卡动作加 `create_bot`、`archive_bot`，同步 openapi、apigen 与 i18n。
  - `create_bot` 的参数：`name`、`title?`、`persona`、`avatarIcon?`。结果带 `botId` 与主线 id。

### 5. 自动来料与定时

- **`HandOff`**：带 `BotID`，`PostToMain` 与 `PostFinding` 把它写进 `assistant_inbox.bot_id`。研究发现固定为主 Bot。
- **定时**：
  - `Input` 与 API 加 `botId`。`handToAssistant` 为真时投给 `botId` 那条主线，`botId` 为空时投给主 Bot。
  - `set_schedule` 由助手调用时，`botId` 取对话所属 Bot，模型不能指定别的 Bot。
  - 主人建定时时可以选 Bot。
  - 指向已归档 Bot 的定时拒绝新建。
- **GitHub 触发规则**：同样加 `botId`。
- **归档与恢复**：归档时把 `bot_id` 等于它、或 `thread_id` 等于它主线的定时暂停（`bot_archived`）；取消归档时恢复这一类。
- **通知**：`notify` 的标题、头像与「交给助手」的抑制改按线程所属 Bot。

### 6. 私有记忆

- `ownermem` 加 `BotBank(shortID)`，返回 `oryn-bot-<短 id>`，惰性 `Ensure`。bank 的 mission 写明「这个 Bot 的职责与工作日志」。
- **`remember`**：
  - 加 `scope`。
  - `self` 写一条带日期的日志文档进私有 bank，不经 `owner_memory_explicit`，记 `coord_actions`。
  - 自动回合也直接写：只影响 Bot 自己的笔记，不碰主人记忆。
- **`recall_memory`**：专职 Bot 的对话同时查两个 bank，各取一半预算，结果按来源分组。
- **注入**：专职 Bot 对话的记忆段在「关于主人」之后加「你的近期工作日志」，取私有 bank 最近 5 条、≤1500 字。

### 7. 电脑绑定与互斥

- **绑定取值**：
  - `shared`：用助手的共享电脑，现状那台。
  - `none`：工具组里去掉 `computer_*`，电脑页显示「这个 Bot 不用电脑」。
  - orb id：这台 orb 必须 `computer = 1` 且 `computer_bot_id` 等于该 Bot。
- **新建独立电脑**：主人在 Bot 设置里「给它一台自己的电脑」时调用 `CreateComputer(botID)`，provider 与类型沿用助手设置。
- **`useComputer(ctx, botID)`**：
  - 按绑定解析 orb。单飞锁、状态与工具定义缓存按 orb 分；工具缓存从 `assistant_settings` 移到内存加 orb 维度，持久化留到 M45。
  - 绑定的 orb 不存在、已失败或 provider 不可用时，回 `computer_unavailable`，并说明「这个 Bot 绑定的电脑不可用，请主人在设置里处理」，不重建也不退回共享。
  - 冻结仍然自动唤醒。
  - 共享电脑沿用「删了就重建」。
- **共享电脑的互斥**（D1）：
  - 每台共享电脑一把租约，持有者是 Bot。
  - `computerProxy` 与录屏开始前取租约：同一 Bot 直接续期；别的 Bot 持有时最多等 60 秒，等不到回 `computer_busy: <持有者名字> is using the shared computer`。
  - 租约在持有者对话回合结束时释放（`Settled()`），或 2 分钟没有调用时到期。
  - 独立电脑不加锁。
- **REST**：`/bots/{id}/computer`（状态、唤醒、暂停、重置、绑定），`/assistant/computer*` 作主 Bot 的别名。

### 8. 守门人与限额

- `gateReview` 的 Bot 取对话所属 Bot，指纹、记录、队列、限额自然按 Bot 分。
- 新增总上限：`CountOutboundSinceAll` / `CountNewRecipientsSinceAll` 不按 Bot 过滤。超过时出限额卡，理由写明「所有 Bot 合计」。
- 设置页与 REST 加两个字段。

### 9. Web

- **路由**：`/assistant/b/:botId`。`/assistant` 重定向到主 Bot，旧链接仍可用。
- **侧栏**：`AssistantPane` 顶部加 Bot 选择条（头像、未读点、名字），下面是当前 Bot 的主线与对话。新建对话带当前 Bot。
- **数据层**：
  - 身份与头像按 Bot：`identityKeys.bot(id)`、`AssistantAvatar botId?`。
  - 备忘、技能、主线 query 带 `botId`。
  - WS 带 `botId` 时只让该 Bot 的查询失效。
- **设置**：「助手与 Agent」组加「Bots」页，列出 Bot，支持新建、归档、取消归档，超过 20 个时提醒。每个 Bot 的详情复用身份卡与技能卡，另加备忘和电脑绑定。按 settings-ia 的「一个设置只有一个家」，原来的身份页只保留指向「Bots」的入口。
- **其它**：
  - `ScheduleDialog` 与 GitHub 触发规则的「交给助手」改为选 Bot。
  - 电脑页按 Bot 显示。
  - 守门人设置加总上限。
  - 通知点击按 `botId` 跳转。

## 步骤（每步单独提交，带测试）

1. **S1 存储**：`0106_bots_multi.sql`、sqlc 查询、`make gen`、`store_test` 表清单与迁移重放测试。验收：`go test ./internal/store/ -count=1`；`make check-gen` 干净。
2. **S2 Bot 服务与 REST**：`bots` 包的新函数，REST `/bots*`，旧路径改为别名，WS `bots.changed` 与带 `botId` 的身份事件，`apiPolicy` 登记。验收：`go test ./internal/bots/ ./internal/api/ -count=1`；建、归档、取消归档、20 个上限提醒、旧路径等价。
3. **S3 每 Bot 主线**：`EnsureMain(botID)`、coord 状态分片、`keepWarm`、`flushInbox` 按 Bot 分组、备忘、`tell_owner` 与兜底、承诺核查和恢复按线程取 Bot、搜索口径。验收：`go test ./internal/coord/ ./internal/threads/ ./internal/search/ -count=1`；两个 Bot 各自的主线分段计数互不影响；A 的收件不进 B；A 的受限投递不阻塞 B。
4. **S4 提示词、技能与自管理**：按 Bot 的提示词、技能命名与白名单（协调宿主参数、orbd）、自管理工具改作用对象、`create_bot` / `archive_bot` 与确认卡。验收：`go test ./internal/coord/ ./internal/orbdrt/ ./internal/orbs/ ./internal/bots/ -count=1`；专职 Bot 对话的启动参数只含自己的技能前缀；自动回合建 Bot 出卡；不能归档别人建的 Bot。
5. **S5 自动来料与定时**：定时、触发规则、收件按 Bot 路由，归档暂停与恢复，通知标题与头像。验收：`go test ./internal/schedule/ ./internal/github/ ./internal/coord/ ./internal/notify/ -count=1`。
6. **S6 私有记忆**：bank、`remember scope`、`recall_memory` 合并检索、注入日志。验收：`go test ./internal/ownermem/ ./internal/coord/ -count=1`，用假 Hindsight。
7. **S7 电脑绑定与互斥**：绑定、独立电脑、不可用报错、共享租约。验收：`go test ./internal/coord/ ./internal/orbs/ -count=1`；绑定 orb 被删后报 `computer_unavailable`、不重建；两个 Bot 抢共享电脑时第二个等待、超时报 `computer_busy`、回合结束释放。
8. **S8 守门人与通知收尾**：Bot 取对话所属、总上限。验收：`go test ./internal/gate/ ./internal/coord/ -run 'Gate' -count=1`。
9. **S9 Web**：路由、侧栏、数据层、Bots 设置页、定时选 Bot、电脑页、守门人总上限、i18n、mock。验收：`bun run check`；相关 vitest；桌面与 390px 截图。
10. **S10 端到端**：`internal/server/e2e_m44_test.go`。主人建第二个 Bot → 两条主线各自说话 → 定时交给第二个 Bot → 它的收件只进自己的主线 → 它写的技能只出现在自己对话的白名单 → `remember scope=self` 进私有 bank → 归档后定时暂停、取消归档恢复。验收：`go test ./internal/server/ -run TestE2EM44 -count=1`。
11. **S11 文档**：
    - `docs/features.md`：全局助手与 Space、专职 Bot。
    - `docs/protocol.md`：新章节「M44：专职 Bot」。
    - README。
    - 调研报告第 6 节 B3 标为部分落地，屏幕拆到 M45。

全部完成后跑以下检查：
- `go test ./internal/bots/ ./internal/coord/ ./internal/threads/ ./internal/schedule/ ./internal/github/ ./internal/notify/ ./internal/ownermem/ ./internal/gate/ ./internal/orbs/ ./internal/orbdrt/ ./internal/search/ ./internal/api/ ./internal/store/ ./internal/server/ -count=1`
- `go vet ./...`
- `make check-gen`
- Web `bun run check`

## 非目标

- 共享电脑上每个 Bot 一块屏幕（D1，M45）。
- Bot 之间直接对话、群聊（B4）。
- 删除 Bot 与删除私有 bank。
- 研究话题按 Bot 分。
- 按 Bot 单独的守门人设置。
- 原生壳改动，包括按 Bot 的推送渠道与头像缓存。

## 风险

- **常驻进程**：若让每个 Bot 的主线都常驻，20 个专职 Bot 意味着协调宿主多 20 个 omp 进程，所以只让主 Bot 常驻。代价是专职 Bot 的首个回合要等进程启动。实现时若这段延迟明显，记入执行记录再调。
- **`isMain` 语义漂移**：很多分支把 `main = 1` 当成「全局助手」，专职 Bot 的主线会一并得到这些行为。逐处审：受限的一段、研究、看门狗、守门人分支。
- **迁移**：唯一索引、表重建与触发器要在一个迁移里完成，Down 要对称。Down 在已有专职 Bot 时会失败（有意为之）。
- **技能白名单依赖 orbd 版本**：旧 orbd 忽略新参数，退回 `bot-*`，于是专职 Bot 的对话看不到自己的技能。只少不多，不会串味。
- **共享电脑的租约以回合为界**：Bot 长时间占用会让别的 Bot 报 `computer_busy`。缓解：2 分钟没有调用就到期，错误里写明持有者。
- **推送头像**：专职 Bot 在原生壳上可能显示字形而不是头像，直到壳更新。

## 执行记录

- **S1（2026-12-04，`6e343a24`）**：`0106_bots_multi.sql`：`threads.bot_id`、`bots.created_by` / `main_notes` / `computer_binding` / `short_id`，`assistant_inbox.bot_id`，`orbs.computer_bot_id`；唯一索引改为每个 Bot 一条主线。`go test ./internal/store/ -count=1` → `ok`。原编号 `0104`，合入上游时与上游的 `0104_orb_sample_limits.sql`、`0105_agent_auto_resume.sql` 撞号，改为 `0106`（M44 尚未发布，没有库跑过旧编号）。
- **S2（2026-12-04，`2a6587e3`）**：`internal/bots` 多 Bot 服务与 `/api/v1/bots*`；旧单例路径为主 Bot 别名；WS `bots.changed`、身份事件带 `botId`。偏离：专职 Bot 的 `name` 必填；取消归档的拒绝理由不指向工具（没有对应工具）。
- **S3+S4（2026-12-04，`18a40fd5`）**：`EnsureMain(botID)`、coord 状态按 Bot 分片、只有主 Bot 的主线常驻；`create_bot` / `archive_bot`；技能白名单经协调宿主 `--skills` 下发。`go test ./internal/orbdrt/` 有 3 个失败（`TestComputerStartReturnsDefs`、`TestSetupGhConfig`、`TestRunnerWhoamiRejected`），在 S3 之前的 HEAD 上同样失败，与本计划无关。
- **S5（2026-12-04，`2986d71c`）**：定时与 GitHub 触发规则的 Go 侧 `BotID`，归档暂停（`bot_archived`）与恢复。REST 暴露留到 S8 一起做。
- **S6（2026-12-04，`8c4a4629` + `733e0e7a`）**：私有 bank `oryn-bot-<短 id>`；`remember scope=self`；`recall_memory` 分组。偏离：主人记忆那一半没有预算参数，只给私有检索设了预算。
- **S7（2026-12-04，`50fdf226` + `733e0e7a`）**：`CreateComputerForBot` / `ComputerOf`；绑定解析与 `computer_unavailable`；共享电脑租约（60 秒等待、2 分钟空闲、回合结束释放）。偏离：REST 拆成 `/wake`、`/pause`、`/reset` 三条以便 apiPolicy 分别定级；独立电脑的 reset 是删后立即新建并改绑；录屏只在开始时取租约。
- **S9（2026-12-04，`5ab0ef9a` + `9a2fb580`）**：第一部分：`/assistant/b/:botId`、侧栏 Bot 选择条、`useBots` / `useBot`、设置 → Bots。第二部分：定时与 GitHub 触发规则「交给助手」选 Bot，列表行标出非主 Bot 与 `bot_archived`；`/assistant/b/:botId/computer` 与 Bot 详情页的电脑卡；守门人设置的两项总上限与 `total_*` 限额卡；专职 Bot 主线的 `/t/<id>` 重定向到 `/assistant/b/<botId>`。偏离：`/assistant` 现在落到主 Bot 的主线，取代 M19「不落主线」的规则；mock 里归档 Bot 不暂停它的定时；已归档的 Bot 仍可改电脑绑定。390 宽侧栏与切换已在 mock 下截图核对。
- **S8（2026-12-04，`47c112d5`）**：守门人的 Bot 归属在 S3 已改为对话所属 Bot，本步核对无需再改；总上限的两列与 `CountOutboundSinceAll` / `CountNewRecipientsSinceAll` 在 S1 已建，本步接进判定，超出出 `total_hourly` / `total_new_recipients_daily` 限额卡。`Schedule` / `GitHubTrigger` 的 REST 带 `botId`，`SchedulePausedReason` 补 `bot_archived`；按 `botId` 的通知落点。偏离：`totalQuotaHourly` / `totalQuotaNewRecipientsDaily` 在 `AssistantGateSettings` 里可选，PUT 省略时沿用库里的值，兼容整体替换的旧客户端；定时指向不存在或已归档 Bot 的错误码由 `invalid_schedule` 改为 `invalid_request`，与触发规则一致（主线提醒的 Bot 不一致、恢复已归档 Bot 名下的定时仍是 `invalid_schedule`）；S5 的 `CreateTriggerForBot` / `UpdateTriggerForBot` 并入 `CreateTrigger` / `UpdateTrigger`，直接读请求体的 `botId`；助手经 `oryn` 建改触发规则时由 apiPolicy 的 `PinBot` 把 `botId` 固定为对话所属 Bot。
- **S10（2026-12-04，`03702d13`）**：`internal/server/e2e_m44_test.go`：建第二个 Bot → 两条主线各自 `tell_owner` → 定时交给它只进它的主线 → 技能白名单互不匹配 → `remember scope=self` 进私有 bank → 归档暂停定时、取消归档恢复。六环全过，没有发现产品缺陷。
- **D4 补漏（2026-12-04）**：S4 只隔离了技能下发（`--skills` 白名单），`oryn` 的 `listSkillsOfBot` / `getSkillOfBot` 与旧别名 `listBotSkills` / `getBotSkill` 仍是无守卫的读，专职 Bot 能经 `oryn` 读到别的 Bot 的技能正文；S10 只核对了白名单与主人 REST，没覆盖这条边界。修复：新增守卫 `guardOwnBot`（`{id}` 必须是对话所属 Bot）与 `guardPrimaryBot`（别名只限主 Bot 的对话），越界回 `forbidden` 且不发请求；主人的 REST 不变。回归测试 `TestBotSkillsOrynIsolated`。
