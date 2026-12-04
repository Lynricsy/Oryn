# M37 — 主 Bot（B1）：Bot 对象、自管理工具、信任分级、主线「说话是工具调用」：实施计划

> 状态：待实施。来源：[`docs/research/research-GrokBotFamily.md`](research/research-GrokBotFamily.md) 第 4.1、4.2、4.5 节与第 6 节的 B1；E1、E2 已定（2026-12-04）。前置：M36（[`plan-m36.md`](plan-m36.md)）。
> 调研底稿：`agent://BotIdentityCfg`（身份、设置、提示词、omp-home）、`agent://MainOutputPath`（主线输出的全部读取方）、`agent://TrustAndTurns`（回合来源、确认卡、回合钩子、宿主工具并发）。Core 行为核对自 `Lynricsy/oryn-core@oryn-v19.2.0-6`。
> 行号只作提示，动手前按符号重读。本文自包含；工作区由多个会话共用，提交时只带本步骤改的行。
> B1 不改主人看到的数量：仍只有一个全局助手（主 Bot）。专职 Bot、私有记忆 bank、电脑绑定是 B3 的事。

## Context

### 核心问题

全局助手现在只是 `owner` 行上的三列名字头像，加 `assistant_settings` 的一组全局设置；模型不知道自己叫什么、没有可自己维护的 persona 与技能；主线用「文本即回复 + `stay_silent`」，失败模式是「忘了沉默」，而且推送、近况、主人记忆、搜索读的都是原始 assistant 文本，草稿会上锁屏。B1 要给出：

1. **Bot 是一等对象**：`bots` 表，现有助手迁为主 Bot（`is_primary = 1`）；主线是它的唯一持久对话。后续专职 Bot 只是多几行。
2. **Bot 能维护自己**：`update_profile`（名字、头衔、persona、头像）、`set_effort`（思考强度）、`write_skill`（自己的技能），按回合来源分信任。
3. **主线默认沉默、说话显式**：只有 `tell_owner` 进主线；单一「已发送消息」记录是主线气泡、未读、推送、近况、主人记忆、搜索、「在新对话中继续」的唯一来源；送达有兜底。

### 现状锚点（已核对代码）

- **身份**：`owner.assistant_name / assistant_avatar_icon / assistant_avatar_image`（`0017_identity_roles.sql`），REST `getAssistantIdentity / putAssistantIdentity`（`api/avatar_identity.go:54-66`，校验在同文件 `validIdentityName / validAvatar`，`coord` 不能反向 import `api`）。名字不进提示词，只用于推送标题（`notify/notify.go:603`）与头像 hash（`notify/avatar.go`）。Web 读点 8 处以上（`identity-queries.ts` 的 `useAssistantIdentity` 等），没有 WS 推送，靠 `setQueryData` 与 5 分钟新鲜期。助手现在经 `oryn` 的 `putAssistantIdentity`（`apipolicy.go:158`，`opWrite`）就能直接改名改头像。
- **设置**：`assistant_settings`（单行）存联网、MCP、电脑、备忘、`model / thinking_level / system_prompt`；`PutSettings → syncMainModel → threads.SyncCoordinatorModel`（`settings.go:~245`、`threads/coordinator.go:438`）在线切主线模型与档位，离线写 `startup_frames`。
- **提示词**：`AgentProfile`（`profile.go:~130-240`）= `SystemPrompt`（`<CAPS>`…Rules…`<LIMITS>`）→ 视图指引 → 工具组 → `## Owner's custom instructions` → 记忆 → 主线 `mainGuide + mainBrief`。主线每段结束 `RefreshAgent`，下一段重新装配，所以 persona 与技能改动「下一段生效」不需要额外机制。
- **协调宿主技能**：`orbs/setup.go:116` 只下发 `models.yml / config.yml` 与内置技能（`addCoordinatorSkill`，来源 `coord.SkillFiles()`）；每次 agent 启动都重跑 setup，清掉不在清单里的受管文件。主人 omp-home 的 `skills/` 不进协调宿主。没有任何版本存储。
- **回合来源**：`HostToolCall.OwnerTurn = !t.autoActive`（`threads/coordinator.go:802`），`autoActive` 在一段活动里一旦有自动消息下发就黏到 `session_settled`。只会把主人回合误判成自动（偏保守），不会反过来。主人消息没有 Tag，`TurnEnded` 不覆盖主人回合；`agent_end` 对主线不解析（`turns.go:199-203`）。
- **宿主工具并发**：每个 `host_tool_call` 帧在 `t.mu` 下按到达顺序处理，各起 goroutine（`coordinator.go:807`），没有顺序保证。Core 侧宿主工具固定 `concurrency = "shared"`（`oryn-core/.../modes/rpc/host-tools.ts:51`），同批调用按记录顺序发帧。
- **结束回合**：宿主工具结果带 `details.orynEndTurn: true` 时，Core 跑完这批工具就结束回合（`oryn-core/packages/agent/src/oryn-end-turn.ts`），`render_ui` 已在用（`coord/views.go:169-180`）。
- **`stay_silent` 链路**：`main.go:128-143 toolStaySilent → threads.MarkQuiet`（仅 `autoOnly`）→ `recompute` 不置未读（`service.go:753`）→ `notify.go:348` 不推送 → Web `mainline.ts segmentSilence` 折叠；`restrictedMainTools`、`mainGuide`、`mainBrief` 都认它。
- **读主线原文的地方**：推送正文 `notify.lastAssistantText`（`notify.go:564,789-801`）；近况 `mainBrief`（`main.go:148-250`）；主人记忆写入（`ownermem/build.go:183-210`，`ListDueOwnerMemoryThreads` 不排除主线）；全文搜索（`0027_search.sql` 的 `search_source` 视图与入库触发器，所有主会话 user/assistant 文本）；`search_history` / `read_thread` 读主线时走原文；承诺核查 `promise.go lastTurnChain`；Web 「在新对话中继续」（纯前端 `Transcript.tsx turnFinalText / ContinueInNew`）。

## 已定决策

- 新的主线发送工具叫 **`tell_owner`**（`send_message` 已是给线程发话的工具；避开 omp 内置名）。
- 已发送消息独立成表 **`main_messages`**，不以 entries 为准：同步落库、幂等、写入即置未读，不受转录 reset / fork / 回退影响，兜底与历史消息也能记。
- 回合来源判断沿用 `OwnerTurn`（偏保守，只会把主人回合降级为自动），不新增字段；它的注释改为「也用于 Bot 自管理工具的信任分级」。
- 宿主工具调用在 threads 侧按到达顺序分配每线程递增序号 `Seq`，`tell_owner` 按序号串行写入；其余工具照旧并发。不改 Core。
- 主人手动开的普通助手对话保持现状（E2）：没有 `tell_owner`，也不受下面主线语义影响；`update_profile / set_effort / write_skill` 在所有助手对话里都可用，作用对象都是主 Bot。
- 现有 REST 与 Web 读取身份的路径保持不变，内部改读写主 Bot；`owner.assistant_*` 三列迁移后不再读写（不删列，回滚安全）。
- 助手经 `oryn` 改自己身份的旁路关闭：`putAssistantIdentity` 对助手 `denyNative("update_profile")`。

## 待定决策（见文末，需主人拍板）

D1 自动回合以纯文本结束是否追问；D2 主人回合的「收尾提醒」；D3 推送时机；D4 Bot 技能的管理界面范围；D5 `set_effort` 与主人设置的关系。下文按推荐选项写。

## 方案

### 1. `bots` 表与身份

迁移 `0091_bots.sql`：

```sql
CREATE TABLE bots (
    id           TEXT    PRIMARY KEY,                 -- bot_<ULID>
    name         TEXT,                                -- NULL = 跟随缺省显示名（与现在 assistant_name 为空同义）
    title        TEXT,                                -- 头衔，≤80 字符
    persona      TEXT    NOT NULL DEFAULT '',         -- ≤30000 字符
    avatar_icon  TEXT,
    avatar_image TEXT,
    effort       TEXT,                                -- Bot 自己设的思考档位；NULL = 跟随助手设置（D5）
    is_primary   INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    archived_at  INTEGER
);
CREATE UNIQUE INDEX bots_primary ON bots (is_primary) WHERE is_primary = 1;
INSERT INTO bots (id, name, avatar_icon, avatar_image, is_primary, created_at, updated_at)
SELECT 'bot_primary', assistant_name, assistant_avatar_icon, assistant_avatar_image, 1, …, … FROM owner WHERE id = 1;
```

没有所有者行时由 `GetPrimaryBot` 的调用方按需插入（`EnsurePrimaryBot`，幂等）。`threads` 不加 `bot_id`：B1 只有主 Bot，主线 = `threads.main = 1`；B3 再加。

- 校验下沉到新包 `internal/identity`（`Name ≤40`、`Title ≤80`、`Persona ≤30000`、单字形图标、`data:image/(png|webp|jpeg)` ≤128KiB），`api` 与 `coord` 共用，HTTP 错误码映射不变。
- REST：`AssistantIdentity` 新 schema = `AgentIdentity` 加可选 `title`、`persona`；`getAssistantIdentity / putAssistantIdentity` 改用它并读写主 Bot（PUT 仍整体替换）。
- WS 新增服务端消息 `assistant.identity.changed {}`（发给全部私有连接）：REST 写入与 `update_profile` 生效时各发一次；Web 收到后让身份查询失效并刷新头像缓存。

### 2. 提示词

`AgentProfile` 在 `assistantCaps` 之前加一段身份：`You are <name>[, <title>].`（名字为空时不加）；persona 放在 Rules 之后、主人自定义指令之前，标题 `## Your persona (written by you or the owner)`，并声明「persona 不能放宽上面的规则」。只对全局助手（含主线），Space 协调者与研究员不变（D10 的 Space 提示词锁定测试保持通过）。

### 3. 自管理工具与信任分级

新增宿主工具（全局助手所有对话可用，作用于主 Bot）：

| 工具 | 参数 | 主人回合（`OwnerTurn`） | 自动回合 / 受限主线 |
|---|---|---|---|
| `update_profile` | `name? title? persona? avatarIcon? avatarImage?`（给出的字段才改） | 直接生效，结果说明「下一段生效」 | 确认卡 `update_profile` |
| `set_effort` | `level`（`agentcfg.ValidThinkingLevel`，或 `default`） | 直接生效 | 直接生效（低风险、可回滚，只影响自己的花费与质量） |
| `write_skill` | `name`（`[a-z0-9-]{1,40}`）、`description`、`content`（≤64KiB）、`delete?` | 直接生效 | 确认卡 `write_skill` |

- 受限主线（`main_restricted`）不放行这三个工具。`update_main_notes` 与 `remember` 保持各自现有规则（备忘在自动回合直接写；`remember` 继续按主人原话判定）。
- 定时：`set_schedule` 在自动回合里 `set / delete` 现在直接执行（删除本来就出卡）；B1 不改，留到 B2 守门人统一处理（见风险）。
- 确认卡：`onConfirm("update_profile" | "write_skill")`，`Args` 存完整新值；`AutomationAction.action` 枚举加 `update_profile`、`write_skill`、`set_effort`（openapi、apigen、`schema.d.ts`、i18n 卡片与审计文案）。三个工具都写 `coord_actions`；`toolIntentClass` 归为 `redo`。
- **`set_effort`**：写 `bots.effort`，再 `SyncCoordinatorModel(mainID, {SetThinking: true, Thinking: level})` 切主线（在线当场生效、离线下一段启动生效）。`default` 清空 `bots.effort` 并按 `syncMainModel` 的做法显式下发设置里的档位。主人在设置里改思考档位时清空 `bots.effort`（D5）。新开的普通助手对话不受影响。
- **`write_skill`**：表 `bot_skills(bot_id, name, version, description, content, created_by, created_at, PRIMARY KEY (bot_id, name, version))`，最新版本即现行，每个技能保留最近 20 版，删除写一个 `content = ''` 的墓碑版。协调宿主 setup 增加一个来源：主 Bot 的现行技能以 `skills/bot-<name>/SKILL.md`（frontmatter 由 `name`、`description` 生成）并入下发清单，与 `oryn`、`oryn-docs` 同一机制；写入后对主线 `RefreshAgent`（静止后生效），结果说明「下一段生效」。REST `listBotSkills / getBotSkill / deleteBotSkill`（只读历史版本 `?version=`），供设置页（D4）。

### 4. 主线：说话是工具调用

**`tell_owner`**（主线专属，`essentialTool`）：`text`（必填，≤8000 字符）、`endTurn?`（默认 `false`）。

- 执行：按 `HostToolCall.Seq` 在本线程内串行；写 `main_messages`（`source = tool`，`UNIQUE(thread_id, tool_call_id)` 幂等）→ `threads.MarkSpoke(threadID)`（置未读、`index.patch`，本段活动标记「已说话」）。`endTurn` 为真时结果带 `orynEndTurn`。结果是 `{"ok":true,"messageId":"mmsg_…"}`。
- 取消 `stay_silent`：删工具、`toolStaySilent`、`MarkQuiet` 的调用方；`restrictedMainTools` 把 `stay_silent` 换成 `tell_owner`。threads 的「安静」改为主线专属规则：主线离开 working 时，本段没有 `MarkSpoke` 就不置未读、不推送（`StateEvent.Quiet` 仍是这个含义，`notify.go:348` 不改）。普通线程与普通助手对话不受影响。
- **送达兜底**（主线回合结束后，与 M36 承诺核查同一钩子 `mainStateChanged → 3 秒后读活动分支`）：回合链由主人消息开启、链内没有 `tell_owner` 调用、最后一条 assistant 有文本 → 以它写一条 `main_messages`（`source = fallback`，`anchor_entry_id` = 该条目），置未读并推送。同一开启消息至多一次。自动回合以纯文本结束：不追问（D1），草稿留在幕后。
- **收尾提醒**（D2）：主人回合链里发过 `tell_owner`、其后又有工具调用、最后没再发 → 追问一次（`[Oryn self-check · automatic] You did more work after your last message but did not tell the owner the result…`，Tag `chk_`，不计分段回合数）。
- **承诺核查**改读本回合链的 `main_messages`（不再读草稿）。
- **推送**（D3）：主线回合结束且本段有 `main_messages` 时推一次，正文取本段最后一条消息（`notify` 对主线改读 `main_messages`）。

**`main_messages` 表**（同一迁移）：

```sql
CREATE TABLE main_messages (
    id              TEXT    PRIMARY KEY,                -- mmsg_<ULID>
    thread_id       TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    bot_id          TEXT    NOT NULL,
    text            TEXT    NOT NULL,
    source          TEXT    NOT NULL CHECK (source IN ('tool', 'fallback', 'legacy')),
    tool_call_id    TEXT,                               -- source = tool
    anchor_entry_id TEXT,                               -- fallback / legacy：承载正文的 assistant 条目
    turn_key        TEXT,                               -- 开启回合链的 user 条目 id（尽力而为）
    created_at      INTEGER NOT NULL,
    UNIQUE (thread_id, tool_call_id)
);
CREATE INDEX main_messages_thread ON main_messages (thread_id, created_at);
```

- **历史回填**（一次性，启动时按 `search_state` 同样的进度键执行）：主线现有转录按现在 `mainBrief` 的口径（每回合最后一条有文本的 assistant，含 `stay_silent` 的回合跳过）写 `source = legacy`。
- **切换时刻**：`assistant_settings.main_speech_since`（迁移写入）。Web 与服务端都以它区分新旧回合：之前的回合按旧规则显示，之后的回合按新规则。

### 5. 读取方改读 `main_messages`

| 读取方 | 改动 |
|---|---|
| 推送正文 `notify` | 主线读本段最后一条 `main_messages` |
| 近况 `mainBrief` | 「你」一侧读 `main_messages`，主人消息仍读 entries，按时间合并取最近 12 条 |
| 主人记忆 `ownermem` | 主线的助手侧取 `main_messages`（主人话仍读 entries） |
| 全文搜索 | 新迁移改 `search_source`：主线 `created_at ≥ main_speech_since` 的 assistant 条目，正文只取 `tell_owner` 调用的 `arguments.text`（草稿不进索引）；兜底消息的正文本来就是 assistant 文本，按条目照常索引（例外：草稿型 assistant 条目若恰好是兜底锚点会被索引，其它草稿不会——实现上视图判断 `entry_id IN (SELECT anchor_entry_id FROM main_messages)`） |
| `search_history` / `read_thread`（读主线） | 助手侧给 `main_messages`，草稿不返回 |
| 承诺核查 | 见上 |
| Web | 见下 |

### 6. Web

- `mainline.ts foldMainline` 重写（`ts ≥ mainSpeechSince` 的回合）：`tell_owner` 调用渲染为助手气泡（流式时随参数显示），兜底消息按 `anchor_entry_id` 渲染为气泡（锚点列表随主线条目一起取：`GET /threads/{id}/main-messages` + `index.patch` 时刷新）；其余 assistant 正文、思考、工具卡、自动消息收进相邻气泡下的「幕后」；没有任何消息的回合折成一行「没有打扰你」。旧回合保持现有规则。删 `STAY_SILENT_TOOL`、`silentReason`。
- 「在新对话中继续」改取该回合的 `main_messages` 文本。
- 设置 → 身份：助手卡片加头衔与 persona（多行，30000 字计数）；设置 → 全局助手加「Bot 技能」卡片（D4：列出、查看、查看历史版本、删除）。
- WS `assistant.identity.changed` → 身份查询失效。

## 步骤（每步单独提交，带测试）

1. **S1 存储**：`0091_bots.sql`（`bots`、`main_messages`、`bot_skills`、`assistant_settings.main_speech_since`）、sqlc 查询、`make gen`、`store_test` 表清单。验收：`go test ./internal/store/...`，`make check-gen` 干净。
2. **S2 身份**：`internal/identity` 校验下沉；`EnsurePrimaryBot`；REST 身份读写主 Bot、新 schema 字段；`assistant.identity.changed`；推送标题与头像 hash 改读主 Bot；`putAssistantIdentity` 对助手关闭。验收：现有 `api` 身份测试改走主 Bot 后通过；迁移回填测试；WS 事件测试。
3. **S3 提示词**：名字 / 头衔 / persona 注入。验收：`prompt_test.go` 新增用例；Space 锁定测试不变。
4. **S4 自管理工具**：`update_profile`、`set_effort`、`write_skill`、信任分级、确认卡、意图分级、审计枚举、技能下发与 REST。验收：主人回合直接生效 / 自动回合出卡（批准后生效）/ 受限主线拒绝；`set_effort` 在线切档与 `default` 复位；技能写入后出现在下一次 `CoordinatorSetup` 清单、保留 20 版、删除墓碑；`TestIntentClassCoversEveryAssistantTool` 通过。
5. **S5 `tell_owner` 与主线语义**：工具、`Seq` 串行、`MarkSpoke`、取消 `stay_silent`、受限主线、送达兜底、收尾提醒、承诺核查改读记录、推送。验收：多条 `tell_owner` 按序落库；沉默回合不置未读不推送；主人回合纯文本 → 兜底一次；自动回合纯文本 → 无消息；收尾提醒一次；`endTurn` 结果带 `orynEndTurn`；现有 `inbox / main_episode / restricted / research / quiet / handoff` 测试按新语义更新后通过；`e2e_m19_test.go` 主线用例改为 `tell_owner`。
6. **S6 读取方与回填**：近况、主人记忆、搜索迁移、`search_history` / `read_thread`、历史回填。验收：近况与记忆只含已发送消息；草稿搜不到、`tell_owner` 正文搜得到；回填幂等。
7. **S7 Web**：主线渲染、在新对话中继续、身份与技能设置、WS 失效、i18n、mock fixtures。验收：`bun run check`、`mainline.test.tsx` 与 `Transcript.test.tsx` 新用例；在桌面浏览器里打开主线与设置页截图确认。
8. **S8 文档**：`docs/features.md`（全局助手、主线）、`docs/protocol.md`（新章节「M37：主 Bot」：表、工具、WS、确认动作、`main_speech_since`）、README、研究报告第 6 节 B1 标为已落地。

全部完成后跑 `go test ./internal/coord/ ./internal/threads/ ./internal/notify/ ./internal/ownermem/ ./internal/search/ ./internal/api/ ./internal/server/`、`go vet ./...` 与 Web `bun run check`。

## 风险

- **自动回合仍能直接改定时**：B1 只给 persona / 技能加卡，`set_schedule` 的新建与修改留给 B2 守门人；在此之前，被注入的自动回合理论上能给自己设定时。缓解：定时本就带「agent 定义」标记且有限速；B2 第一优先处理。
- **`OwnerTurn` 是整段黏性的**：主人插话进自动回合时会被当作自动回合，Bot 自管理会多出确认卡（只降级不越权）。
- **送达兜底与新消息竞争**：3 秒延迟内主人又发了消息，兜底消息会出现在新回合之后。按开启消息去重，只多不丢。
- **模型不习惯显式发送**：第三方模型容易「忘了说」。兜底只覆盖主人回合；自动回合忘了说就是沉默（D1），值得说的事可能漏掉——上线后按日志看漏报率，必要时改 D1。
- **Web 新旧回合两套规则**：以 `main_speech_since` 分界，旧回合永远按旧规则；测试覆盖跨界的一段。

## Assumptions & contingencies

- Core 对 `host_tool_call` 帧按同批调用的书写顺序发出（`host-tools.ts` 固定 `shared`，执行按记录顺序启动）。若发现乱序，改为在 Core 的宿主工具定义里支持 `concurrency: "exclusive"`（`agent-loop.ts:4014` 已有该机制），把 `tell_owner` 标为独占。
- 宿主工具结果的 `orynEndTurn` 由 Core `isOrynEndTurnToolResult` 识别（`oryn-v19.2.0-6` 已有）。

## 需要主人拍板的决策

| # | 问题 | 选项 | 推荐 |
|---|---|---|---|
| D1 | 自动回合（定时、回报、研究）以纯文本结束、没调 `tell_owner` | A. 当作沉默，草稿留在幕后；B. 追问一次「要说就用 tell_owner，没人在等就结束」 | **A**：新语义下沉默就是「不调 tell_owner」，模型常以一句「无需处理」收尾，B 会让几乎每个沉默的自动回合多跑一轮 |
| D2 | 主人回合发过消息、之后又干了活却没再汇报 | A. 追问一次；B. 不管 | **A**：只在主人亲发的回合，每回合链至多一次 |
| D3 | 完成推送 | A. 回合结束时推一次，正文取最后一条消息；B. 每条 `tell_owner` 都推 | **A**：先应答 + 里程碑会有多条，逐条推太吵 |
| D4 | Bot 自己写的技能，主人在哪管 | A. 设置里列出、查看、看历史版本、删除；B. 先不做界面，只能问助手 | **A** |
| D5 | `set_effort` 与「设置 → 全局助手」里的思考档位 | A. Bot 设的覆盖设置值，主人改设置时清掉 Bot 的覆盖；B. 只有主人能改，不做 `set_effort` | **A** |
