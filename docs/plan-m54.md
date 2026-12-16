# M54：每日回顾实施计划

## Context

主人的要求：全局助手每天自动总结昨天的工作，并建议下一步，做成内置功能。

现状（核对于 `main` 的 `f6a715cd`；行号是提示，改之前按符号重读）：

- 没有内置的每日回顾。能拼出来的办法是让主线自己设一条 cron 提醒，但有三个问题：
  - `list_threads` 没有时间筛选（`internal/coord/profile.go` `ToolListThreads`，参数只有 scope/state/project/archived/query/limit），Bot 只能把线程全列出来再逐个读。
  - 主线读不到右栏已经生成好的回合标题：`main_turn_titles` 只经 REST `GET /threads/{id}/turn-titles` 与 WS 给前端，coord 的工具里没有。
  - 自动回合里 Bot 自建 cron 要出确认卡（`tools.go` `selfReminderMax` 一段：免确认的只有 7 天内的 once 与带 `endsAt` 的 every）。
- 可以复用的部件：
  - 归属：工作线程按 `threads.origin_bot_id` 归 Bot（0110），巡视已按它查（`store/queries/patrol.sql`）。
  - 收件与合并投递：`assistant_inbox` → `armInbox` / `flushBotInbox`（`coord/main.go`），按 (restricted, kind) 分组。
  - 受限的一段：`restrictProfile` / `restrictedToolGate`（`coord/restricted.go`），变体 `main_restricted`，orbd 侧映射在 `internal/orbdrt/coordinator.go:94`。
  - Bot 自提建议卡：`suggest_action`（PR #108，`coord/suggest.go` → `patrol.Propose`），默认每 Bot 每 24 小时 3 张、同时 open 至多 3 张，`link` 只收 `/items/<n>` 或 https（`patrol.go` `itemLink`）。
  - 回合标题：`main_turn_titles(thread_id, turn_entry_id, bot_id, turn_at, status, title, summary, …)`（0134）。

## 同类产品的做法（摘要）

| 产品 | 触发 | 内容 | 下一步 | 防打扰 |
|---|---|---|---|---|
| ChatGPT Pulse（2026-06 下线） | 每晚合成，次日一组卡 | 记忆、聊天、反馈 | 卡片 | 按节奏推，推过已做完的事；官方改成「让它 schedule a daily briefing」加「有值得报告的才通知」的监控任务（`docs/research/research-ChatGPT.md:234`） |
| Linear Pulse | 管理员定默认频率（每天 / 每周 / 从不），个人可改，约本地 6:00 进 Inbox | 自上次摘要以来、与你有关的项目更新 | 无 | 订阅关系过滤 |
| Slack AI Recap | 每天早上，可手动刷新 | 选定频道里你错过的；离开多天覆盖整个缺席期；每条能看原消息 | 无 | 侧栏页面，不推送 |
| Sunsama | 到计划 / 收工时间提示，可推迟 | 昨天完成与未完成、日历、外部任务 | Autoplan 提议，人确认后生效 | 强调「少做」 |
| Google Labs CC | 每天早上一封邮件 | Gmail、日历、Drive | 「接下来做什么」附草稿和链接，一步可做 | 只发邮件；可回信纠正；点赞点踩 |
| GitHub Copilot CLI `/chronicle standup` | 手动 | 最近 24 小时会话、分支、引用的 issue/PR 状态 | 靠自定义提示 | — |
| Cursor「Summarize changes daily」 | 定时，默认 17:00 UTC 发 Slack | 仓库 24 小时变更、风险、后续 | 列后续事项 | — |
| Grok Muse | 按项目每日简报、夜间复盘 | — | 先提议再动手，每条建议存依据 | 有实质新信息才发，安静时段，每天至多一次（`research-GrokMuse.md:330-331`、`research-ProactiveMessaging.md:59`） |

借鉴：时间窗从「上次回顾」算起而不是硬编码昨天；没内容就不发；先用零成本查询判断要不要调模型；建议只提议、带依据、一键开始；有开关和时间，长期没人看就自己停。

要避开：按节奏而不是价值推送（Pulse）；独立的 feed 页（Pulse 下线、`research-SuperAgent.md:191` 已决定不做）；总结里编造进度或把「进行中」说成「已完成」。

## 方案比较

| | A. 内置回顾：控制面算好素材，交给主线受限的一段（推荐） | B. 后台小模型直接写回顾卡 | C. 只补工具：`list_threads` 加时间筛选、新增读回合标题的工具，主人自己设定时 |
|---|---|---|---|
| 做法 | 控制面到点按时间窗查库，汇成一份事实清单；有活动才投进主线，由 Bot 写回顾，用 `suggest_action` 出建议卡 | 像回合标题那样，用 smol 模型把事实清单写成一张回顾卡，不经主线 | 工具增强 + 一段写好的定时提示词 |
| 回顾质量 | Bot 有备忘、事项、记忆，知道主人在意什么，能判断哪些值得提 | 只看到事实清单，建议偏机械 | 依赖 Bot 自己翻，容易漏、费 token |
| 下一步 | 建议卡，点「开始」就投回主线动手 | 只能写成文字，要另做一键入口 | 文字或建议卡，看 Bot 发挥 |
| 花费 | 有活动的日子一段主线回合（素材至多 16 KiB）；没活动不调模型 | 很便宜 | 每次一整段主线回合，Bot 自己翻线程，最贵 |
| 安全 | 受限的一段：只读工具加 `tell_owner`、`suggest_action`，不能派线程、联网、改东西 | 不进主线 | 完整工具；自动回合建 cron 要确认卡 |
| 改动量 | 中：迁移、采集包、coord 一种新收件、Web 设置卡 | 中：同样要采集与调度，外加一种新卡片 UI | 小，但「每天自动」仍要主人手动设 |

不选 B：建议卡与主线断开，主人追问「为什么建议这个」时 Bot 不知道这张卡从哪来；还要为回顾卡新做一套 UI。不选 C：它解决的是「Bot 能不能查到」，解决不了「到点自动跑、没活动不花钱、不出确认卡」。C 里的 `list_threads` 时间筛选对平时的问答也有用，可以单独做，记入待办，不在本计划内。

## Approach（按方案 A）

### 0. 术语与固定取舍

| 词 | 含义 |
|---|---|
| 回顾 | 某个 Bot 在一个时间窗里的一次总结，由控制面触发 |
| 时间窗 | `[上一次 delivered 的窗口终点, 现在)`；第一次是最近 24 小时；至多 7 天 |
| 送达 | 回顾那一段里主线调用 `tell_owner`、消息写进 `main_messages`。入队、投进主线、回合结束都不算送达 |
| 素材 | 控制面按时间窗查库得到的事实清单（JSON），随自动消息投进主线 |
| 回顾的一段 | 主线受限的一段的一种：只读工具加 `tell_owner`、`suggest_action` |

需要主人拍板的取舍见文末「待确认」，下面先按推荐值写：

- **按 Bot 配置**，每个 Bot 一份开关与时间；主 Bot 与专职 Bot 一样。
- **默认关闭**，在「设置 → Bots → 详情页」的「每日回顾」卡里打开。
- **默认工作日 09:00**，时区取打开开关时浏览器的时区（`Intl.DateTimeFormat().resolvedOptions().timeZone`），可改；周一的窗口自然覆盖周末。
- **没有活动就不发**：时间窗内没有主线回合、没有它派出的线程有动静、没有事项动态、没有它的定时运行，就记一次 `skipped`、不调模型，窗口不前移（下次一起覆盖）。
- **建议走 `suggest_action`**，和 Bot 平时自提的建议共用每日上限（默认 3）与同时 open 上限（3），不另设额度。
- **只按送达记账**：`PostRecap` 只是入队（收件 24 小时没投出去会被丢弃，`coord/main.go` `retryInbox`；自动回合以纯文本结束是沉默，`coord/tell.go` `checkMainTurn`）。运行先记 `queued`，只有按 run id 关联到实际写入的回顾消息后才记 `delivered`；窗口前移、「连续 5 次没看」都只数 `delivered`。
- **长期没人看就停**：连续 5 次送达的回顾，主人在下一次到点前都没有打开过这条主线，就关闭开关，并在主线里说一句。
- **只有主人能改设置**；Bot 没有改回顾设置的工具。主人在对话里说「每天给我总结一下」时，Bot 指路到设置卡。
- **不新增 orbd 变体**：沿用 `main_restricted`（orbd 侧都是只读内置工具），宿主工具的放行表在 coord 侧按这一段的种类切换。这样不用等 orb 镜像更新。

### 1. 契约

#### 1.1 迁移 `internal/store/migrations/0136_bot_recap.sql`

```sql
-- +goose Up
ALTER TABLE bots ADD COLUMN recap_enabled INTEGER NOT NULL DEFAULT 0 CHECK (recap_enabled IN (0, 1));
ALTER TABLE bots ADD COLUMN recap_minute  INTEGER NOT NULL DEFAULT 540 CHECK (recap_minute BETWEEN 0 AND 1439);
ALTER TABLE bots ADD COLUMN recap_days    INTEGER NOT NULL DEFAULT 31 CHECK (recap_days BETWEEN 1 AND 127); -- 位图：周一 = 1 … 周日 = 64
ALTER TABLE bots ADD COLUMN recap_tz      TEXT    NOT NULL DEFAULT 'Asia/Shanghai';
ALTER TABLE bots ADD COLUMN recap_next_at INTEGER;  -- 下次到点（UTC 毫秒）；关闭时 NULL

CREATE TABLE bot_recap_runs (
    id           TEXT    PRIMARY KEY,               -- brr_…
    bot_id       TEXT    NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    trigger      TEXT    NOT NULL CHECK (trigger IN ('schedule', 'manual')),
    window_start INTEGER NOT NULL,
    window_end   INTEGER NOT NULL,
    -- queued：已写收件，还没送达；delivered：回顾消息已写进 main_messages；skipped：没调模型；
    -- silent：回顾那一段结束了但没有 tell_owner；failed：没能跑完
    status       TEXT    NOT NULL CHECK (status IN ('queued', 'delivered', 'skipped', 'silent', 'failed')),
    -- skipped：no_activity | previous_queued；failed：expired（收件超时被丢）| lost（25 小时仍是 queued）| 错误码
    reason       TEXT    NOT NULL DEFAULT '',
    facts_bytes  INTEGER NOT NULL DEFAULT 0,
    main_message_id TEXT REFERENCES main_messages (id) ON DELETE SET NULL, -- delivered 时这一段的第一条 tell_owner
    delivered_at INTEGER,
    seen_at      INTEGER,                           -- 送达后主人第一次打开这条主线的时间
    created_at   INTEGER NOT NULL,
    finished_at  INTEGER                            -- 进入终态（非 queued）的时间
);
CREATE INDEX bot_recap_runs_bot ON bot_recap_runs (bot_id, created_at DESC);
CREATE INDEX bot_recap_runs_queued ON bot_recap_runs (created_at) WHERE status = 'queued';
```

同一迁移按 `0112_patrol.sql:34-47` 的办法重建 `assistant_inbox`，`kind` 的 CHECK 加 `'recap'`。保留 30 天的 `bot_recap_runs`，由 coord 每日清理（与 `TrimCoordActions` 同处）。

#### 1.2 REST（只有主人能调，写进 `schema/openapi.yaml`）

- `GET /bots/{id}/recap` → `BotRecap{enabled, minute, days, timezone, nextAt?, lastRuns: BotRecapRun[≤10]}`
- `PUT /bots/{id}/recap` ← `{enabled, minute, days, timezone}`；时区不认识 400 `invalid_timezone`；Bot 已归档 409 `bot_archived`。
- `POST /bots/{id}/recap/run` → 202 `BotRecapRun`：立即回顾一次（`trigger = manual`），不看开关；没有活动时同样返回 `skipped`，界面直接告诉主人。
- WS：`bot.recap.changed{botId}`，设置或运行记录变化时推送。

#### 1.3 素材（自动消息的正文）

收件行的 `source_id` 是 run id。头行 `[Oryn daily recap <runId> · automatic] <window_start>–<window_end> (<tz>)`，下面是一段 JSON，按不可信数据包裹（与 `read_thread` 相同的写法）：

- `turns`：时间窗内主线已结束回合的标题与一句结果（`main_turn_titles` 的 `ok` 行；没有标题的取主人那句话前 120 字），至多 40 条。回顾自己的这一段不算。
- `threads`：`origin_bot_id` 是它、时间窗内 `last_message_at` 或 `state_changed_at` 落在窗口内的工作线程：`id, title, state, stateChangedAt, shipped`，以及关联 PR 的 `repo, number, state, mergedAt, checks`，至多 30 条。**不带 PR 标题与作者**（与巡视一致，外人可控的文字不进提示词）。
- `items`：它的事项里时间窗内有动态的，带窗口内的事件（至多 5 条一件）；另外列出所有开着的事项的 `number, title, status, waitNote, needsOwner, idleDays`，至多 20 件。
- `scheduleRuns`：它的定时在窗口内的运行：`name, status, at, threadId`，至多 20 条。
- `waiting`：还在等主人的卡片数、open 的建议数。
- 字符串字段各截到 200 字；整段超过 16 KiB 时按 runs → threads → turns 的顺序从旧往新删，末尾写 `omitted: {threads: N, …}`。

「有活动」= `turns`、`threads`、窗口内的事项事件、`scheduleRuns` 任一非空。

#### 1.4 回顾的一段

- 收件 `kind = 'recap'`、`restricted = 1`，每条单独一组（同 `inboxSuggestion`），所以一条回顾正好开启一个回合链。
- 送达判定挂在 `checkMainTurn`：回合链的开启消息是回顾头行时，从头行取 run id，按这条链的 `turn_key` 查 `main_messages`（`source = 'tool'`）。有 → `delivered`，记第一条的 id 与时间；没有 → `silent`。只更新仍是 `queued` 的那一行，重复核查不改已定的状态。
- 收件被丢弃：`retryInbox` 丢弃过期收件时，`kind = 'recap'` 的行把对应 run 记 `failed/expired`。
- 兜底：Run 循环的每日维护把 `created_at` 超过 25 小时仍是 `queued` 的 run 记 `failed/lost`（控制面在回合中途重启、核查没跑到时）。
- 放行表 = `restrictedMainTools` 加 `suggest_action`；`restrictProfile` 按这一段的种类取放行表，`restrictedToolGate` 同样按种类判断。系统提示末尾接 `mainRecapNote`，内容要点：
  - 用 `tell_owner` 发一条回顾，结构固定：**做成了**（已合并、已完成、已交付）/ **没做完或卡住**（区分在跑、在等你、出错）/ **今天建议**（1–3 条）。只依据素材，素材里没有的不写；「进行中」不能写成「完成」。
  - 每条建议必须带 `#编号` 或线程链接，拿不出依据的不写。值得动手的建议同时用 `suggest_action` 出卡（`link` 填 `/items/<n>` 或 `/t/<threadId>`），`ask` 写清要做什么、在哪一步停下来问主人。
  - 没有值得说的就一句话说「昨天没有需要你关注的变化」，不硬凑建议。
- `patrol.Propose` 的 `link` 校验放宽为 `/items/<n>`、`/t/<threadId>` 或 https，Web 的建议卡认 `/t/` 链接。

### 2. 步骤

#### S0 摸底：放行表能否按段切换（只读，不改代码）

- 依赖：无。这是风险最大的一处：受限的一段「是否受限」只认 orbd 报回的变体（`restricted.go` 注释），需要确认 coord 能在不新增变体的前提下知道「这一段是回顾」。
- 做：读 `restricted.go` 的投递（`flushBotInbox` 里 `restricted` 分支）、`mainRestrict`、`restrictProfile` 的调用点，确认在启动受限 Profile 时能拿到这批收件的 `kind`。
- 同时确认送达判定的关联键：`main_messages.turn_key` 注释是「尽力而为」（`0094_bots.sql`），要查清 `toolTellOwner` 写入时什么情况下为空。会为空就改用「同一主线、`created_at` 落在回顾开启条目与回合结束之间、`source = 'tool'`」关联，并在 1.4 里改写。
- 验收：在本文「执行记录」写下两处结论与调用链。能拿到收件 kind 就按 1.4 做；拿不到就改为新增变体 `main_recap`（openapi 枚举、`orbdrt/coordinator.go` 映射同 `main_restricted`），并注明要等 orb 镜像更新。

#### S1 契约落库与生成

- 依赖：S0（决定要不要加变体枚举）。
- 文件：新建 `internal/store/migrations/0136_bot_recap.sql`；`internal/store/queries/recap.sql`（设置读写、到期 Bot、运行记录、1.3 各节的时间窗查询）；`schema/openapi.yaml`（1.2 的路径与 `BotRecap`、`BotRecapRun`）。
- 验收：`make gen` 后 `go build ./...` 通过；`make lint-spec` 无 error。

#### S2 采集 `internal/recap`

- 依赖：S1。
- 产出：`func Gather(ctx, q *db.Queries, botID string, since, until time.Time) (Facts, error)`、`func (Facts) Active() bool`、`func (Facts) Render(tz *time.Location) (string, int)`（返回正文与字节数，按 1.3 截断）。
- 验收：`go test ./internal/recap/`。用例：空窗口 `Active() == false`；别的 Bot 派出的线程不出现；PR 标题不出现在正文里；超长素材截断后不超过 16 KiB 且带 `omitted`。

#### S3 coord：回顾的一段

- 依赖：S1（收件 kind）。与 S2 互不依赖：S3 只消费收件行，不调 `Gather`。
- 文件：`internal/coord/recap.go`（`PostRecap(ctx, botID, runID, body string) error` 只写收件并 `armInbox`，不改 run 状态；`recapTurnSettled` 按 1.4 判 `delivered` / `silent`）、`tell.go`（`checkMainTurn` 调 `recapTurnSettled`）、`main.go`（`groupText` 渲染头行；`retryInbox` 丢弃 `recap` 收件时记 `failed/expired`；`mainGuide` 加一句「主人说要每天总结时，指路到设置卡」）、`restricted.go`（放行表按种类）、`patrol/patrol.go`（`link` 放宽）。
- 验收：`go test ./internal/coord/ ./internal/patrol/`。用例：
  - 回顾的一段工具表里有 `suggest_action`、没有 `create_thread`；普通受限的一段（研究发现）仍然没有 `suggest_action`。
  - `/t/T-x` 的建议链接被接受，`/t/../x` 被拒。
  - 回顾那一段调了 `tell_owner` → run 变 `delivered`，`main_message_id` 指向那条消息。
  - 回顾那一段以纯文本结束 → run 变 `silent`，`main_messages` 没有新行。
  - 收件在投出之前超过 24 小时被丢弃 → run 变 `failed/expired`，不会停在 `queued`。
  - 同一回合核查两次，状态只写一次。

#### S4 调度、手动触发与自动停

- 依赖：S2、S3。
- 文件：`internal/recap/service.go`（每分钟查 `recap_next_at <= now` 的 Bot，逐个：这个 Bot 还有 `queued` 的 run → 记 `skipped/previous_queued`；否则窗口起点取上一次 `delivered` 的 `window_end` → `Gather` → 无活动记 `skipped/no_activity`；有活动先插 `queued` 行再 `PostRecap`，`PostRecap` 出错记 `failed/<错误码>` → 算下次 `recap_next_at`）；每日维护把超过 25 小时的 `queued` 记 `failed/lost`；`internal/api/recap.go`（1.2 的三个接口）；`internal/server/server.go` 注入。主线被主人打开时回填最近一条 `delivered`、`seen_at` 为空的 run（挂在现有的主线已读处理上）。
- 自动停：入队前查最近 5 条 `delivered`，都没有 `seen_at` 就把 `recap_enabled` 置 0，改为投一条说明「连续 5 次没看，已暂停每日回顾，在设置里可以重新打开」。`silent`、`skipped`、`failed` 都不计入这 5 次。
- 运行记录在设置卡里按状态显示：`failed` 带原因，`silent` 写「看过素材，没写回顾」，主人能看出哪天没送达、为什么。
- 验收：`go test ./internal/recap/ ./internal/api/`，再跑 `go test ./internal/server/`。用例：
  - 工作日位图跳过周末；时区切换夏令时那天只跑一次；手动触发不改 `recap_next_at`。
  - 上一次还是 `queued` 时到点 → 记 `skipped/previous_queued`，不再入队。
  - 上一次是 `silent` 或 `failed` → 这一次的窗口起点仍是更早那次 `delivered` 的终点，不漏掉中间的活动。
  - `queued` 超过 25 小时 → 维护后变 `failed/lost`。
  - 连续 5 次 `delivered` 且无 `seen_at` → 第 6 次自动停；其中夹着 `silent` / `failed` 时不提前停。

#### S5 Web

- 依赖：S1（生成的 API 类型）。与 S2–S4 互不依赖，可以用 mock 先做。
- 文件：`web/src/pages/settings/BotRecapCard.tsx`（开关、时间、每天 / 工作日、时区、下次时间、最近 10 次运行、「现在回顾一次」），挂在 `BotPatrolCard` 旁；`web/src/api/` 的查询与 WS 失效；主线右栏「预定任务」卡里加一行「每日回顾 · 下次 …」（点开到设置卡）；`lib/oryn-message.ts` 认新的头行，幕后活动行写「做了每日回顾（覆盖 … 起）」；`mock/`；i18n `zh-CN.json`、`en.json`。
- 验收：`cd web && bun run check && bun run test && bun run build`；`bun run dev:mock` 下打开设置卡、改时间、点「现在回顾一次」，主线出现回顾与建议卡。

#### S6 文档

- 依赖：S4、S5 定稿。
- 文件：`docs/features.md`（新增「每日回顾」一节，`### 巡视与建议` 之后）、`docs/protocol.md`（`## M54：每日回顾`：表、REST、WS、错误码、收件头行）、`internal/userdocs/guide/assistant/mainline.md`。
- 验收：`make check-gen` 无差异；文档里的接口与 `schema/openapi.yaml` 一致。

## Non-goals

- 周报、月报：已有「周报」模板，不并入。
- 独立的回顾页或 feed：回顾就是主线里的一条消息。
- 推送只发摘要：本期 `tell_owner` 照常推送整条；推送短摘要留到打扰预算一起做。
- `list_threads` 加时间筛选、让 Bot 随时读回合标题：对平时的问答有用，单独记待办。
- Bot 自己开关回顾、按回顾结果自动动手。
- 素材纳入外部来源（邮件、日历、GitHub 通知）：那是后台研究的 MCP 管线。

## Rollback

- S1–S3 合入后功能默认关闭，主人不开就没有任何行为变化。
- 迁移只加列、加表、放宽 CHECK，前进式；回退代码不回退迁移，多出的列和表无人读写。

## Verification

- Go：`make check-gen && go vet ./... && go test ./internal/recap/... ./internal/coord/... ./internal/patrol/... ./internal/api/...`，S4 结束跑一次 `go test ./internal/...`。
- Web：`cd web && bun run check && bun run test && bun run build`。
- 真实环境（部署后）：给主 Bot 打开回顾、点「现在回顾一次」。期望：
  - 设置卡里这次运行先是 `queued`，主线出现回顾后变 `delivered`，点开能跳到那条消息；每条建议带 `#编号` 或线程链接；「需要你」里有对应的建议卡，点「开始」后主线以完整工具动手。
  - 一个完全没活动的 Bot 点「现在回顾一次」显示 `skipped`「没有新动静，没有调用模型」。
  - 不漏报：任何一次运行在 25 小时内都进入终态，设置卡里没有永远停在 `queued` 的行。

## 待确认

1. **默认开还是关**：推荐默认关，在设置里打开（Pulse 的教训：默认推送容易变成噪音）。另一选择是主 Bot 默认开。
2. **默认时间**：推荐工作日 09:00；另一选择是每天 09:00。
3. **范围**：推荐每个 Bot 各自配置；另一选择是先只做主 Bot。
4. **建议额度**：推荐和 Bot 平时自提的建议共用每日 3 张；另一选择是回顾单独再给 3 张。
5. **没活动时**：推荐沉默（只在运行记录里留 `skipped`）；另一选择是发一句「昨天没动静」。
6. **自动停**：推荐连续 5 次没看就停；另一选择是不自动停。

## 执行记录

### 主人的决定（2026-12-16）

建议额度**不共用**；其余 5 项按推荐：默认关、工作日 09:00、每个 Bot 各自配置、没活动不发、连续 5 次没看自动停。另要求回顾在主线里有一套专门的、精致的样式。

### S0（2026-12-16）

- 放行表按段切换可行，不新增 orbd 变体。受限投递经 `sendRestricted`（`restricted.go`）给每组收件一个标签 `inr_<key>` 并在 `bm.restrict.inflight[key]` 记一笔；宿主工具调用带 `HostToolCall.TurnTag`（`threads/coordinator.go`，由注入的 user 输入认出当前回合的投递标签）。所以 `restrictedSend` 记下这一组是哪次回顾（`recapRun`），放行时按 `TurnTag` 精确找到它即可；`TurnTag` 为空一律不算回顾回合（`HostToolCall.TurnTag` 的约定：空标签不得据它猜成某个带标签的回合）。回合终态 `restrictedTurnEnded` 也带同一个标签。
- `turn_key` 不可用：`toolTellOwner` 写 `main_messages` 时不填 `turn_key`（只有兜底消息填），`checkMainTurn` 按 `tool_call_id` 关联。见下面修订 1：送达改由专用工具当场记账，不再事后关联。

### 修订 1（2026-12-16，按主人的决定与 S0 结论）

替换 1.1、1.4、S3、S4 中对应的写法，其余不变：

- **回顾用专用工具 `post_recap` 发出**，不用 `tell_owner` + `suggest_action`。参数是结构化的：`headline`（一句话总览，≤120 字）、`done[]`（≤6）、`open[]`（≤6，每条带 `state`：running / waiting_owner / blocked / error）、`next[]`（1–3 条，`title` ≤80、`why` ≤300、可选 `ask` ≤2000）；每条带 `refs[]`，引用写法 `#12`（事项）、`T-…`（线程）、`owner/repo#34`（PR）。
  - 引用必须出自这次素材：采集时把素材里出现的全部引用存进 `bot_recap_runs.refs`，`post_recap` 遇到素材外的引用整次拒绝并列出是哪些。`next` 每条至少一个引用。
  - 当场记账：`post_recap` 写 `main_messages`（正文是由结构拼出的纯文本，供推送、近况与搜索用），同一事务里把 run 记为 `delivered`、`main_message_id`、`content`（结构化 JSON）。一次回顾只能成功调用一次，第二次 `recap_already_posted`。
  - Web 从转录里的 `post_recap` 调用参数渲染回顾卡（与 `tell_owner` 气泡同一路径，流式中随参数增长），所以不需要新的读取接口。
- **回顾那一段的放行表** = `restrictedMainTools` 去掉 `tell_owner`、加上 `post_recap`；只在 `TurnTag` 对上一笔回顾投递时生效。普通受限的一段不变（没有 `post_recap`）。受限的 Profile 只在这个 Bot 有待投或在途的回顾时才带 `post_recap` 的定义。
- **沉默与失败**：`restrictedTurnEnded` 收到回顾那一笔的终态时，run 还是 `queued` → completed 记 `silent`，aborted / error 记 `failed/turn_error`。收件过期记 `failed/expired`，25 小时仍 `queued` 记 `failed/lost`（同原文）。
- **建议额度独立**：`next` 里带 `ask` 的条目由 `post_recap` 写成建议卡，`kind = 'recap'`（`BotSuggestionKind` 新增）。每次回顾至多 3 张；写入前把这个 Bot 之前回顾留下、仍 open 的 `recap` 建议过期（新回顾取代旧的），所以同时 open 至多 3 张。不占巡视的 `MaxOpen`，也不计入 `suggest_action` 的每日上限；巡视的「条件不在就过期」与关巡视时的过期都不碰它（与 `bot` 同样处理）；去重沿用 30 天 / 14 天的同键规则。`post_recap` 的结果 `details.suggestions` 按 `next` 下标给出建议 id，回顾卡上的「开始」直接调 `startBotSuggestion`。
- **回顾卡样式**：一张专门的「日刊」式卡片，取代普通气泡。见 S5。
- **seen_at**：挂在 coord 的 `Seen(threadID)` 观察者回调上（`threads` 在主人聚焦线程时调用），主线被看到就回填最近一条未看的 `delivered`。

### S1–S6（2026-12-16）

- S1：`0136_bot_recap.sql`、`queries/recap.sql`、openapi 三个接口与 `BotRecap` / `BotRecapRun` / `RecapContent`；`make gen` 后 `go build ./...` 通过，`make lint-spec` 0 error。
- S2–S4：`internal/recap`（采集、调度、自动暂停、维护）、`internal/coord/recap.go`（收件、放行、`post_recap`、沉默 / 过期 / 已看）、`patrol.ProposeRecap`、`internal/api/recap.go`、server 装配。偏离：回顾头行时间用带偏移的 RFC 3339（Web 按回顾时区显示）；自动暂停的告知走一行不受限的 `recap` 收件（`outcome = paused`），运行记 `skipped/auto_paused`。
- S5：回顾卡（`RecapCard.tsx`）、设置卡（`BotRecapCard.tsx`）、右栏预定任务行、头行解析、mock。
- S6：`docs/features.md`「每日回顾」、`docs/protocol.md`「M54」。原计划里的 `internal/userdocs/guide/assistant/mainline.md` 在仓库里不存在，未写。
- 验证：`go test ./internal/recap/ ./internal/coord/ ./internal/patrol/ ./internal/api/ ./internal/store/` 通过；`go test ./internal/server/` 只有 `TestE2EM30/S2零凭据` 失败（本机 orb 环境变量混入；以往记录在 main 上同样失败，本次没在 main 上复跑）；`make check-gen` 无差异；`cd web && bun run check`、相关目录 vitest 703 例、`bun run build` 通过；mock 下浏览器看过主线回顾卡与设置卡。
