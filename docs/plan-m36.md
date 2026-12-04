# M36 — 助手可靠性（B0）：投递不丢、中断可知、承诺兑现、卡死自愈：实施计划

> 状态：已实施（2026-12-04，S1–S8 各自提交）。来源：[`docs/research/research-GrokBotFamily.md`](research/research-GrokBotFamily.md) 第 4.2、4.3 节与第 6 节的 B0；E1–E5 已定（2026-12-04）。
> 实施与本文的出入（协议以 [`protocol.md`](protocol.md)「M36：助手可靠性」为准）：迁移名为 `0090_assistant_reliability.sql`，意图表的键列为 `call_key`（即 `toolCallId`）并多一列可回放的 `result`；`coord_actions` 不加 `intent_id`；定时运行不新增 `requeued` 状态，重投时保持 `pending`、沿用原运行 id；看门狗的操作记录用现有的 `abort_thread`（摘要以 `watchdog:` 开头），不新增动作值；`internal/coord/userdocs` 由文档站仓库生成，本仓库不手改，留待文档站同步。
> 调研底稿：`agent://AwaitDelivery`（投递）、`agent://HostToolReplay`（宿主工具与重放）、`agent://TurnLanes`（回合、排队、看门狗）。Core 行为核对自 `Lynricsy/oryn-core@oryn-v19.2.0-5`（`core/source.json` 锁定的提交）。
> 行号只作提示，动手前按符号重读。本文自包含；工作区由多个会话共用，提交时只带本步骤改的行。
> B0 不改对象模型、不引入 `send_message`（那是 B1 的事）。主线仍是现在的「文本即回复 + `stay_silent`」。

## Context

### 核心问题

全局助手「说过的事做不到、做到一半的事不知道」：orynd 重启、协调宿主子进程崩溃、回合卡死时，助手要么丢了该叫醒它的消息，要么不知道自己上一步有没有生效，要么说完「稍后告诉你」就再也没有下文。B0 要给出四个保证：

1. **该叫醒助手的投递不会因为重启而丢失**（至少一次，可识别重复）。
2. **执行到一半被打断的写操作，助手醒来时会被告知**，并按「可直接重做 / 先核实」分级。
3. **助手承诺了稍后汇报、却没有任何东西会叫醒它时，当场被追问一次。**
4. **助手回合卡死时自动中止并告知**，不会把主线和后续自动来料永远堵住。

### 现状锚点（已核对代码）

**投递**：唯一入口是 `threads.Service.Deliver`（`internal/threads/coordinator.go:630`），`ack` 在 omp 接受命令时调用一次；排队的 `t.queue`、`t.pending`、`turnRef` 都只在内存。各类投递的现状：

| 类别 | 落库 | orynd 重启后 |
|---|---|---|
| 交给助手的运行结果、研究发现 | `assistant_inbox`，`delivered_at` 空即待投（`coord/main.go:~385-560`） | 每分钟 `retryInbox` 重投，at-least-once，**不丢**；已投未 ack 的会重复 |
| 线程回报（派出线程 → 发起对话） | 只有 `thread_reports` 登记，正文不落库 | `deliverReport` 不管 `Deliver` 成败，`final` 时都 `consume` 登记（`coord/reports.go:317-324`）。**回报卡在内存队列时重启即丢，登记也已消费** |
| 主线提醒、线程内定时 | `schedule_runs` | `schedule.recover`（`internal/schedule/loop.go:1002`）把 `pending` 一律记 `failed/interrupted`，**到点但没投出的提醒不重投** |
| 确认卡 | `assistant_confirmations` | `restoreConfirmations` 恢复（`coord/confirm.go:230`），不丢 |
| 视图 `await` | 只在 `views.m` 内存（`coord/views.go:136,192`） | 应答直接丢弃（`views.go:~259`），助手不知道问题作废了 |

**宿主工具**：Core 发 `host_tool_call{id, toolCallId, …}` → `hostToolCallLocked`（`threads/coordinator.go:781`）→ `coord.HostToolCall`（`coord/tools.go:35`）。去重只有内存里的 `t.hostCalls[f.ID]`。`coord_actions` 是**执行之后**才写的审计（唯一写入点 `coord/coord.go:369 audit`），没有 `tool_call_id`；`computer_*` 不写审计。orbd 不重放 `host_tool_call`（`orbdrt/pendingui.go:13-130`）。orynd 重启时 coordhost 子进程随之被杀（`coordhost/host.go:270` 的 `Pdeathsig`），会话由 `open_session` 续上。

**Core 恢复会话时的行为**（核对自 oryn-core）：未配对的工具调用在构造请求时被补成错误结果「No result provided」（`packages/ai/src/providers/transform-messages.ts:~1445`）。也就是说，**崩溃前已经执行的写操作，在模型看来是「没有结果」**，模型很可能用新的 `toolCallId` 再做一次。所以按 `toolCallId` 去重防不住重复执行，必须**主动告诉模型「那一步可能已经生效」**。

**回合**：主人消息默认 `steer`、Ctrl+Enter 为 `followUp`（`web/src/state/actions.ts:~145-157`）；自动消息一律 `followUp`（`coordinator.go:630`）。主人插话本来就插在自动来料前面，现有排队可用，**缺的只是看门狗**：`internal/` 下没有回合级超时。宿主工具有各自上限（60s / 5min / 30min，`coordinator.go:788-795`），模型请求卡死或 `pendingAsync` 复位不了时，线程会一直 `working`，主线的 `mainStateChanged`（`coord/main.go:~319`）不触发，后续收件全部堵在 followUp 后面。

**回合钩子**：`Observer.StateChanged`（`threads/service.go:~705 recompute`）给出 working↔idle 边沿；`coord.lastAssistantText` 可从库里取最后一条回复；`Deliver` 加 `Tag` 能拿到一次 `TurnEnded`（`coord/reports.go:80`）。`MarkQuiet` 只在 `autoOnly` 回合生效（`service.go:~748`）。

## 已定决策

- 只做助手侧（`kind = assistant`，含主线与主人手动开的助手对话）。Space 协调者与工作线程不在 B0 范围，但新表与入口不写死 kind，后续可放开。
- 不改 Core。所有保证在 orynd 侧实现；Core 的「No result provided」行为作为前提写进测试注释。
- 不按 `toolCallId` 重放结果（Core 不会重发同一调用，存结果没有用处）。意图日志只为「崩溃检测 + 恢复提示」服务。
- 投递语义统一为 at-least-once：每条自动消息的首行带稳定的投递 id（`inb_…`、`rep_…`、`srn_…`），助手提示词说明「同一 id 重复出现时忽略后来的」。
- 新增的追问、恢复、看门狗消息都走现有 `Deliver` 自动消息通道，首行 `[Oryn … · automatic]`，前端照现有规则折叠；不新建消息类型。

## 决策记录（2026-12-04 主人确认）

- **D1 重启时没投出的提醒**：`mode = thread` 的 `pending` 运行在计划时间后 1 小时内重投一次（所有线程内定时都适用），超过 1 小时仍记 `interrupted`，沿用现有 `missed` 提示。
- **D2 承诺核查的范围**：**只做主线**；同一条主人消息引起的回合链至多追问一次。主人手动开的助手对话不做。
- **D3 看门狗阈值**：`working` 且 10 分钟内没有任何 agent 帧、没有在途宿主工具调用、`pendingAsync` 为假即判卡死。
- **D4 `computer_*` 的参数进意图日志**：经 `share.(*Service).RedactText` 脱敏后截断到 500 字。

## 方案

### 1. 宿主工具意图日志（`host_tool_intents`）

**表**（迁移 `0090_host_tool_intents.sql`，无外键，沿用 `coord_actions` 的风格）：

```sql
CREATE TABLE host_tool_intents (
    id            TEXT    PRIMARY KEY,           -- hti_<ULID>
    thread_id     TEXT    NOT NULL,              -- 发起调用的助手对话
    tool_call_id  TEXT    NOT NULL,
    tool_name     TEXT    NOT NULL,              -- oryn 工具记为 oryn:<op>
    class         TEXT    NOT NULL CHECK (class IN ('redo','verify')),
    summary       TEXT    NOT NULL DEFAULT '',   -- 脱敏、≤500 字的参数摘要
    boot_id       TEXT    NOT NULL,              -- 写入时 orynd 的启动 id
    state         TEXT    NOT NULL CHECK (state IN ('pending','done','failed','interrupted')),
    started_at    INTEGER NOT NULL,
    finished_at   INTEGER,
    result_hint   TEXT,                          -- 成功时的关键产物（如新线程 id），≤200 字
    noticed_at    INTEGER,                       -- 已写进恢复提示的时间
    UNIQUE (thread_id, tool_call_id)
);
CREATE INDEX host_tool_intents_open ON host_tool_intents (thread_id) WHERE state IN ('pending','interrupted') AND noticed_at IS NULL;
```

**分类**（新文件 `internal/coord/intents.go`，表驱动，带单测锁住每个工具的归类）：
- 不记：只读工具（`list_*`、`read_*`、`get_*`、`recall_*`、`computer_status`、`computer_read/grep/glob/find/lsp`、`search_history` 等）、`stay_silent`、`load_tools`。
- `redo`（重做无害）：`archive_thread`、`update_thread`、`abort_thread`、`set_thread_model`、`wake_thread`、`remember`、`update_main_notes`、`computer_download`；`oryn` 写操作里 HTTP 方法为 `PUT` / `PATCH` 的（按 `apispec` 判定）。
- `verify`（可能已生效，先核实）：`create_thread`、`send_message`、`set_schedule`、`write_thread_file`、`put_thread_file`、`save_file`、`share_file`、artifact 的创建 / 导入 / 写数据类、`computer_bash/write/edit/eval/ast_edit/upload/record`、`render_ui/render_html` 带 `await`；`oryn` 写操作里 `POST` 的。
- 走确认卡的操作（`confirm.go`）不记：它们的执行已由 `assistant_confirmations` 的 CAS 保证至多一次且可恢复。

**挂载**：`coord.HostToolCall` 入口，`restrictedToolGate` 之后、`switch c.Name` 之前。
1. 需要记录的调用：`INSERT … ON CONFLICT (thread_id, tool_call_id) DO NOTHING` 写 `pending`。冲突（同一进程内的协议级重放）时不再执行，返回「该调用已在执行或已完成」的错误结果；与现有内存 `hostCalls` 去重互为兜底。
2. 执行后 `UPDATE` 为 `done` / `failed`，`result_hint` 由各工具的结果提取（`create_thread` 取新线程 id，`set_schedule` 取定时 id，`oryn` POST 取响应里的 `id`）。
3. `audit` 不动，只给 `coord_actions` 加可空列 `intent_id` 关联（同一迁移）。
4. 写库失败时**不执行**该调用，返回 `intent_unavailable` 错误：宁可本次失败，也不制造无痕的副作用。

**启动**：`coord.Run` 启动段（`restoreConfirmations` 旁边）把 `boot_id ≠ 当前` 且 `state = pending` 的行改为 `interrupted`。保留 7 天，`done/failed` 7 天后删、已提示的 `interrupted` 7 天后删，挂在现有每日清理上。

### 2. 线程回报不丢

改 `deliverReport`（`coord/reports.go:291`）：
- 终态回报（`final`）投递前先把 `thread_reports.sent_at` 置为当前时间，再 `Deliver` 并传 `ack`。只有 `ack(nil)` 才 `consume` 登记；同步错误（`queue_full`、`no_orb`）或 `ack(err)` 时保留登记，`attempts + 1`、`next_at = now + min(5m, 10s·2^attempts)`、`sent_at` 清空；8 次失败后 `drop("delivery failed")`。`thread_reports` 加 `attempts`、`next_at`、`sent_at` 三列（同一迁移）。
- 重试不能靠 `processReports`：它只处理目标线程的状态事件（`coord/reports.go:163`），目标线程早已结束时不会再有事件。改为在 `coord.Run` 的每分钟维护（`coord/coord.go:260`，与 `retryInbox` 同处）新增 `retryReports`：取 `next_at ≤ now` 的登记，以及 `sent_at` 早于本次 orynd 启动时间的登记（重启前已投出、没等到 `ack`），走现有 `recheckUntagged` 从转录重推终态后再投；推不出终态的保持登记等事件。正文由 `lastAssistantText` 从库里重取，不需要存正文。
- 回报首行加登记代号：`[Oryn thread report · automatic] <thread> is now <state> (rep_…).`，重复时可识别。
- `drop` 的三种原因（目标已归档、限速、线程不在）保持原语义。

### 3. 提醒不丢（按 D1）

改 `schedule.recover`（`internal/schedule/loop.go:1002`）：`mode = thread`、`status = pending`、`now − scheduled_for ≤ 1h` 的运行不再记 `interrupted`，改为 `requeued`（新状态值，迁移更新 CHECK）并交回 `launch` 重新 `deliver`；头行沿用首次投递的格式（含 `scheduled for`），保证 `runAnchor` 仍能对上。超过 1 小时的保持现状。

### 4. 恢复提示

新文件 `internal/coord/recovery.go`：

- **触发**：每个助手对话在本次 orynd 启动后第一次 agent 就绪时（主线在 `keepWarmLoop` 等 `Recovered()` 之后；其它对话在下一次被唤醒时），若存在未提示的 `interrupted` 意图、本对话里被丢弃的视图 `await`、或本对话目标的 `interrupted` 提醒，就 `Deliver` 一条恢复消息（Tag `rcv_…`），投出后把这些行的 `noticed_at` 置上。不为了发恢复提示去唤醒一个已停机的普通助手对话。
- **正文**（英文首行 + 结构化列表，与现有自动消息风格一致）：

```
[Oryn recovery · automatic] Oryn restarted while you were working. Before continuing:
- create_thread (verify) at 10:42: "修 CI …" — it DID take effect: thread t_abc exists. Do not create it again.
- computer_bash (verify) at 10:43: "pnpm publish …" — unknown whether it ran. Check the computer before retrying.
- archive_thread (redo) at 10:44: safe to repeat if still needed.
- render_ui await at 10:40: the owner's answer was lost; ask again if you still need it.
Tell the owner only what affects them.
```

- **自动核实**（只做便宜且确定的）：`create_thread` 用 `thread_reports.requested_at` 与 `actor_thread_id` 找到新建的线程则写「已生效」；`oryn` POST 有 `result_hint` 的写「已生效」；其余写「不确定」。
- 主线提示词（`mainGuide`）与助手提示词各补一句：恢复消息与看门狗消息是系统通知，按其中的分级行事；只有影响主人的才告诉主人，否则可以 `stay_silent`（主线）或简短确认（普通对话）。

### 5. 承诺核查（按 D2）

新文件 `internal/coord/promise.go`：
- **触发**：主线（`threads.main = 1`）`StateChanged` 从 `working` 到 `idle`，且本回合链不是由 `chk_` / `rcv_` / `wdg_` 自动消息开启的。主人手动开的助手对话不做（D2）。
- **读文本**：用 `lastAssistantText` 取本回合链最后一条 assistant 文本（从最后一条主人或自动 user 消息之后算起）。
- **判定承诺**：中英正则表（「稍后 / 待会儿 / 完成后 + 告诉 / 通知 / 汇报你」「我先查一下」结尾、「get back to you」「report back」「circle back」「let me check」结尾等）；排除「有需要再告诉我」「let me know」这类把球交给主人的句子。正则表与反例全部写进单测。
- **判定有人会叫醒它**（任一成立即放行）：
  - 存在 `report_to = 本对话` 且未消费的 `thread_reports`；
  - 本对话上存在启用的 `mode = thread` 定时（提醒）；
  - 本回合链内有 `verify` 类的 `create_thread` / `send_message` / `set_schedule` 意图（覆盖「建完马上就结束」的情形）。
- **追问**：`Deliver`（Tag `chk_…`）一条：

```
[Oryn self-check · automatic] Your last message promised a later update, but nothing will wake you up: no thread is reporting back to this conversation and no reminder is set. Either finish now and give the answer, set a reminder or dispatch a thread that will report back, or tell the owner plainly what you are waiting for. If you already answered, do nothing.
```

  该回合 `autoOnly` 为真，主线可以 `stay_silent`。同一条主人消息引起的回合链至多追问一次（内存里记最近一次追问对应的主人消息 seq；重启后丢失只会多追问一次，可接受）。
- **分段计数**：`chk_` / `rcv_` / `wdg_` 开启的回合不计入主线 `mainEpisodeTurns`（`coord/main.go:~319` 的 `turns++` 处按 Tag 跳过）。

### 6. 看门狗（按 D3）

- `threads.Live` 增加 `lastFrameAt`（任意 agent 帧都刷新），`threads.Service` 新增只读方法 `Progress(threadID) (working, streaming, pendingAsync bool, hostCallsInFlight int, lastFrameAt int64)`。
- `coord` 每 60 秒扫一遍 `kind = assistant` 且 `working` 的线程：`hostCallsInFlight == 0 && !pendingAsync && now − lastFrameAt ≥ 10m` 判为卡死。
- 卡死时：调用现有 `Service.Abort`（`threads/agent.go:~1410`），等回到 `idle` 后 `Deliver` 一条（Tag `wdg_…`）：

```
[Oryn watchdog · automatic] Your previous turn made no progress for 10 minutes and was stopped. Messages that arrived meanwhile are delivered next. If the stopped work still matters, resume it; if it involved an external action, check its state first.
```

- 同一线程 30 分钟内至多处置一次，避免反复中止；每次处置写 `coord_actions`（`action = watchdog_abort`，`origin = auto`）。

## 步骤（每步单独提交，带测试）

1. **S1 迁移与查询**：`0090_host_tool_intents.sql`（新表、`coord_actions.intent_id`、`thread_reports.attempts/next_at/sent_at`、`schedule_runs` 状态加 `requeued`），sqlc 查询，`make gen`。
   验收：`go test ./internal/store/...` 通过，`make check-gen` 干净。
2. **S2 意图日志**：`intents.go` 分类表、`HostToolCall` 入口挂载、`result_hint` 提取、启动标 `interrupted`、写库失败拒绝执行。
   验收：单测覆盖每个工具的归类；`create_thread` 执行中途取消 ctx 后行仍为 `pending`，重建 Service（新 `boot_id`）后变 `interrupted`；同一 `(thread, toolCallId)` 第二次调用不执行；只读工具不写行；写库失败时工具未执行。
3. **S3 回报不丢**：`deliverReport` 按 `ack` 消费、`retryReports` 周期重试与重启补投、首行带代号。
   验收：`Deliver` 返回 `queue_full` 时登记保留并在退避后重投成功；`ack(err)` 同理；8 次失败后丢弃；模拟重启（已 `Deliver` 未 `ack`）后由 `RecoveredOutcome` 再投一次且正文一致。现有 `reports_test.go` 全部通过。
4. **S4 提醒重投**：`schedule.recover` 的 `requeued` 分支。
   验收：计划时间 30 分钟前的 `pending` 运行在 `recover` 后被重新投递、头行与首次一致、`runAnchor` 能结算；2 小时前的仍记 `interrupted`。现有 `realthreads_test.go`、`schedule_test.go` 通过。
5. **S5 恢复提示**：`recovery.go`、自动核实、提示词补句、`noticed_at`。
   验收：e2e（参照 `internal/server/e2e_m19_test.go`）：助手调用 `create_thread` 后在结果返回前重启 Service，主线就绪后收到一条恢复消息，写明新线程已存在；只投一次；视图 `await` 被丢弃时消息里有对应条目；没有中断项时不投。
6. **S6 承诺核查**：`promise.go`、正则表、放行条件、Tag 与分段计数豁免。
   验收：单测覆盖中英承诺句与反例；e2e：助手回复「我查一下稍后告诉你」且未派线程 → 收到一次 `chk_` 追问；派了线程或设了提醒 → 不追问；`chk_` 回合结束后不再追问；`chk_` 回合不增加主线分段回合数。
7. **S7 看门狗**：`Live.lastFrameAt`、`Progress`、扫描与处置、冷却。
   验收：用 fake clock 与假 agent：10 分钟无帧且无在途工具 → `Abort` 并投 `wdg_` 消息；有在途 `computer_bash`（30 分钟上限）时不处置；`pendingAsync` 为真时不处置；30 分钟内不重复处置。
8. **S8 文档**：`docs/features.md`「全局助手」与「主线」小节、`docs/protocol.md`（新表、新 Tag、自动消息首行格式、`requeued`）、`internal/coord/userdocs` 对应页、README 相关行；在研究报告第 6 节把 B0 标为已落地并链接本计划。

全部完成后跑一次 `go test ./internal/coord/ ./internal/threads/ ./internal/schedule/ ./internal/server/` 与 `go vet ./...`。

## 风险

- **重复执行仍可能发生**：恢复提示只能告诉模型「可能已生效」，模型仍可能重做。缓解：对最常见的 `create_thread` 做自动核实并写明「已存在，不要再建」；B2 守门人上线后外发类动作另有审查兜底。
- **追问的误报**：正则会把一些修辞句当承诺。缓解：放行条件宽松（有任一后台工作即放行）、每条主人消息至多一次、追问文本给了「已答完就什么都别做」的出口；上线后按日志调整正则。
- **看门狗误杀**：极长的单次思考在 10 分钟内没有任何流式帧的情况很少，但存在。缓解：阈值按 D3 可调为常量；处置前确认没有在途宿主工具与 `pendingAsync`；处置写审计便于回查。
- **at-least-once 带来的重复消息**：首行带投递 id，提示词要求忽略重复；收件与回报本来就可能重复，现在只是可识别。
- **意图表写放大**：每次写类宿主工具多两次小写入；助手的写操作频率低，7 天清理，体量可忽略。

## Assumptions & contingencies

- Core 恢复会话时对未配对工具调用补「No result provided」（oryn-core `transform-messages.ts:~1445`）。若 Core 将来改为重放同一 `toolCallId`，S2 的唯一约束会挡住重复执行，届时再考虑存结果重放。
- `ack` 的语义是「omp 已接受命令」，不是「回合已处理」。回报在被接受后、模型处理前遇到 Core 崩溃，仍可能丢；这种情况由 Core 会话持久化覆盖（消息已写入会话），不在 B0 处理。
- 若 S5 发现「其它助手对话在下次唤醒时才收到恢复提示」体验不好，可改为写进该对话的未读提醒，而不是主动唤醒；不改变数据模型。
