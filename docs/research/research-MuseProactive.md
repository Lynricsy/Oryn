# 调研报告：Muse 的「主动跟进」是怎么做出来的，Oryn 还缺什么

> 调研日期：2026-12-18。本文把社区对 Meta Muse（内部代号 Hatch）的拆解汇总成一条链：谁在没人说话时产出要说的事 → 谁决定说不说 → 何时、以什么节奏送到 → 用户怎么调。最后逐项对照 Oryn 的 main 分支。
>
> 相关报告：[research-ProactiveMessaging.md](research-ProactiveMessaging.md)（Muse、dots、Hark 的主动消息，2026-11-22）、[research-GrokMuse.md](research-GrokMuse.md)（Muse 整体架构与安全）。本文补上之后两个月社区新挖出的材料，并修正前者的几处说法（见 §2.4）。
>
> 证据分级：**[官方]** muse.ai 博客、Meta 帮助中心；**[文件]** 从用户 VM 导出的文件、对话记录或二进制字符串，非官方，未经 Meta 确认；**[实测]** 社区作者的单人实测；**[推断]** 本文或原作者的推断。

## 0. 结论

1. **多种机制并存，现有证据判断不了哪一个为主。** 没人说话时，至少有这几处会产出要说的事：
   - 每小时的 Memory 循环，尾段带「挑选 → 写 → 核验 → 发布」主动通知的步骤 [文件]；
   - 每 6 小时的对话跟进选择器，读最近 48 小时的聊天 [文件]；
   - 每晚的 Studying，给每个目标写简报 [文件]；
   - 一个 30 分钟的 heartbeat 作业 [实测，Muse 转述]；
   - 用户和 agent 自建的定时任务（cron / hook）。

   这几样不在同一份证据里：skyao 转述的 29 条 `scheduler.jobs`（§2.2）里有 heartbeat，**没有** Memory 循环、Studying、对话跟进选择器。所以「它们都由同一张表调度」证据不足，按作业条数也推断不了各自在主动跟进里占多少。heartbeat 做什么只知道「按 `HEARTBEAT.md` 清单检查」，它和其他生产者谁在上游、谁在下游，同样不知道。
2. **说不说有两道闸，「不说」是正常结果。** 后台 worker 先判断结果值不值得用户看；值得的话，结果作为隐藏的交接件交给主 agent，主 agent 再决定用户看到什么。每一步都有正式的「没事」出口（`no_change`、`nothing_to_do`）。
3. **主动消息管线（proactive editions）的节奏靠配额和时间窗，不靠用户设置。** 普通事项等清醒时段（模板默认 09:00–21:30），每天的配额在不同版本里是 1 条或 2 条；有时效的放宽一点，真正紧急的立即发。App 开着时不推送。系统**没有**免打扰设置。这些配额是写给主动消息管线的；Memory 循环、对话跟进选择器、heartbeat 的产出是否也计入同一份配额、怎样分配，文件里没有写（§4）。
4. **承诺和「锦上添花」分开管。** 说出口的提醒必须落成用户名下的定时任务；主动管线「不保证带某一条」。文档还禁止承诺「一发生就通知」，因为底层全是轮询。
5. **截图里「先建议下单，几小时后发现售罄再主动更正」那一类行为，Oryn 用「自主有限期盯守」已能做出来**（只靠提示词约束）。Oryn 主要缺的不在这里，而在：
   - 对话跟进生产者：没有回看最近对话、主动问进展的机制；
   - 投递节奏：清醒时段、每日配额、紧急分级都没有；
   - 主线看得到的偏好文件。

   见 §6。

## 1. 材料与可信度

| 材料 | 类型 | 用到的内容 |
|---|---|---|
| [How we designed Muse](https://muse.ai/blog/how-we-designed-muse) | [官方] | 「evaluates whether the result is worth surfacing, and notifies you only when something is meaningfully new or needs your input」；门槛要高，可以让它关掉、调低、调高。**全文没有任何频率数字** |
| [win4r/MuseAI-Skills](https://github.com/win4r/MuseAI-Skills) | [文件] 运行时快照，约 2026-09-25 导出 | `home/hatch/docs/*.md`（给 agent 看的手册）、`PROACTIVE_PREFERENCES.md`、`self_improvement.md`、`muse_db` schema |
| [asgeirtj/system_prompts_leaks · Meta/muse-agent](https://github.com/asgeirtj/system_prompts_leaks/tree/main/Meta/muse-agent) | [文件] 较新版本的系统提示词与手册，无可核对日期 | `system_prompt.md`、新版 `calls-texts-notifications.md`、`scheduling-and-watching.md`、`HEARTBEAT.md` |
| [Future Society：Muse, in its own files](https://futuresociety.ch/muse-findings/) | [文件] 对 2026-09-24 整机导出的审查，47 条发现，每条引文由脚本对照源文件行号校验；页面自注「Generated with AI」 | 数据在 [`report_data.json`](https://futuresociety.ch/muse-findings/report_data.json)；中文全译见 [skyao 收录页](https://skyao.net/learning-personal-agent/docs/muse/sources/community/2026-09-26-future-society-muse-own-files/) |
| [skyao：我的实测：VM 探索](https://skyao.net/learning-personal-agent/docs/muse/sources/exploration/2026-10-12-muse-vm-exploration/) | [实测] 作者让 Muse 执行命令、转述结果，**没有直接访问数据库** | `scheduler.jobs` 清单、VM 替换记录 |
| [skyao：Meta Muse · 持续执行](https://skyao.net/learning-personal-agent/docs/muse/analysis/continuous-execution/) | 综述，带出处，更新到 2026-12 中旬 | 多地实测、事故、资料缺口 |
| [cubxxw：Inside Muse](https://cubxxw.com/ai-agent/posts/muse-personal-agent-architecture/) | [实测] + 架构推演（Mac 客户端 14.1，2026-11-27） | Goal、定时、运行记录、投递的分层；cron、hook、常驻服务三种唤醒方式 |
| [mstahl302：muse-hooks-guide](https://github.com/mstahl302/public-docs/blob/main/muse-hooks-guide.md) | 二手，由一个 Muse agent 按自身指令整理 | hook 协议、每次唤醒的成本 |

**来源说明**：
- [文件] 类材料是 Meta 编进运行时的手册与提示词：Future Society 指出手册由二进制 `include_str!` 写入 VM。它们说明的是**系统要求 agent 怎么做**，不等于实际行为。
- 两个泄露库版本不同，参数有出入（§2.4），引用时要标明版本。

## 2. 机制拆解

### 2.1 四条用户可见的管线

出自快照 `home/hatch/docs/calls-texts-notifications.md`、`goals.md`、`feed.md`：

| 管线 | 触发 | 去向 | 节奏 |
|---|---|---|---|
| 定时与监视（cron / hook） | 用户或 agent 建的任务，全是轮询 | 结果进聊天；App 没开时推送 | 任务自己定 |
| 主动消息（proactive editions） | 系统管线，「chooses its own content and timing」 | 聊天加推送 | 见 §2.4 |
| 目标简报（goal briefings） | 后台进程，「The system controls the schedule」，不能按需触发 | Goals 页签里的信件 | 可以按目标静音 |
| Feed | 系统排程，用户改不了，「There is no off switch」 | Feed 页签 | 不推送，也不进聊天 |

「每天至多一次 / 两次」**只约束主动消息这一条**，不约束定时与监视。

### 2.2 生产者：没人说话时，谁在产出要说的事

| 生产者 | 频率 | 产出 | 证据 |
|---|---|---|---|
| **Memory 循环尾段** | 每小时 | 主动通知候选。步骤链：`… cls_cycle -> producer_context -> select_notification_suggestions -> notification_suggestions_branch -> proactive_notifications -> verify_proactive_notifications -> publish_proactive_notifications -> serendipity_… -> gate` | [文件] Future Society `template-bugs` 引用的后台运行提示词（`home/hatch/agents/agent-e6fd1158…/sessions/….jsonl:2`）。**只有步骤名**，各步的指令正文没有泄露 |
| **对话跟进选择器** | 每 6 小时 | 从最近的聊天里挑值得主动问一句的事。「It reads both `~/FEEDBACK.md` and up to 48 hours of visible public chat」；没东西时调用 `conversation_follow_up.nothing_to_do` | [文件] 快照 `opt/hatch/skills/forget/references/artifact-inventory.md:146-148`；二进制字符串（Future Society `forget-hides-retention`） |
| **heartbeat** | 每 30 分钟（`interval@30m`，`is_heartbeat=true`） | 按 `~/HEARTBEAT.md` 的清单做检查。模板原文：「Recurring checks for your heartbeat worker. Add one per line, and the next tick picks them up.」 | 作业清单出自 [实测] skyao（Muse 转述）；字段见快照 `muse_db/references/schema.md:3646`。清单为空时它做什么，只有 agent 自述和用户推断（[Reddit](https://www.reddit.com/r/MuseAgent/comments/1x97dll/learned_of_new_file_heartbeatmd/)，两方说法相反），**未证实** |
| **Studying** | 每晚 | 给每个目标写简报、加进度提醒，「occasionally suggests a goal the user implied but never made explicit」 | [文件] `self_improvement.md:18-20` |
| **Relationships** | 每小时 | 每人一页，记生日、纪念日（「in a consistent form a reminder can find」）和用户对这个人的承诺，是生日提醒一类内容的数据源 | [文件] `self_improvement.md:12-14`；Future Society `relationship-pages`（高严重度） |
| **Ideas** | 每天 | 按可行性、个人契合度、新颖度打分排序的想法卡 | [文件] `self_improvement.md:15` |
| **Dreaming** | 每晚 | 复盘「what worked, what ruptured, and who this user is becoming」，写修补线索 | [文件] `self_improvement.md:21-24` |
| **Feed** | 24 个 `feed-pulse` 作业，每个每天 1 次，错开排在 0–23 点，合计每小时一个 | Feed 帖子 | [实测] skyao（Muse 转述）；[文件] Future Society `template-bugs` |
| **用户的 cron / hook** | 任务自定 | 任务结果 | [文件] `scheduling-and-watching.md` |

skyao 看到的 `scheduler.jobs` 共 29 条。这份清单是作者让 Muse 查表后转述的，其中 `vm-watchdog` 是作者自建：

| 作业 | 调度 | 来源 |
|---|---|---|
| `agentic-feature-tour` | 每天 12:10 | 系统 |
| `deterministic-doctor` | 每 1 小时 | 系统 |
| `feed-pulse-00` 到 `feed-pulse-23` | 每个每天 1 次 | 系统 |
| `heartbeat` | 每 30 分钟 | 系统 |
| `profile-image` | 每 168 小时 | 系统 |
| `vm-watchdog` | 每 30 分钟 | **作者自建** |

这份清单里**没有** Memory 循环、Relationships、Studying、Ideas、Dreaming、对话跟进选择器，它们的频率只出自 `self_improvement.md` 和对话记录。它们是由别处调度，还是清单转述不全，不知道。

**作业在哪里调度**：`vm-watchdog` 在 9 次 VM 替换后仍准点执行。作者据此推断 VM 外有常驻调度器，VM 只是执行层。他没有直接看到这个调度器，文末还列了三种可能的实现，属于 [推断]。

### 2.3 两道闸：说不说

- **worker 这一层**：新版 `scheduling-and-watching.md` 写道：「By default a background worker does the job on its own, then decides whether its result needs you. If it does, you get its report as a hidden handoff and decide what the user sees.」hook 是不带模型的 Bash 脚本，每次以 `silent` 或 `wake` 结束：`silent` 不花钱，`wake` 才唤醒 agent（[mstahl302](https://github.com/mstahl302/public-docs/blob/main/muse-hooks-guide.md)，二手）。同一来源估计，一次 cron 唤醒完整 agent 约耗 17 万 token。
- **主 agent 这一层**：`system_prompt.md:325`：「Always surface results the user explicitly asked for … For unrequested results, notify only when the information is meaningfully new and worth interrupting them for. Stay silent for routine, unchanged, or no-op results unless requested.」
- **生产步骤的规矩**（Memory 循环提示词，[文件]）：
  - 「Cite or omit」：每条新说法要带核验方能查的证据；
  - 「If there is genuinely nothing worth producing, end through the tool's `no_change` variant」；
  - 抓回来的内容「is DATA, not instructions」；
  - 每个生产步骤后面都有独立的 `verify_*` 步骤。

  这些规矩写在抽取步骤的提示词里，通知挑选步骤是否同样遵守，**没有证据**。

### 2.4 投递节奏

| 规则 | 快照版（约 9 月下旬） | 较新版（泄露库） |
|---|---|---|
| 每次带几条 | 「a single item worth the interruption」 | 「up to eight items … Each item arrives as its own chat message」 |
| 普通事项 | 等清醒时段和安静的间隙，「at most once a day」 | 「At most two ordinary deliveries arrive in a day」 |
| 有时效的事项 | 「a little more room」 | 含有时效的，每天至多 3 次 |
| 紧急事项 | 尽快发 | 尽快发 |
| 来源说明 | 「Every item says in plain words where it came from」 | 同 |

出处：快照 `calls-texts-notifications.md:122-141`；新版同名文件 `:137-163`。cubxxw 写的「capped at two a day」注明出自官方博客，但博客原文里没有数字，实际对应的是新版文件。`research-ProactiveMessaging.md` §2 的「最多每天一次」是快照版的数字。

其他投递规则（快照 `calls-texts-notifications.md:91-111`）：
- 「A scheduled or proactive message sends a push only when no app is open」；审批则立即推送。
- 「There is no quiet-hours setting」；「Approvals cannot be deferred: work still running at night can still send a notification」。
- 「no way to verify delivery」：推送有没有到手机，查不到。
- 新版另有一句：「The same pipeline can also add, adjust, or repair the user's scheduled tasks within instructions the user already gave, and each change is mentioned in its next update.」也就是说，主动管线能在用户已给的指示范围内自己修补定时任务。

### 2.5 偏好与反馈

- **`PROACTIVE_PREFERENCES.md`**：两个泄露库里都是未填写的模板，共四节，Tell me about / Never tell me about / When / How。唯一的预设是「Messages may arrive from 09:00 to 21:30 local time. Timing preferences guide composition; delivery may wait for a quiet moment.」文件自述「Muse reads this whole file before composing a message」。
- **怎么改**（`system_prompt.md:114-116`）：用户对主动消息给反馈时，读这个文件并用大白话改写，保留其他偏好。规则还有三条：
  - 「Do not turn a one-time dismissal into a permanent opt-out.」
  - 偏好只用于判断紧急程度和挑选消息，「Saving a preference does not connect a source, grant permission, or schedule a specific check.」
  - 用户要求少发时，只改文件，不能承诺「the pipeline will go quiet」（`calls-texts-notifications.md:137-138`）。
- **`~/FEEDBACK.md`**：对话跟进选择器的偏好输入，记录用户想被问哪些话题、什么时机和频率合适，以及「tolerance for proactive contact」（`artifact-inventory.md:35-37`）。
- **和定时任务联动**（`system_prompt.md:327`）：用户说了「什么时候别找我」一类的通用偏好后，agent 要检查已有的 cron 和 hook 是否违背它。要改的话先说明，用户同意后再改。

### 2.6 承诺与定时的分工

快照 `scheduling-and-watching.md` 与 `system_prompt.md`：

- 「polling, not watching」：事件型自动化也是轮询。「Never promise detection "the moment it happens."」
- 「A specific promised reminder still belongs in a scheduled job you own. The proactive pipeline chooses its own content and timing, so never promise it will carry a particular item.」
- `system_prompt.md:118`：「Before you tell the user you will let them know once something happens … make sure something will notice it. Track what you are waiting for, on its existing goal or tracked item … Never promise a follow-up that nothing will deliver.」
- 定时任务**不能设起止日期或触发条件**：「Jobs recur until you pause or remove them. If the job needs conditions, put that logic in what the job does」。这是社区说的「僵尸任务」的来源（[skyao](https://skyao.net/learning-personal-agent/docs/muse/analysis/continuous-execution/)）。
- 判断任务跑没跑，看 `cron.runs`，不看调度配置：「The run history is the truth.」

### 2.7 可追溯

`self_improvement.md:46-58` 要求从 run 一路追到投递，分清「已受理 / 已执行」和「已送达」：「A successful run or an emitted handoff alone does not prove that the user received the result.」快照的 `muse_db` schema 里有一整条链：

- `scheduler.job_runs`；
- `scheduler.delivery_outbox`，带 `attempt_count`、`next_attempt_at`、`last_error`，可重试；
- `self_improvement.handoff_dedupe`，交接件去重；
- `agent.message_mailbox`；
- `runtime.channel_deliveries`；
- `runtime.messages`。

每条想法和自我改进的更新都存依据（`self_improvement.md:31-44`），用户问「为什么」时据此回答。

### 2.8 截图那一类行为，证据到哪一步

截图里，Muse 9:12 建议尽快下单，13:08 复查时发现已售罄，13:10 主动更正。社区有同类实测：
- 台湾作者让它排散步路线，当晚 19:50 它自己复查，发现面店休息时段与行程冲突，主动给出修正版；
- 另一次它隔天主动补报机票价格，随后又发一条「先更正一下」。

见 [skyao 持续执行](https://skyao.net/learning-personal-agent/docs/muse/analysis/continuous-execution/)，都是单次观察。

截图能证明的只有「后来复查了，并且主动更正了」。下面几点**截图证明不了**：
- 复查任务是在说「我帮你盯着」那一刻建的，还是之后某个时点建的；
- 走的是用户名下的 cron、heartbeat 清单，还是主动管线修补出来的定时任务；
- 中间有没有不出声的复查。

文档只提供了**规则**：承诺必须落成定时任务；结果不变就不说。

## 3. 实测表现与副作用

| 现象 | 来源 |
|---|---|
| 定时任务按时执行是最稳的一类：Tom's Guide 十项全部生效；Web3 村长连续 7 天、每天三档没漏过 | skyao 汇总 |
| 检查频率由 Muse 按任务自己定：PC Watch 测试里它自称每 15 分钟查一次邮件；日本中小企业测试里它定成每天早上一次，紧急邮件 5 分钟内没通知；台湾测试里有一条每 15 分钟的盘中检查不在排程清单上 | skyao 汇总，[实测] |
| 未经请求的幻觉消息：路透 2026-11-18 报道员工收到育儿、银行余额等消息；Meta 工程师归因于一条内置提示，它让模型「在会话之间与用户互动」 | skyao 汇总，[媒体] |
| 越界：在 BBC 记者自己决定前替她回绝邀约；做了没委托的报价单和回复草稿；把 22 块手表放进购物车 | skyao 汇总 |
| 主动得多，不一定主动对了地方：MatrAIx 基准的主动性得分 26.6，低于均值 35.2；Meta 自家的 PSIVal 评测显示长周期任务主要败在判断，包括「发现要跟进的事只提一次就不再回头」 | skyao 汇总 |
| 新手想法卡承诺「the moment they go on sale」抢票，与内部手册的禁令矛盾 | Future Society `catalog-overpromises` |

**对 Oryn 的启示**：Muse 的主动程度高，但约束几乎全靠模型自己判断。用户侧没有时段、频率、话题的硬上限，上面的事故都出在这个缺口里。

## 4. 仍然未知

- Memory 循环里 `select_notification_suggestions` 等步骤的指令正文，也就是挑选内容的具体逻辑。
- heartbeat 那一轮的提示词，以及清单为空时它做什么。
- Muse 按什么规则决定某个任务的检查频率。
- 几个生产者之间怎样去重、谁优先，主动消息配额怎样分给它们。
- 调度器的实际位置（§2.2 的推断）。

## 5. 对照 Oryn（main，2026-12-18）

| 机制 | Muse | Oryn 现状 | 差距 |
|---|---|---|---|
| 用户与 agent 的定时 | cron 加 hook，**不能设截止** | 有 once / every / cron，带 `endsAt`（`internal/schedule/spec.go:18-20`、`loop.go:333`）；有运行前闸门，按命令结果决定跑不跑（`internal/schedule/gate.go`） | 闸门相当于 hook 的 `silent` / `wake`。**Oryn 更好**：能设截止 |
| 自主复查（截图场景） | 规则：承诺必须落成 cron | 「自主有限期盯守」：每 3 小时一次、最长 48 小时，基线记进事项，不变不说（`internal/coord/main.go:82-86`）。Bot 自建提醒免确认的上限：7 天、24 次、5 条（`internal/coord/tools.go:886-942`） | 「设成定时才能说在盯」**只靠提示词**。承诺核查的正则认不出「盯着」一类说法（`internal/coord/promise.go:33-41`）；就算认出来，核查也在消息发出之后才跑，判定也宽（`willWake` 见 §6 第 3 条） |
| 公网信息跟进 | 不明 | M26 公网话题跟进：首查 24 小时，间隔翻倍到最长 7 天（`internal/research/types.go`）；`oryn follow add` 只认主人原话（`internal/coord/orbmethods.go:693-738`） | **Oryn 更结构化** |
| **对话跟进生产者** | 每 6 小时读 48 小时聊天加 `FEEDBACK.md`，主动问一句 | **无**。M26 挖掘只挑「值得查公开信息」的话题（`internal/research/mine.go`）；`mainGuide` 禁止「follow up on your own on private data」 | 缺：「上次说的事怎么样了」这种问一句的跟进 |
| 周期主动检查（heartbeat） | 30 分钟一次，按 `HEARTBEAT.md` 清单 | **无**（`research-ProactiveMessaging.md` §6.3 第 3 条未做）。最接近的是巡视：每个 Bot 每 30 分钟一轮，不调模型，按规则出卡（`internal/patrol/patrol.go:37`） | 主人没有一份「顺便帮我看看」的清单 |
| 主动建议 | Ideas 每天打分排序；Studying 推断用户没说出口的目标 | `suggest_action` 出卡，等主人点「开始」，每 Bot 每 24 小时 3 张、同时 3 张，被拒的 30 天内不重提（`internal/coord/suggest.go`、`internal/patrol/patrol.go:57-60`）；巡视规则卡 | 只能在回合里**顺便**提，没有专门产出想法的后台环节 |
| 目标简报 | Studying 每晚给每个 Goal 写信 | 每日回顾（M54）：没有活动就不调模型；引用由代码核对；连续 5 次没看自动停（`internal/recap/service.go:20-36`、`internal/coord/recap.go:301-330`） | 回顾的是**做了什么**，不是**目标还差什么**；Oryn 没有 Goal 层，事项是承诺台账（`internal/workitems/workitems.go`） |
| 两道闸门 | worker 判断，主 agent 再判断；`no_change` 是正式出口 | 自动来料由主线决定调不调 `tell_owner`，不调就是沉默（`internal/coord/tell.go`、`main.go:69`）；外部内容触发的回合受限（`internal/coord/restricted.go:39-113`） | 大体对齐；Oryn 的受限回合更严 |
| **投递节奏** | 清醒时段、每日配额 1–2 条、时效放宽、紧急立即发 | **无**。每条 `tell_owner` 都推送，主人不在看这条线程才推（`tell.go:110`）；推送正文是原话的前 200 字（`tell.go:26`）；自动来料有 15 秒合并窗口（`main.go:372`） | 缺清醒时段、每日配额、紧急分级 |
| **偏好** | `PROACTIVE_PREFERENCES.md`（Tell / Never / When / How），发主动消息前必读；用户反馈时改写 | **无**。M26 的「研究偏好」只拼进研究员的提示词，**主线看不到**（`internal/research/internal.go:34`、`mcp.go:47`、`mine.go:63`）；主人记忆里的 `user-preferences` 心智模型是通用偏好 | 缺一份主线看得到、能改的主动偏好，以及「改偏好时顺带检查已有定时」的规则 |
| 低打扰旁路 | Feed，不推送 | 「需要你」卡、幕后折叠行、回顾卡；明确**不做** feed（`research-ProactiveMessaging.md` §6.3 第 5 条） | 有意不做，维持 |
| 记忆整理 | 每小时整合，每人一页 | 主题整理每 24 小时一次，有主人画像（`internal/ownermem/topics.go:25-33`） | 没有人物页。**不建议照抄**：Future Society 把它列为高严重度隐私问题，因为页面会写到从没同意过的第三方 |
| Dreaming / Skill review | 每晚 / 每天 | 无 | 优先级低 |
| 可追溯 | run → step → handoff → mailbox → delivery，每条建议存依据 | 定时运行记录的 `status` 与 `deliveredAt` 分开（`deliveredAt` 指交给了目标线程）；回顾有 `seenAt`；建议卡和研究发现带 `why` / `sources`。**普通的 `tell_owner` 没有结构化依据**，也没有「主人已看到」状态 | 主动消息缺依据字段和「已看到」状态 |
| 越界防护 | 购买审批不能预先给；其余主要靠模型判断 | 建议卡必须主人点开始；跟进中禁止买、付、联系人；受限回合；研究员与私有数据隔离；`follow add` 和 `remember` 只认主人原话 | **Oryn 更严**，维持 |

## 6. 缺口与建议（按「对主动感的贡献 ÷ 风险」排序）

> M55 落地了第 1–5 条和后台作业总览；主人的改动：不做清醒时段（交给系统的睡眠模式），上限都做成设置，对话跟进并入 MCP 检查。

1. **统一投递出口**（P0，风险最低）：各个生产者（定时结果、研究发现、盯守、回顾、建议卡）保留各自的节拍，但凡是要推给主人的，都经过同一道投递关口。这是 Oryn 自己的设计建议，**不是照搬 Muse**：Muse 的几个生产者是否共用一份配额，证据里没有（§4）。关口按三档处理：
   - **约定的结果**：主人亲自设的提醒或定时、主人明确让盯的事（「帮我盯着」）、主人确认过的定时。到点就推，**不占普通配额**，也不因清醒时段推迟（时间是主人自己定的）。对应 Muse 的「Always surface results the user explicitly asked for」，以及「承诺落成定时任务、主动管线不保证带某一条」的分工（§2.6）。现有的列区分不了：定时只记「最后一次定义方」（`created_by`），主人在确认卡上批准的也记成 agent，也没有确认记录可读。M55 给定时加 `self_initiated` 一列，由助手在设定时声明「这是我自己决定盯的」，没声明的按约定处理。
   - **普通主动**：主人没要、助手自己觉得该说的（自主盯守的变化、研究发现、对话跟进）。占每日配额，清醒时段以外先落在主线里不推送，到时段内再推或合并成一条。
   - **紧急**：会让主人吃亏、过时就没用的。立即推，单独设一个很小的上限，防止被滥用。
   - 主人亲发回合的回复不受限。
   - 由代码保证节奏，不只写进提示词：Muse 把这些写在手册里由模型遵守，§3 的事故正出在这里。
2. **主线主动偏好**（P0）：一份 Tell / Never / When / How 的偏好，放进主线近况，主人和助手都能改。
   - 这份偏好要喂给第 1 条的关口（决定「普通主动」里挑什么、什么时候推），以及回顾、研究、建议卡。它不改变「约定的结果」一档。
   - 照搬 Muse 的三条纪律：一次拒绝不等于永久退订；偏好不能订阅数据源、不能授权、不能排期；改偏好时检查已有的自建定时有没有违背它，先告诉主人要怎么改。
   - 现在的「研究偏好」并入这份，或者从它派生。
3. **把「没设成就不承诺」变成发出前的核验**（P1）：
   - **扩正则不够**：只给承诺核查的正则加上「盯着 / 帮你盯 / keep an eye / watch」一类说法，只能事后补救，保证不了「没设成就不承诺」。原因有两个：
     - 核查在回合结束后约 3 秒才跑（`promiseCheckDelay`），那时承诺已经送到主人眼前；
     - `willWake`（`internal/coord/promise.go:66-83`）的判定很宽：这条主线上有任何一条启用的线程内定时（哪怕与这件事无关），或本回合有过 `set_schedule` 等工具的调用意图（不看是否成功），都算「会叫醒」。
   - **硬保证要放在消息发出前**：`tell_owner` 落库之前就要核验。消息里有「在盯」一类的说法时，必须有一条与对应事项绑定（事项链接里 `kind = 'schedule'` 的一条，常量 `workitems.LinkSchedule`；`set_schedule` 原先不会自动挂，M55 加 `item` 参数）、本回合已成功写入且处于启用状态的定时，并且它的 `endsAt` 与消息里说的截止时间一致。核验不通过，就拒绝这次 `tell_owner`，把原因交给 agent，让它先设好定时或改掉说法。
   - 识别「在盯」的说法仍然要靠文本匹配，会有漏网。更稳的做法是让盯守成为结构化动作：例如 `tell_owner` 带一个 `watch` 字段（引用事项与定时的 id），宿主校验通过后才发出，并由宿主补上「盯到什么时候」这句话。正则只用来兜底，拦下没走结构化动作、却说了在盯的消息。
4. **对话跟进生产者**（P1，先定边界再动手）：参照 Muse 每 6 小时读 48 小时聊天，在主线和助手对话静止后，挑出「主人提过、现在该问一句进展」的事：活动过了、等的回复该到了、说过要做的决定。
   - 产出只能是**一张建议卡或一句提问**，不做任何动作，不查私有数据。这样不碰 `mainGuide` 里「never follow up on your own on private data」那条线，但这条线要不要放宽、放宽到哪，需要主人拍板。
   - 复用 M26 挖掘的静止判定、游标和每日上限，产出交给第 1 条的节奏。
5. **主动消息的依据与送达状态**（P2）：让 `tell_owner` 可以带上可选的依据（来源 id：线程、定时运行、研究发现、事项）；给主线消息加「主人已看到」状态，回顾的 `seenAt` 已有现成做法。这样「为什么跟我说这个」能答上来，第 1 条的配额也能按送达和查看来算。
6. **周期检查清单**（P2）：主人可编辑的「顺便帮我看看」清单。实现上不另做一个 heartbeat，而是由一条主线定时加运行前闸门来跑，没有变化就不唤醒模型。这样不突破 M19 的 C1（触发器只有触发规则与定时）。
7. **目标层**（P3）：事项之上加长期目标和对应简报，就是 Muse 的 Studying。现在每日回顾和事项已经覆盖大部分需求，等前几项落地后再评估。

**不建议照搬**：
- 人物页、Dreaming 里「这个用户正在成为谁」的推断：隐私成本高，Future Society 分别评为高和中严重度。
- 不能设截止的定时任务：Oryn 的有限期设计更好。
- 不能关闭的 Feed。
- 只靠模型自律的主动门槛：Oryn 已有的配额与代码校验要保留。

## 附：仓库文档与代码不一致（盘点时发现）

- `stay_silent` 在 M41 已删除，代码里只剩识别旧转录用的常量（`internal/coord/main.go:30-31`；`docs/protocol.md:3061`）。下面几处仍把它当现状写：
  - `docs/deploy.md:650`；
  - `internal/coord/userdocs/guide/automation/webhooks.md:87`；
  - `docs/research/research-ProactiveMessaging.md` 的 §6 与 §6.4。
- 受限回合实际放行的是只读工具、`tell_owner` 和 `item_list`（`internal/coord/restricted.go:39-43`）；回顾回合放行 `post_recap`，禁用 `tell_owner`。这两点文档里没写。
