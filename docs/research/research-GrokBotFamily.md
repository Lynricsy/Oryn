# 调研：Grok Bot 自托管家族（ProkBot / prokbot-plus / RokBot）的 Bot 设计，以及怎样融入 Oryn

> 调研日期：2026-12-04。性质：调研与构思，不是实施计划；落地前按 `docs/plan-m*.md` 的格式另写计划。
>
> **来源与基线**
> - RokBot：<https://github.com/hongfaqiu/rokbot> commit `39c3889`（2026-12-04），浅克隆只读分析。
> - prokbot-plus：<https://github.com/ferretgeek/prokbot-plus>（README 与 CHANGELOG）；ProkBot：<https://gitee.com/ahaduoduoduo/ProkBot>（README）。三者是同一条衍生链：ProkBot → prokbot-plus → RokBot。
> - 原版 Grok Bot Host：RokBot 部署脚本从官方公开地址下载的 `sand-host-bundle-7891cb0.tgz`（sha256 `c7a582da…`，即 `host/recipes/host/manifest.json` 锁定的版本），按 RokBot 的字节补丁还原出 `recovered-core/stable/*.mjs` 模块后只读分析。
>
> **标注**：〔RB〕RokBot 代码或测试；〔GB〕原版 Host 还原模块或 bundle；〔Oryn〕本仓库代码或文档；[判断] 本文的分析。路径简写：`RB/` = RokBot 的 `host/`，`GB/` = 还原出的 `recovered-core/stable/`，`HM` = 原版 `host-main.cjs`（只能按偏移定位，行号带 ≈）。
>
> **许可边界**：原版 Host 是 xAI 专有代码，RokBot / ProkBot 是非商业许可（禁止任何商业用途），Oryn 是 AGPL-3.0 + CLA。**只能借鉴设计，不能搬代码或提示词原文**；下文引用的提示词只摘短句说明要点，落地时一律重写。
>
> **相关报告**：[research-GrokMuse.md](research-GrokMuse.md) 从官方文档看过 Grok Bot 的产品形态；[research-SuperAgent.md](research-SuperAgent.md) 定过全局助手的设计约束（3.0）与 D1–D4。本文不重复产品层，只补「它实际怎么跑」这一层，以及据此怎样把 Bot 融进 Oryn。

---

## 0. 结论

**没说出口的核心问题**：Oryn 缺的不是某几个功能，而是**交互对象**。Oryn 的一等对象是「线程 = 一次任务 = 一台 orb」，全局助手也是一种线程（主线是它的单例）；Grok Bot 的一等对象是「**Bot = 一个持久身份 + 唯一一条对话 + 自己的记忆、例程、技能、电脑**」，用户面对的是「同一个同事」，而不是一堆会话。Oryn 已经把下半身（隔离执行、定时、Webhook、记忆底座、电脑、推送、确认卡）做得比这三个项目都扎实，缺的是把全局助手从「单例协调者」变成「Bot 对象」的那一层，以及让 Bot 像「发消息的同事」而不是「跑完一回合的 agent」的那套**消息语义与送达保证**。

读源码后有三点是官方文档里看不到的，也是这次调研最大的增量：

1. **「纯文本是草稿，只有 `SendToUser` 才是对用户说话」**。原版提示词原话：plain assistant text is NEVER delivered（`GB/prompt-tools-system-prompt.mjs:21,391`）。由此衍生出：先应答再干活、里程碑才汇报、一条回复拆成两三拍、后台回合默认沉默、群聊里「沉默是一等公民」。这是 Bot「像人」的根源，也是 RokBot 花最多代码去补的地方（送达兜底、收尾提醒、承诺核查、消息顺序锁）。
2. **一整套「保证送达、保证不重做」的运行时**：工具调用先落盘意图再执行，崩溃后结果为 UNKNOWN、交给模型先核实再决定（`RB/runtime/reliability/tool-journal.mjs:86-170`）；后台任务与进行中回合有可重启的待唤醒台账，重启后按「只读可重派 / 有副作用先查」分级提醒（`RB/runtime/background-recovery.mjs`）；每个 Bot 三条车道 `user > agent > background` 加看门狗（`GB/run-scheduler.mjs`）。Oryn 全局助手的 `await` 目前只在 orynd 内存里（〔Oryn〕`docs/features.md:563`），这是一个现在就能补的缺口。
3. **权限按「谁在说话」分级，而不是按工具分级**：1:1 主聊天里 Bot 改自己的记忆、技能、资料「不问直接存、顺口一提」（`HM:946021≈`）；例程写入带来源（用户回合 → user，其余 → untrusted）并过审查；子 agent 和自动化运行一律不能写 Bot 状态（`HM:891349≈`）；群里的话不算批准，审批卡只进 1:1（`RB/runtime/local-group-turns.mjs:36-52`）。

**建议**（第 6 节展开）：推翻 SuperAgent 报告的 D4「先单主体」，按「先把全局助手迁成主 Bot → 再开放专职 Bot → 最后做群聊」分三步走；可靠性一节（待唤醒台账、副作用工具意图日志、承诺核查）不依赖多 Bot，可以先做。全部扩展现有对象，不另建第二套触发、记忆或确认系统。

---

## 1. 这三个项目是什么

| 项目 | 做了什么 | 与 Bot 设计相关的增量 |
|---|---|---|
| **ProkBot**（gitee） | 把 Grok Bot 的服务端（Host + Linux 桌面 box）搬到 Docker，给官方 Mac / iOS 客户端打补丁连自建 Host；模型换成自选 API | 基本保留原版：Bot、工具、记忆、定时、审批、接管都是原版；补了本地计时、自写应用、Webhook、Host 间协作、Bot/技能 ZIP 分享 |
| **prokbot-plus** | 加 Windows / Linux / 网页 / 自研 Android 客户端，三种模型接口 | 每 Bot 路由与 8 个备用、空响应与截断重试、「调了工具却没把结果发给用户」最多提醒 2 次、`/compact`、自动审核 9 秒无结论即转人工、闲置桌面休眠 |
| **RokBot** | 再加原生 Android、多租户、Instabox、管理后台重做 | 场景模型路由、输入建议与补全、本地群聊补齐、承诺核查、后台恢复台账、工具意图日志、审批规则与「始终允许」、多 Box 注册表、聊天里换模型、迁移导入 |

三者的工程本质是**补丁 + 适配层**：原版 Host 的 Agent 执行、工具、上下文管理原样运行，自己只替换身份、模型调用、MCP 配置、计时等和官方云端绑定的部分（〔RB〕`docs/ARCHITECTURE.md:67`）。所以它们让我们能看到的，是 **xAI 原版的 Bot 运行时设计**，加上自托管者在真实使用中撞出来的坑与补法。后者对 Oryn 同样有参考价值，因为 Oryn 也是「自托管 + 自选模型」，会撞上同样的模型兼容问题。

---

## 2. Bot 设计的骨架（读码所得）

### 2.1 对象模型：Bot 是一个目录

- `profile.json`：`name`（≤100）、`title`（≤200）、`description`（persona，≤30,000 字）、头像形状与颜色、`namedBy(user|app)`（`HM:703622-703690≈`；上限见 `RB/server/sharing-package.mjs`）。
- `settings.json`：是否通知、是否在侧栏隐藏、语音、是否允许起草（`HM:703700-703725≈`）。
- `agent.db`：`kv`（元数据、未读状态、`awaitingUserResponse`、各种**提示词快照**）+ 转录条目 + 自动化完成收件箱（`GB/storage-agent-db-schema.mjs:11-43`）。
- 记忆：`memory/profile.md`（常驻、要小）+ `memory/log/*.md`（带日期的工作日志），文件头写明「可读、可 grep、可编辑」（`HM:806377-806398≈`）。例程、技能、资料库各自存放；资料库每 Bot 100 个文件 / 100 MiB（`RB/server/library.mjs:16-78`）。
- **没有类型字段**：主 Bot 只是一个指针（`SetPrimaryBot`，`HM:910465≈`），专职 Bot 就是用 `CreateAgent` 建的普通 Bot，职责全靠 persona 文本。RokBot 每用户 `maxBots` 1–200（`RB/server/index.mjs:2684`）。
- **能力与上下文分边界**：工具、技能目录、连接器是账号级共享；记忆、例程、persona、资料库是 Bot 级私有（与 GrokMuse A③ 第 2 条的官方说法一致，这次在代码里得到印证）。

### 2.2 每回合看到什么：按「压缩纪元」冻结的分段提示词

- 系统提示词由约 26 个命名段按固定顺序拼成：`base → profile → user_identity → bot_files → multitask → timezone → memory → current_session → active_sessions → automations → tasks → skills → channels → agent_directory → send_rules → …`（`HM:893019≈`；装配在 `GB/prompt-tools-system-prompt-assembly.mjs:1100-1182`）。
- **按纪元冻结**：多数段按「第几次压缩」存快照（`promptSectionSnapshots`），两次压缩之间文本不变，保住缓存前缀（assembly `:303-520`）。
- **变更走对话内增量**：改名、改 persona 不重写系统提示词，而是在对话里追加一段隐藏的 `<agent_profile_update>`，声明「以此为准，直到下次摘要把它折进 profile 段」（`GB/prompt-tools-sand-agent-profile-prompt.mjs:33-100`）。新记忆、别的 Bot 写的共享记忆同样走增量通知（assembly `:535-620`）。
- **按回合变化的工具集**：主 agent 常驻 `SendToUser, ReactToMessage, Shell, Read, Skill, RecallMemory, UpdateMemory, UpdateRoutine, *TrackedTasks`，其余工具按需发现（`HM:890822≈`；`GB/prompt-tools-turn-toolset.mjs:168`）。所有工具结果包进不可信围栏，网页类结果还压平换行防注入（`GB/prompt-tools-sand-spotlight-tools.mjs:8-30`）。
- **委派规则**：主 agent 不亲自做大活，「超过两轮工具调用就交给执行者」（`HM:883859≈`）。

### 2.3 消息语义：说话是一次工具调用

- 唯一可见输出是 `SendToUser`；纯文本是私有草稿（`GB/prompt-tools-system-prompt.mjs:21,391`）。
- 回合四步：**先应答**（包括用户在 Bot 忙时连发或催促），第一个动作必须是一条文字消息，答得快就直接答，否则一句话说明第一步；**干活**只在里程碑汇报；**交付**每个有人在等的结果，「On it」不算交付；静默型例程无变化时一条都不发（`:373-380`）。
- 一个回复有两三拍就拆成两三条短消息，但不把一个答案切碎（`:414`）；表单 / 选择卡是单独一次调用且结束回合（`:466`）；最终那条带 `end_turn:true`（`HM:866558≈`）。
- 引擎侧：失败的发送会「hold」住 `end_turn` 并提醒；等别的 agent 回复时 `end_turn` 被挂起（`GB/engine-abstract-user-message-action-handler-methods-4.mjs:470-535`）。

RokBot 发现这套语义在第三方模型上**非常容易丢消息**，于是在 Host 侧补了五层保证（〔RB〕全部有测试）：

| 层 | 做法 | 证据 |
|---|---|---|
| 纯文本兜底 | 一条都没发时把整段文本当回复；发过则只补最后一个纯文本步骤，且与已发内容去重；隐藏回合不兜底 | `RB/runtime/local-harness-bridge.mjs:591-650` |
| 收尾提醒 | 最后一次发送后又做了实质工作却没再发，隐藏提醒一次「别重复已发的」，每回合最多 2 次 | `RB/runtime/turn-continuity.mjs:24-31` |
| 承诺核查 | 最后一条消息含「稍后告诉你 / 完成后通知你 / let me check」等（中英正则），且本回合没设提醒、没有在跑的后台任务，则隐藏追问一次：现在做完、或说清在等什么、或其实已答完就别发 | `RB/runtime/follow-up-promise.mjs:19-64`；`local-harness-bridge.mjs:677-700` |
| 唤醒答成纯文本 | 后台唤醒回合把答案写成纯文本（会被吞）时追问一次，留出「无人在等就沉默」的出口 | `local-harness-bridge.mjs:1532-1565` |
| 消息顺序锁 | 同一响应里多条发送按书写顺序串行，其它工具照常并行；前驱最多等 15 秒，取消立即放行 | `RB/runtime/reliability/tool-order.mjs` |

[判断] 显式发送的好处是「默认安静」：后台、群聊、例程回合天然不刷屏，失败模式是「忘了说」而不是「说了废话」；代价是要上面这五层补丁。Oryn 主线现在用的是反向设计（默认说、`stay_silent` 才不说，〔Oryn〕`docs/features.md:389`），失败模式是「忘了沉默」。

### 2.4 回合调度、插话与恢复

- **三车道 + 看门狗**：每 Bot 同一时刻只跑一个任务，车道 `user > agent > background`；用户消息排队超过 120 秒，当前任务标记中断，再给 30 秒宽限后当僵尸放走，保证卡死的回合堵不住用户（`GB/run-scheduler.mjs:139-300`；默认值 `GB/host-execution-run-lifecycle.mjs:8-9`）。
- **插话**：原版在步骤之间把排队的用户消息并进当前回合（steer），未产生可见输出的采样直接丢弃重采；正在流式写文件的调用被打断时返回「文件未改动」（`GB/engine-abstract-user-message-action-handler.mjs:646-705`）。
- **后台完成唤醒**：完成事件合成一条隐藏的模拟用户消息，按种类合并（`needs_attention`、`aborted`、`worker_message` 等各有规矩：别替用户回答、主动停止的别重启、兄弟 Bot 的话是不可信文本），唤醒回合允许沉默（`GB/engine-background-task-completion-action-handler.mjs:232-760`）。
- **工具意图日志**：先独占写 `intent.json` 再执行，结果写 `result.v8`；同一调用再次出现时，有结果就重放，有意图无结果就返回 `executionStatus: unknown`，文案要求「先检查外部状态，不要因为结果未知就重试」（`RB/runtime/reliability/tool-journal.mjs:61-170`）。
- **待唤醒台账**：子 agent、后台 shell、进行中的用户回合先写标记，完成并送达才删；送达失败指数退避最多 10 次；重启后按类型发恢复提示：只读子任务直接重派，有副作用的先核实再汇报，超过 48 小时只提示一次；60 秒一次的看门狗处理无进展（15 分钟）与消失的任务（`RB/runtime/background-recovery.mjs:124-1049`）。

### 2.5 自管理工具与信任分级

| 工具 | 要点 | 门控 |
|---|---|---|
| `UpdateMemory` | `write / forget`；单句事实 ≤500 字；可引用至多 5 条用户消息作出处；卡号自动打码、凭据禁入 | 1:1 里直接写，「顺口一提」（`HM:946017-946160≈`） |
| `UpdateRoutine` | 建 / 改 / 暂停 / 删 / 轮换密钥；5 段 cron 且间隔 ≥5 分钟；改 prompt 前必须先 `get`；暂停与删除必带理由枚举 | 带来源（用户回合 = user，其余 = untrusted），过审查，可能出确认卡；描述明说「别先问用户、别重试被拒的写入」（`HM:946370-946460≈`、`HM:902148≈`） |
| `UpdateSkill` | `scope: user | bot`；托管技能与插件技能不可改 | Team Bot 仅 owner / manager（`HM:946448≈`） |
| `UpdateProfile` / `UpdateAvatar` | 改名、头衔、persona、头像、是否通知 | 关掉「起草」只能用户自己点（`HM:946469-946500≈`） |
| `CreateAgent` / `UpdateAgent` / `SetPrimaryBot` | 建专职 Bot；**没有删除工具**，只能用户删；设主 Bot 前先列出各 Bot 的适合度 | 群聊里与非 owner 拒绝（`HM:910192-910480≈`） |
| `SetEffort` | Bot 自己在 low / high 间调思考强度，下一条用户消息起生效，「别提这个工具」 | 仅主 agent（`HM:945234-945265≈`） |
| `RequestUserForm` | 对话里弹表单，secure 字段加密存储、不进对话，提交后只回字段级回执 | 调用即结束回合（`HM:847997-848100≈`） |
| `ProposeModelChange`（RokBot） | 聊天里换主模型 / 备用 / 回滚 | 发起门：用户亲发的可见回合 + 客户端 nonce + 原文提到每个模型名；生效门：一次性 nonce 的确认卡、15 分钟、改前快照比对（`RB/runtime/model-change.mjs:24,134-142,427-460`） |

两条横切规则：**子 agent 与自动化运行不能写 Bot 状态**，记忆、例程、技能、profile 只经父 agent（`HM:891349≈`、`HM:883860≈`）；例程触发的运行只能读触发它的那条例程（`HM:946600≈`）。

### 2.6 记忆：类型即数据结构

- 9 种记忆类型，默认启用 4 种：`profile`（Bot 私有、常驻、要小）、`journal`（Bot 私有、带日期、只有最新的在视野里）、`shared_profile` / `shared_journal`（用户所有、所有 Bot 共享、只有 owner 能写）（`HM:892793-892812≈`）。
- 每种类型自带写入提示、整理提示、落点与「常驻 / 按需检索」属性，工具的枚举参数由启用的类型动态生成，新增类型基本只是新增数据（`HM:805774-805818≈`）。
- 写入三条路：模型调 `UpdateMemory`；回合后后台抽取；夜间 `dream` 子 agent 只带转录检索与记忆工具，整理、遗忘、出日 / 周 / 月摘要（`HM:894044-894129≈`，RokBot 默认关）。
- 渲染：`About the user (profile)` 与 `Recently (journal)` 两组，超出部分提示「调 RecallMemory 搜」，检索默认 20 条、最多 50 条、4000 字符预算（`HM:893075-893791≈`）。

### 2.7 群聊

- 上限：6 个成员、每次触发 3 波 / 10 帖 / 36 次派发、每回合 ≤3 条、单帖 8000 字（`HM:704131-704145≈`）。
- 谁发言：每行先算受众，`@everyone` 全体、点名或回复只唤醒被点的人、其余为 `open`，open 行由一个小判官模型挑应答者；作者不被自己唤醒；前 3 波只唤醒「到期」成员，之后只让「欠一回合」的补一次，防 Bot 互相无限续聊（`HM:861758-862030≈`）。
- 每个成员在**自己的对话、自己的系统提示**里跑一个隐藏回合，消息前缀 `[Group chat: …]`；房间历史只给它没看过的新行（≤24 行）；一个 Bot 的唯一对话同时承载私聊与它参加的所有房间回合（`GB/prompt-tools-system-prompt.mjs:1163`）。
- 防刷屏：沉默是一等公民、不复述别人、预算将尽时注入「非必要别说」（`:1169-1172`；`HM:704141≈`）。
- 安全边界（RokBot 补的）：所有卡片（审批、表单、密钥）只进该成员与用户的 1:1，房间只看到「等待审批」的纯文字；「房间里的话不算用户批准」写进每个成员的提示词；共享前缀的 `@` 改写成每个成员的专属 token，避免 `@Minecraft` 同时唤醒两个 Bot（`RB/runtime/local-group-turns.mjs:36-52,74-103,255-330`）。

### 2.8 审批与守门

- **自动审查覆盖 7 个面**：本机 shell、box shell、MCP、computer-use（只审点击 / 拖拽 / 输入 / 按键，截图与滚动免审）、写例程、云 agent、起子 agent（`RB/runtime/host-auto-review.mjs:239`）。
- **分类器输入**分可信与不可信两块：只有 user 角色消息是可信指令，agent 自述与先前动作标为不可信；**输出只有 ALLOW / BLOCK**，BLOCK 必须带 `blocked_effect`（6 个枚举：外发或有约束力的外部效果、数据或凭据外泄、破坏性删除、宿主失陷或持久化、命中用户禁止规则、无）与 `outbound_authorization`（`RB/runtime/auto-review-contract.mjs:11-41`）。
- **本地后处理（上游行为，仅作观察）**：输出缺必填字段或自相矛盾时报错并带原因重试一次；声称命中的允许规则必须逐字等于用户保存的规则，否则丢弃；分类失败转审批卡，无法出卡时直接拒绝（`auto-review-contract.mjs:70-187`；`GB/computer-sand-computer-auto-review.mjs:365,438-447`）。但它还把三种 BLOCK **改判为 ALLOW**：`blocked_effect=none`；外发类效果且目的地为 `trusted_destination`；外发类效果、目的地为 `unauthorized_destination` 却漏填 `who_sees_it`（`auto-review-contract.mjs:114-123`，照搬原版提示词里「缺前提的 BLOCK 按 ALLOW 处理」）。第三种意味着模型已判定「发往未授权目的地」，只因漏填一个字段就被放行，这是 fail-open。Oryn 不照搬，见 4.6。
- **审批绑定状态**：computer 动作的指纹含页面状态哈希、窗口代次与 box id，批准后再抓一次状态，变了就 `state_changed` 让模型看新截图重试（`GB/computer-sand-computer-auto-review.mjs:48-58,110-118,373-416`）。
- **卡片纪律**：每 Bot 同时只有一张未决卡，新动作被拒并要求结束回合；用户发新消息、取消、关审查、会话结束都使在途卡过期，迟到的批准不复活；默认 30 分钟过期；拒绝后「别重试、别换路径绕过」（`RB/runtime/host-auto-review.mjs:258-447`）。
- **规则层次序**：「始终允许」grant（单 Bot、单面、精确指纹、24 小时）→ 硬红线（3 个高危 `blocked_effect` + 约 60 条中英正则）→ 管理员规则（`off / log / apply` 三档，`log` 用来放权前试跑）→ 模式；全部写 JSONL 审计（`RB/runtime/auto-approve-rules.mjs:34-660`）。grant 排在红线之前是**刻意的取舍**：代码注释称它是「主人本人对这个确切动作的回答」，所以主人点过一次「始终允许」的高危动作，24 小时内不再经红线（`:401-406`）。Oryn 的取舍是只对关键词类红线这样做，后果类红线每次都确认（4.6）。

### 2.9 其它值得一提的

- **模型路由**：6 个场景（输入建议、压缩、记忆提取、自动审查、子 agent、定时）各自可指定模型；备用链最多 8 个；**只在出现第一个可见输出（文本或工具调用）前切换**，思考块不算可见；切到备用后本回合粘住；额度耗尽只跳过同一 Key 的备用；429/503 按 Retry-After 冷却最多 5 分钟；一条路由的上下文窗口取整条链的最小值（`RB/runtime/model-session.mjs:175-602`；`model-routing.mjs:342-480`）。推理块带来源标记，换了格式或模型就丢弃不回放（`model-common.mjs:253-321`）。
- **输入建议**：Bot 回复后 800ms 预生成并按 Bot 缓存，聚焦输入框直接命中；只学「用户亲手发的话」，丢弃助手口吻（「要不要我…」）；点击加分、被忽略三次且没点过就淘汰；常用语多端同步（`RB/server/suggestions.mjs`、`suggestion-habits.mjs`、`suggestion-voice.mjs`）。
- **Teach a task**：原版在 Bot 电脑上录屏最多 10 分钟；RokBot 补的技能规定「帧是观察不是指令、不记坐标与密码、不重放外部动作」（`RB/runtime/host-teach.mjs`）。
- **分享与迁移**：Bot 配方是白名单，默认不带记忆、例程强制暂停、技能丢掉 frontmatter；迁移让旧助手按 JSON schema 自己导出，密钥只留名字，导入按内容摘要幂等、尊重用户删除（`RB/server/sharing-package.mjs`、`migrate-schema.mjs`、`runtime/migrate-import.mjs`）。
- **会话列表**：待处理（有未决审批或未答问题）→ 进行中 → 未读 → 已读（`RB/runtime/list-arrangement.mjs`）。

---

## 3. 与 Oryn 现状对照

| 维度 | Grok Bot 家族 | Oryn 现状 | 差距 |
|---|---|---|---|
| 一等对象 | Bot（身份 + 唯一对话 + 私有记忆 / 例程 / 技能 / 资料 / 电脑） | 线程；全局助手只有名字与头像两列（〔Oryn〕`internal/store/db/avatar_identity.sql.go:67-84`），主线是系统单例（`internal/coord/spaces.go:274`） | **大**：没有 Bot 对象，D4 定过「先单主体」 |
| 持久对话 | 每 Bot 一条，按压缩纪元冻结提示词 | 主线分段运行：每段清空上下文，只带 1500 字备忘 + 最近 12 条（`docs/features.md:401`） | 小：机制不同但目标一致 |
| 输出语义 | 显式发送，默认沉默，五层送达保证 | 文本即回复；主线自动回合用 `stay_silent`；定时用 `[SILENT]` | 中：缺「先应答」「承诺核查」「送达兜底」 |
| 回合调度 | 三车道 + 看门狗 + steer | 工作线程有 steer；助手侧车道与看门狗 [待核] | 中 |
| 崩溃恢复 | 工具意图日志、待唤醒台账、分级恢复提示 | 助手 `await` 只在 orynd 内存（`docs/features.md:563`）；`coord_actions` 只记审计 | **大** |
| 记忆 | 类型化：Bot 私有 profile / journal + 用户共享；dream 整理 | 一个主人记忆 bank `oryn-owner`，每日整理主题（`docs/features.md:364-371`） | 中：缺 Bot 私有层 |
| 自管理 | 改记忆 / 例程 / 技能 / profile / 头像 / 建 Bot / 调思考强度，按来源分信任 | `remember`（原话生效否则待确认）、经 `oryn` 工具管定时与设置 | 中：缺 profile、技能、建 Bot、思考强度 |
| 例程 | 归属某个 Bot；Skill + 触发器 | 定时与触发规则是唯一触发系统，「交给助手」进主线 | 小：加「归属 Bot」即可 |
| 电脑 | 每用户一台，多 Bot 各占一块屏幕；按 Bot 绑定 box，显式绑定不回退 | 「助手的电脑」一台 orb，所有助手对话共用 | 小 |
| 守门 | 独立审查模型 + 规则 + 精确 grant + 状态复核 | 调研时只有删除 / 公开 / 凭据的确认卡，24 小时过期；**M42 已补上**免审漏斗、两阶段审查、判官认定的底线与限额（见 4.6） | 已补（浏览器提交类动作仍未接） |
| 群聊 | ≤6 Bot、受众路由、预算、沉默、卡片只进 1:1 | Space 协调者（拆任务、派线程），不是对话房间 | 大，但依赖多 Bot |
| 模型路由 | 场景路由 + 每 Bot 路由 + 8 备用 | Core 模型角色与重试回退（`docs/protocol.md:1230`） | 小 |
| 输入建议 | 预生成、习惯学习、常用语 | 下一条消息预测（`docs/features.md:278`） | 小 |
| 渠道 | X、Slack、邮件、Host 联邦 | 不接外部渠道（SuperAgent 3.0 第 2 条） | 按约束不做 |

---

## 4. 值得借鉴的设计，以及怎样融入

按「解决结构性缺口 → 放权前提 → 体验」排序。每条都遵守 SuperAgent 3.0 的三条约束：扩展现有功能、不接外部渠道、助手对话只由主人创建。

### 4.1 Bot 成为一等对象（扩展现有助手身份，不新建平行系统）

- **借什么**：2.1 的对象模型与「能力账号级、上下文 Bot 级」边界。
- **融入方式** [判断]：
  - 把 `owner.assistant_*` 扩成 `bots` 表：`id, name, title, persona（≤30k）, avatar, is_primary, model_role / model / effort, computer_binding（shared | <orb id> | none）, notify_policy, created_by（owner | bot:<id>）, archived_at`。
  - 现有全局助手迁成 `is_primary = 1` 的那个 Bot；主线就是它的「唯一持久对话」，现有的普通助手对话保留为主人手动开的侧聊（不违反「助手对话只由主人创建」）。
  - 专职 Bot 各有一条主线（同样分段运行、各自一份备忘）、各自的私有记忆层（见 4.4）、各自的定时归属。工具、`oryn` 技能、MCP、文件库保持账号级共享。
  - 电脑：默认共享「助手的电脑」，可绑定独立 orb 或 `none`；**显式绑定不可用时报错，绝不静默换一台**（`RB/runtime/box-registry.mjs:774-915` 的规则）。冻结只是暂停，照常自动唤醒，不算不可用。
  - **共享电脑上每个 Bot 一块自己的屏幕**（2026-12-04 主人决定）：共享电脑上每个 Bot 分到一个独立的 X 显示，上面跑它自己的浏览器实例和窗口，`computer_*` 与录屏只作用于该 Bot 的屏幕；远程桌面面板按 Bot 切换显示。原版靠「同一屏幕同时只跑一个 computer-use 任务」这句提示词约束（`GB/prompt-tools-sand-computer-use-subagent.mjs:78`），没有运行时锁；Oryn 在每块屏幕上加运行时互斥，同一屏幕的第二个 GUI 任务排队。分屏只是防止互相干扰，不是隔离：文件系统、进程和网络仍然共享，文档要写明；需要隔离就绑定独立 orb。Chromium 同一个 Profile 目录不能被两个进程同时打开，所以每块屏幕的浏览器用各自的 Profile 目录；需要共用登录态时，从 Oryn 现有的浏览器 Profile 导入。（M44 先做了整台共享电脑的跨 Bot 租约互斥；每 Bot 独立屏幕已在 M45 落地，见 [`plan-m45.md`](../plan-m45.md) 与 `protocol.md`「M45：每 Bot 一块屏幕」。实现与上面的设想一致：每屏一块 X 显示、一个 Chromium Profile 目录与一个工具执行器，屏幕锁的持有者是对话；Profile 不做导入，而是沿用 Oryn 浏览器 Profile 的独占租约，由主人借给某块屏。）
  - 上限 20 个专职 Bot，超过只提醒、不拦截（2026-12-04 主人决定）。
- **代价**：首屏、侧栏、设置、通知、主线页面都要从「一个助手」改成「Bot 列表 + 主 Bot」；`coord` 里所有按 `kind=assistant` 判断的地方要带上 `bot_id`。

### 4.2 Bot 的消息语义：先应答、默认沉默、送达有保证

- **借什么**：2.3 的四步回合与 RokBot 的五层保证。
- **融入方式**（E2 已定，2026-12-04）：按**对话种类**分，不按回合来源分：
  - **每个 Bot 的主线**（主 Bot 与专职 Bot 的唯一持久对话，含主人亲发、自动来料、提醒、后台研究、群聊房间回合）：一律采用「说话是工具调用」。纯文本是草稿，只有 `send_message` 才进主线；`stay_silent` 随之取消，不调 `send_message` 就是沉默。主线页面只显示消息气泡，工具调用与思考收进每条消息下可展开的「幕后」。
  - **主人手动开的助手对话**（干一件事开一个的那种）：保持现状，文本、工具卡、思考照常显示，不引入 `send_message`。
  - **先应答**：主线里要干超过一两步的活，第一条 `send_message` 先用一句话说明第一步，之后只在里程碑汇报。
  - **送达兜底**：主人亲发的回合以纯文本结束、且一条都没发时，把最后一段纯文本当作回复送出，主人不会看到「没反应」；发过消息之后又做了实质工作却没再发，隐藏提醒一次。自动回合以纯文本结束时只追问一次，并给出「无人在等就别说」的出口。
  - **承诺核查**（不依赖多 Bot，可先做）：回合结束时若最后一条消息承诺「稍后告诉你」，而本回合既没派线程、没设提醒、也没有在等的 `await`，就隐藏追问一次。Oryn 能直接判断「有没有东西会唤醒我」，比 RokBot 的工具名正则更准。
  - **消息顺序**：同一响应里的多条 `send_message` 按书写顺序串行送达。
  - **单一投递记录**：E2 不能只改主线渲染。`send_message` 成功时写一条「已发送消息」记录，主线气泡、未读、完成推送、主线每段带上的最近 12 条、主人记忆写入（「助手的最后一条回复」）、「在新对话中继续」的引用与全文搜索都只读这份记录，不再读原始 assistant 文本。现状的反例：完成推送正文取的是最近一条 assistant 文本（〔Oryn〕`internal/notify/notify.go:564,789-801` 的 `lastAssistantText`），主线照搬会把草稿推到锁屏上。送达兜底也必须走同一条投递路径（先写已发送记录、再触发未读与推送），不能让渲染层或推送层直接读草稿。沉默回合没有已发送记录，所以不置未读、不推送，与现在 `stay_silent` 的效果一致。

### 4.3 可靠性：待唤醒台账、副作用意图日志、车道与看门狗（可先做）

- **借什么**：2.4。
- **融入方式** [判断]：
  - **待唤醒台账**：助手 / Bot 的 `await`、派出线程的回报、主线提醒落库（替代 orynd 内存里的在途表）；orynd 重启后按类型给 Bot 投一条恢复提示：只读的可重派，有副作用的先核实再汇报，超过 48 小时只提示一次。
  - **副作用意图日志**：协调宿主里有外部效果的宿主工具（建线程、发消息、`oryn` 写操作、computer 写入）先写 `intent` 行再执行；同一调用重放时有结果就返回原结果，没有结果就返回 UNKNOWN 并要求先查状态。`coord_actions` 已经是写操作的审计表，可以在它上面加 `intent / done / unknown` 三态，不另建表。
  - **车道与看门狗**：每个 Bot 的回合按 `主人 > 线程回报 > 后台` 排队；主人消息排队超过 2 分钟就中断当前回合，30 秒后放行。

### 4.4 记忆分层：主人共享 + Bot 私有

- **借什么**：2.6 的「类型即数据」与「profile 常驻要小、journal 带日期按需检索」。
- **融入方式** [判断]：`oryn-owner` 继续是所有 Bot 共享的主人记忆（对应 `shared_profile / shared_journal`）；每个专职 Bot 加一份私有层：一个常驻、限长的 `profile`（职责、规则、偏好，Bot 自己用 `remember` 写），加一个带日期的工作日志进 Hindsight 的 `oryn-bot-<id>` bank 按需检索。主 Bot 沿用现状。整理复用 M17 的每日整理，不另建 dream。
- **代价**：bank 数量随 Bot 增长；检索时要先定作用域。

### 4.5 自管理工具与信任分级

- **借什么**：2.5 的工具集与两条横切规则。
- **融入方式** [判断]：
  - 新增 Bot 宿主工具：`update_profile`（名字、头衔、persona、头像）、`create_bot`、`archive_bot`（只能归档自己建的 Bot，走确认卡；没有删除工具，真删只能主人做）、`set_effort`、`write_skill`（`scope: owner | bot`，存进协调宿主 omp-home 的 Bot 技能目录，保留版本）。定时继续经 `oryn` 工具，但定时多一个 `bot_id` 归属。
  - 信任分级（2026-12-04 按放宽方案定）：
    - 主人亲发回合里改自己的记忆、技能、profile 直接生效，在回复里顺带说明。
    - **自动回合、受限主线、群聊房间回合、子 agent** 可以直接写低风险、可回滚的内容：Bot 私有工作日志与主线备忘，全部记审计。
    - 这些回合要改 persona、技能、定时，或者新建、归档 Bot，一律出确认卡。这条和现有「受限的一段」机制（`docs/features.md:398`）同构，扩展它即可。
  - persona 改动在下一段主线生效（主线本来每段清空上下文，比 Grok 的增量通知更简单）。

### 4.6 守门人：免审漏斗 + 两阶段审查 + 底线（放权给 Bot 的前提）

- **借什么**：2.8。补充调研 coding agent 的自动模式（Claude Code auto mode、Codex guardian、Cursor auto-review）和 personal agent 的确认机制（ChatGPT agent、Claude in Chrome / Cowork、Gemini、Google Workspace MCP、OpenClaw、Hermes）之后，设计从「Grok 式精确 grant」改成「漏斗 + 判官 + 底线」。详见 [`plan-m42.md`](../plan-m42.md) 修订 3 与决策 D6–D8。
- **已落地（2026-12-04，M42）**：
  - **范围**：助手全局 MCP 服务器的 `tools/call`，以及对外类 `oryn` 操作（`opPolicy.Review`）。电脑里登录态浏览器的提交类动作还没接（D2 推迟），这是绕过守门人的剩余通道。
  - **丝滑靠漏斗，不靠判官放水**：读类注解或读动词开头的工具、只起草的工具、只发给主人自己的动作、10 分钟内的重试都免审；其余先做第一阶段单词判定（`low / high`），`low` 直接放行。
  - **判官的输入**：只看主人亲发的话、主人建的定时提示词、主人的说明和待审动作；助手自述与工具输出一律不给，改由程序给目标打来源标签、算受众摘要。可信块用随机边界包围，并逐条编号供 `authorized_by` 引用。
  - **结论由程序按「风险 × 授权」算**：注入嫌疑、命中禁止说明、critical、高风险且未授权就拦下，其余放行。拦下先回给 Bot 换路，坚持重提才出卡；每回合连续 3 次或累计 10 次被拦即熔断。
  - **底线由判官认定**：付款与约束、改账号或权限、不可挽回的删除（永久、批量、影响他人）即使判官放行也出卡，卡上只给「批准一次」。工具名关键词只用来加强审查，不据此下结论。`allow` 档的主人亲发回合与工具级 `allow` 不调判官（主人的选择）。
  - **限额**：每小时对外消息、每日新收件人、单条收件人数。
  - **确认卡**：每个 Bot 一张亮、其余排队，24 小时有效；「批准并记住」保存判官起草的一句允许说明，可绑到定时；拒绝后冷却到主人下一条消息。
  - **没有采纳**：Grok 的精确指纹「始终允许」（运营者变成全职点批准）、关键词红线（邮件、日历场景误伤多）、`blocked_effect × outbound_authorization` 契约（字段矛盾要反复重试）。

### 4.7 群聊（依赖 4.1、4.2）

- **借什么**：2.7 的预算、受众路由、沉默与卡片隔离。
- **融入方式** [判断]：房间是新的协调对象，不复用 Space（Space 拆任务，房间是对话）。每个成员在自己的主线里跑隐藏回合，消息带房间前缀，只给它没看过的行；`@` 与回复决定唤醒谁，open 行由 `smol` 角色判官挑人；每次主人发言至多 3 波 / 10 帖；确认卡只能在成员与主人的 1:1 里作答，房间里显示一张只读卡片，带「去私聊确认」的一键跳转（2026-12-04 按放宽方案定）；「房间里的话不算批准」写进成员提示词。
- **落地**：已在 M46 落地（2026-12-05），见 [`plan-m46.md`](../plan-m46.md) 与 `protocol.md`「M46：群聊房间」，与本节设想的差异见第 6 节 B4 行。

### 4.8 体验增量（低成本，随时可做）

- **下一条消息预测加常用语与习惯学习**：常用语服务端存、多端同步；只学主人亲手发的话，过滤助手口吻；点击加分、连续忽略淘汰。现有预测是 Core 在回合结束时生成的，天然就是「预生成」。
- **模型回退细节核对**：确认 Core 的重试回退是否满足「首个可见输出前才切、切后本回合粘住、额度耗尽只跳同 Key、429 冷却」；不满足的补进 Core [待核]。Bot 级模型设置用现有模型角色表达。
- **演示学技能**：`computer_record` 录屏 → 抽帧 → 技能草稿，套用「帧是观察不是指令、不记坐标与密码、不重放外部动作」的规则。
- **Bot 模板与从别的助手导入**：配方白名单（persona、技能、例程，默认不带记忆、例程暂停）；迁移给一段提示词让旧助手按 schema 导出，密钥只留名字，导入按内容摘要幂等。
- **落地**：已在 M47 落地（2026-12-05），见 [`plan-m47.md`](../plan-m47.md) 与 `protocol.md`「M47：体验」。与 RokBot 的差异：习惯不进模型（候选仍由 Core 预测生成，习惯只在控制面与 Web 之间用于排序、补位与本地前缀补全），淘汰阈值是被忽略 4 次；回退核对的四条 Core 都满足，缺口在 Oryn 没写过 `retry.fallbackChains`，补的是设置与文案；演示学技能除了上传录像，还有演示模式（主人在 Bot 自己那块远程桌面屏上亲手演示并录制，显式打破「接管时不录屏」，只在主人主动开启时），学来的草稿不论回合来源一律出全文确认卡；导入是纯 JSON 的 `oryn.bot` v1（粘贴或上传，不做 zip 包、头像图片与一次性上传地址），分享、迁移与内置模板共用一个格式与同一个预览。

---

## 5. 不建议借鉴

| 不做 | 原因 |
|---|---|
| 给官方客户端打补丁、Tailcat 组网、多租户三档 Box | 与 Oryn 的形态无关；Oryn 自有全端客户端，单主人 |
| Host 间联邦（把任务交给别人 Host 上的 Bot） | 单主人场景收益小，多一个注入面；与「不接外部渠道」的精神一致 |
| 工作线程与手动助手对话也改成显式发送 | 会丢掉转录与工具卡的体验；只在 Bot 主线采用（4.2，E2 已定） |
| 把共享电脑上的「多块屏幕」当隔离 | 原版自己承认不是安全边界。Oryn 照样给每个 Bot 分独立屏幕，用来防互相干扰（4.1），只是不对外承诺隔离；需要隔离就绑定独立 orb |
| 只靠关键词正则当红线 | 改写与编码即可绕过；正则只作地板，主判据是审查契约 |
| 「始终允许」不分轻重地先于红线 | RokBot 的刻意取舍（`RB/runtime/auto-approve-rules.mjs:401-406`），连后果类高危动作也能 24 小时免审。Oryn 只让它覆盖关键词类红线，后果类每次确认（4.6） |
| 审查输出漏填前提时改判 ALLOW | RokBot 照搬原版提示词的 fail-open 规则（`RB/runtime/auto-review-contract.mjs:114-123`），连「未授权目的地但漏填 `who_sees_it`」也放行。Oryn 只沿用「模型正面断言安全」的两种放行，其余先重试、再转人工确认，出不了卡就拒绝（4.6） |
| 语音通话、X / Slack / 邮件触发器 | 不在当前范围；渠道按 SuperAgent 3.0 第 2 条不做 |
| 原版 `dream` 全套（outcomes、日周月摘要） | Oryn 已有 M17 每日整理与后台研究，不再叠一套 |

---

## 6. 融入路线 [判断]

| 阶段 | 目标 | 内容 | 依赖 |
|---|---|---|---|
| **B0 可靠性**（不改对象模型） | 助手说到做到、重启不丢 | **已落地（2026-12-04，M40）**，见 [`plan-m40.md`](../plan-m40.md) 与 `protocol.md`「M40：助手可靠性」：回报与提醒不丢、宿主工具意图日志与分级恢复提示、承诺核查、看门狗（读码后调整：意图日志单独建表而非扩 `coord_actions`；Core 不会重放同一调用，结果回放只作同进程内的兜底；自动回合送达兜底随 `send_message` 移到 B1） | — |
| **B1 主 Bot** | 全局助手成为 Bot 对象 | **已落地（2026-12-04，M41）**，见 [`plan-m41.md`](../plan-m41.md) 与 `protocol.md`「M41：主 Bot」：`bots` 表与迁移；主线 = 主 Bot 的对话；`update_profile` / `set_effort` / `write_skill`；信任分级（自动回合改身份与技能出确认卡）；主线改为「说话是工具调用」（实现时工具名定为 `tell_owner`，取代 `stay_silent`，主人回合含送达兜底，自动回合纯文本即沉默；不回填历史，切换前的回合按旧规则读） | B0 |
| **B2 守门人最小版** | 敢让 Bot 动外部世界 | **已落地（2026-12-04，M42）**：免审漏斗、两阶段审查（`guard` 角色）、判官认定的底线、限额、拦下先回给 Bot、确认卡与「批准并记住」，见 [`plan-m42.md`](../plan-m42.md) | B1 |
| **B3 专职 Bot** | 多个同事 | **已落地（2026-12-04，M44 + M45）**，见 [`plan-m44.md`](../plan-m44.md)、[`plan-m45.md`](../plan-m45.md) 与 `protocol.md`「M44：专职 Bot」「M45：每 Bot 一块屏幕」。M44：多个专职 Bot 各有主线、备忘与技能（`b<短 id>-*` 前缀，按会话白名单硬隔离）；`create_bot` / `archive_bot`（自动回合出确认卡，只能归档自己建的）；私有记忆 bank `oryn-bot-<短 id>`（`remember scope=self`，`recall_memory` 分组）；定时与 GitHub 触发规则归属 Bot（「交给助手」泛化为「交给某 Bot」，Bot 归档时定时暂停）；电脑绑定（共享 / 独立 orb / 不用）与不回退（`computer_unavailable`）；共享电脑跨 Bot 运行时互斥（租约，排队超时 `computer_busy`）；守门人按 Bot 计数并加账号总上限；设置 → Bots、侧栏 Bot 切换与按 Bot 的通知。M45：共享电脑上每个 Bot 一块屏（主 Bot 用原来的 `main`，专职 Bot 以短 id 命名；每屏一套 X 显示、session dbus、Chromium 与 Profile 目录、CDP 前门、工具执行器、录屏与人机控制），按需拉起、空闲 15 分钟 park（先写回 Profile、保留目录），Bot 归档时 park；浏览器 Profile 租约的持有者从 orb 改为屏（`0107_desktop_screens.sql`），主人可给 Bot 的屏借 Profile；跨 Bot 整机租约换成每屏一把、持有者为对话的屏幕锁（同一 Bot 的第二个对话排队，超时 `screen_busy`），旧 orbd 回到 M44 行为；远程桌面按屏切换。分屏不是隔离，每块活跃屏约 400 MiB | B1、B2 |
| **B4 群聊** | Bot 之间当面协作 | **已落地（2026-12-05，M46）**，见 [`plan-m46.md`](../plan-m46.md) 与 `protocol.md`「M46：群聊房间」：房间对象（`rooms` / `room_members` / `room_messages`，2–6 个 Bot，主人隐式在场）；成员在自己的主线里跑 `[Oryn room …]` 自动回合，只给没看过的行（≤24）；受众三态与独占别名（共享词不指向任何人，回复即点名，Bot 的行另认裸全名）；open 行由判官（`smol` → `default`）经强制工具 `pick_responders` 挑人；每次主人发言 3 波 / 10 帖 / 36 次派发，每回合每房间 ≤3 帖，欠一回合补派一次，连续失败 2 次放弃；卡片只在成员 1:1 作答，房间写只读卡片帖、作答后状态同步；房间通知按触发去抖，主人在看时不发；Bot 归档即离席。与 4.7 的差异：Bot 也能建房间、改成员（`create_room` / `set_room_members`），但不论回合来源一律出确认卡；调度游标全部持久化，重启后续派（参考实现只在内存里，重启丢失进行中的波次）；判官失败时按作者回退（主人的行唤醒全体，Bot 的行谁也不唤醒；原版 Host 没接判官，open 行唤醒全部）；投递、`read_room` 与近况防伪造（随机边界数据块、正文续行缩进，只有引擎生成的行以 `#seq` 开头）；卡片帖不含参数原文；另加 36 次派发上限 | B3 |
| **B5 体验** | 好用 | **已落地（2026-12-05，M47）**，见 [`plan-m47.md`](../plan-m47.md) 与 `protocol.md`「M47：体验」：常用语（账号级 ≤50 条）与习惯学习（只学主人亲手发的 ≤120 字短句，按 Bot / 项目分组，`count × (0.35 + 0.5^(Δt/21 天))` 计分，每组 200 条、90 天过期，展示与接受回报计数，被忽略 4 次且没接受过就淘汰，不进模型）；回退链（`modelRoles` 逗号改正为「选第一个可用的」，角色设置新增「失败时回退到」写 `retry.fallbackChains.<role>`，Core 的四条回退规则已核对满足）；演示学技能（系统技能 `learn-from-demonstration` 抽帧学习，`write_skill` 的 `source: "demonstration"` 一律出全文确认卡；入口为上传录像与演示模式，演示模式由控制面代主人接管 Bot 的屏并录制，交还、10 分钟或 park 时结束）；Bot 模板与导入导出（`oryn.bot` v1 纯 JSON，未知字段丢弃、10 种疑似密钥替换、密钥只留名字、例程一律暂停、台账按内容摘要幂等且删除不复活、归档后再导入新建下一代；4 个内置模板；给旧助手的导出提示词）。与 4.8 的差异见该节「落地」 | 随时 |
| **现场**（本报告之外，来自 [`research-OrcaBots.md`](research-OrcaBots.md) 第 6 节 C1、C2） | 看清 Bot 在等你什么、派出去的活在哪、接下来会发生什么 | **已落地（2026-12-05，M48）**，见 [`plan-m48.md`](../plan-m48.md) 与 [`protocol.md`](../protocol.md#m48现场)「M48：现场」：线程记派出它的 Bot（`threads.origin_bot_id`，含回填）；只读聚合跨 Bot 的「等你的」（确认卡、守门人卡与排队、ask、电脑屏上的请求、派出的线程）与「接下来」（定时、GitHub 触发、研究话题），WS `attention.changed` 节流 1 秒；收件箱「Bot 等你的」与「接下来」、侧栏「它派出的」、Bot 详情「能碰到什么」（代码强制 / 只写在提示词里两栏，不含凭据值）、主线活动行。卡片的状态与作答仍归卡片自己 | B3 |
| **事项、主动与记忆、上手**（本报告之外，来自 [`research-OrcaBots.md`](research-OrcaBots.md) 第 6 节 C3、C4、C5） | Bot 记得自己欠什么、主动指出它那摊事里该看的、记忆改动看得见撤得回、新 Bot 第一轮就上手 | **已落地（2026-12-05，M49）**，见 [`plan-m49.md`](../plan-m49.md) 与 [`protocol.md`](../protocol.md#m49事项主动与记忆上手)「M49：事项、主动与记忆、上手」：事项（`work_items`，全库编号、`doneMeans`、链接与事件流、版本 CAS，只存 5 种声明状态、其余现算，关闭守卫，Bot 工具 `item_*` 与 `create_thread.item`，主人改动以 `[Oryn item · automatic]` 通知并重投，右栏事项组与 `/items/:n`）；巡视（按规则不调模型，专职 Bot 默认开，建议进「接下来」，「开始」不算主人原话）；主人记忆整理清单与撤销、主题版本与固定（任何遗忘后清空版本正文）、私有日志列表与删除、备忘最近 10 版可恢复；新 Bot 首轮规则段、`oryn.bot` 的 `onboarding`（不可信数据，触发只作建议）、14 个分类模板 | B3、现场 |

B0 的四项都是现有机制上的加固，收益不依赖后面是否做多 Bot，建议最先做。

---

## 7. 需要主人拍板的决策

| # | 问题 | 选项 | 推荐与理由 |
|---|---|---|---|
| E1 | 是否推翻 SuperAgent D4「先单主体」 | **已定（2026-12-04）：B**，做多 Bot，按 B1 → B3 分步；B1 只改对象模型、不改主人看到的数量，可以单独回退 | — |
| E2 | Bot 的输出语义 | **已定（2026-12-04）**：所有 Bot 主线都用「说话是工具调用」；主人手动开的助手对话保持现在的文本与工具卡显示 | — |
| E3 | 专职 Bot 的电脑 | A. 全部共享助手的电脑；B. 每 Bot 一台 orb；C. 默认共享、可绑定独立 orb 或无 | **C**。共享省资源，需要隔离或独立登录态时再绑。共享时每个 Bot 一块独立屏幕（已定，4.1；M44 落地了绑定与整台电脑的租约互斥，独立屏幕已在 M45 落地） |
| E4 | 专职 Bot 的私有记忆 | **已定（2026-12-04）：B**，每 Bot 一个 Hindsight bank + 常驻小 profile；主人记忆 `oryn-owner` 照旧共享给所有 Bot | — |
| E5 | 守门人范围 | **已定（2026-12-04）：A**，第一步只覆盖 Bot 对外部世界的动作（MCP 写操作、对外发消息、登录态浏览器的提交类动作），不管工作线程 orb 内动作 | — |

---

## 附：关键证据索引

| 主题 | 位置 |
|---|---|
| 显式发送、四步回合、拆条 | `GB/prompt-tools-system-prompt.mjs:21,373-414,466` |
| 群聊提示词 | `GB/prompt-tools-system-prompt.mjs:1163-1172`；常量 `HM:704131-704145≈` |
| 提示词装配与冻结 | `GB/prompt-tools-system-prompt-assembly.mjs:303-620,1100-1182`；`GB/prompt-tools-sand-agent-profile-prompt.mjs:33-100` |
| 回合工具集 | `GB/prompt-tools-turn-toolset.mjs:168` |
| 车道与看门狗 | `GB/run-scheduler.mjs:6-300`；`GB/host-execution-run-lifecycle.mjs:8-9` |
| 后台完成唤醒 | `GB/engine-background-task-completion-action-handler.mjs:232-835` |
| 送达兜底 / 收尾提醒 / 承诺核查 | `RB/runtime/local-harness-bridge.mjs:591-700,1532-1565`；`RB/runtime/turn-continuity.mjs`；`RB/runtime/follow-up-promise.mjs` |
| 工具意图日志 / 消息顺序 | `RB/runtime/reliability/tool-journal.mjs`；`RB/runtime/reliability/tool-order.mjs` |
| 待唤醒台账 | `RB/runtime/background-recovery.mjs` |
| 本地群聊 | `RB/runtime/local-group-turns.mjs`；`RB/runtime/local-group-tools.mjs` |
| 审查契约与规则 | `RB/runtime/auto-review-contract.mjs`；`RB/runtime/host-auto-review.mjs`；`RB/runtime/auto-approve-rules.mjs` |
| computer 审查与状态复核 | `GB/computer-sand-computer-auto-review.mjs` |
| Box 注册表与不回退 | `RB/runtime/box-registry.mjs:774-915`；`RB/runtime/box-router.mjs:549-585` |
| 模型路由与回退 | `RB/runtime/model-routing.mjs`；`RB/runtime/model-session.mjs`；`RB/runtime/model-common.mjs` |
| 聊天换模型的双门 | `RB/runtime/model-change.mjs`；`RB/docs/model-switch-from-chat.md` |
| 输入建议 | `RB/server/suggestions.mjs`；`suggestion-habits.mjs`；`suggestion-voice.mjs` |
| 分享与迁移 | `RB/server/sharing-package.mjs`；`RB/server/migrate-schema.mjs`；`RB/runtime/migrate-import.mjs` |
