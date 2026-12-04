# M37 — orb 热换（第一期：同 provider 快照热换）：实施计划

> 状态：已完成（S1–S8 合入，2026-12-04；S1 的 sysbox 与 Firecracker 实跑待部署宿主）。
> 调研底稿：`agent://OrbSwapScout`（热换与闲置回收）、`agent://ThreadApiScout`（API、助手分级、前端设置页）、`agent://BrowserProfileScout`（Profile 租约）。
> 本文自包含；工作区由多个会话共用，提交时只带本步骤改的行。行号只作提示，动手前按符号重读；标「[待核]」的引用未逐行复核。
> 后续：`docs/plan-m39.md`（跨 provider 热换、闲置回收与恢复）沿用本文的状态机、表结构与改绑契约，见「共享契约」一节。

## Context

现状（已核对源码）：

- **线程与 orb 的绑定没有 CAS。** 写 `threads.orb_id` 的地方：
  - 建线程：`internal/threads/threads.go:212-246`。新 orb 由 `ResolveForNewOrb` 解析 Profile 后调用 `orbs.Create`，有项目、无 Profile 时先试 `ClaimPool`。
  - fork copy 绑定：`internal/store/queries/thread_durability.sql:11-12` 的 `SetThreadOrbAndForkOp`，条件只有 `WHERE id = @id`。
  - orb 删除后置空：`internal/threads/service.go:998-1008`（`handleOrbEvent` 的 `state == deleted` 分支：清 `t.agent`、`resetLiveLocked`、`SetThreadOrb(nil)`、`broadcastLiveResetLocked`）。
  - `SetThreadOrb` 在 `queries/threads.sql:85-86`，同样没有 CAS。
- **fork copy 的持久化状态机**是热换最接近的样板：
  - 阶段 `snapshot → create_orb → copy → fork`（`internal/threads/durable.go:21-30`），JSON 存在 `threads.fork_op`（`durable.go:33-43`，迁移 `0006_thread_durability.sql`）。
  - `runForkCopy`（`durable.go:224-317`）：快照 id 先落库再入队（`orbs.Snapshot` 按 `(orb, snapID)` 幂等，`internal/orbs/service.go:1319-1340`）；用 `FindUnboundSnapshotOrb`（`thread_durability.sql:39-43`）复用重启前已建未绑定的 orb；新 orb 沿用源 orb 的 `GithubIdentity` 与 `Automation`（`durable.go:272-277`）；绑定返回 0 行时用 `DeleteUnused` 回收新 orb（`durable.go:290-299`）。
  - `recoverForks`（`durable.go:190-222`）对未知阶段走 `default` 分支：orb ready 就 `startAgent`。**旧二进制读到新阶段会误处理**，所以热换不能复用 `fork_op` 列。
- **`ownThread` 的「快照后代」豁免实际不生效。** `ownThread`（`internal/threads/agent.go:509-531`）在线程不属于报上来的 orb 时，只有 `snapshotOf(orb, owner)` 为真才回 `foreign_thread`，否则 `orbs.Kick` 并回 `forbidden`。但 `snapshotOf`（`agent.go:534-546`）沿 `orbs.snapshot_of` 逐代 `GetOrb`，而 `insertOrb` 往这一列写的是**快照 id**（`internal/orbs/service.go:904-906`；spawn 也把它当 `SnapshotID` 用，`service.go:572-573`），不是源 orb id，所以这条链永远对不上。
  - 快照派生的新 orb 不会报上源 orb 的线程，靠的是 orbd 登记表带 `orbId`、不符就整体忽略（`internal/orbdrt/registry.go:11-45`）。
  - **热换后被换下的旧 orb** 登记表里仍有这些线程（`agentStop` 只停进程、不移出登记表，`orbdrt/agent.go:826-838`；只有收到 `foreign_thread` 才 `dropThread`，`orbdrt/runtime.go:1249-1270`，它不删会话目录）。旧 orb 一重连就会被 `Kick`，必须处理。
- **静止闸门**：`TryQuiesce`（`internal/threads/service.go:794-849`）锁住 orb 上全部线程，`quiescentLocked`（`service.go:852-854`）要求 settled、无排队、无在途命令与投递。冻结 / 停机经它提交（`orbs/service.go:292-296`、`:1727-1779`）。控制面**看不到也拦不住单次工具调用**：agent 循环在 orb 内的 omp 里，Oryn 只观察 `tool_execution_*` 帧（`internal/threads/live.go:167-185`），没有「在工具调用边界暂停」的 RPC。
- **首批命令持久化**：`threads.startup_frames`（`durable.go:75-106`）。`pendingStartup` 在「含 prompt 且主会话已有消息条目」时整批丢弃（`durable.go:98-102`），这条规则只适用于建线程的首条消息；线程加载时排队（`service.go:515-524`）。运行中被排进 `t.queue` 的普通消息只在内存里。
- **快照与新 orb 的规格**：
  - `resolveProvider`（`orbs/service.go:715-760`）：没显式指定 provider 时沿用源 orb 的 provider；`resolveTarget`（`:771-818`）：显式 `Type` 优先。`Create` 对「专为本次创建拍的快照」在失败时释放快照（`:864-874`）。
  - 快照随以它新建的 orb 删除时释放（`releaseSnapshot`，`:1297-1316`；调用在 delete 任务完成处 `:1569-1571`）。
  - Firecracker：`snapshot`（`internal/providerrt/firecracker.go:685-740`）注释写明「运行中先 fsfreeze → 暂停 → 稀疏复制 → 恢复 → fsthaw；已暂停或已停机直接复制」；从快照建 VM 时 CPU / 内存取**本次请求的类型**（`firecracker.go:264-268,312`），磁盘是快照盘的稀疏复制（`:343-345`），空盘才用 provider 级 `disk_gb`（`:347`；`internal/config/firecracker.go:26-27`）。`FirecrackerType` 只有 CPU 与内存，**磁盘大小不是类型属性**。冻结前只做 `sync` 不做 fsfreeze（`firecracker.go:608-627`）。
  - Docker：`commit`（`internal/providerrt/docker.go:379-430`）对 sysbox 运行中的容器先 stop 再 commit 再 start，暂停的 unpause→stop→commit 且拍完保持停机，已停机直接 commit；普通容器直接 commit。建容器时 `--cpus` / `--memory` 取请求的类型（`docker.go:~540-578`）。
  - 四个驱动的能力位都声明 `Snapshot: true`（`dispatch.go:53`、`docker.go:75`、`firecracker.go:125`、`process.go:74`）。
  - 以上「停机 orb 能拍快照」「从快照建 orb 能换规格」只是读代码的结论，**没有实跑**，见 S1。
- **会话续传靠游标**：`entries.append` 要求 `baseOffset == 游标`（`internal/threads/entries.go:55-96`），游标按 `(thread, file)` 存字节偏移。新 orb 的盘来自快照，会话文件字节与旧盘一致，所以只要快照晚于最后一次入库，游标就能续上。omp 的 `get_state` 返回 `sessionFile` / `sessionId`（`web/src/omp/rpc-types.d.ts:6936` 起的 `RpcSessionState`）。
- **Profile 租约**：独占 = `browser_profiles.holder_orb_id`，部分唯一索引（`0014_desktop_profiles.sql:13,21`）。`SetOrbProfile`（`internal/desktop/sync.go:791-883`）的做法：原持有者先关闭式保存（`checkinLocked(exportClosed)`），再在一个事务里释放旧租约、取得新租约、写绑定；失败则按原绑定重新装载。
- **随 orb 删除丢失的东西**：orb 是软删除，外键级联不触发；delete 任务完成时代码清理 `orb_desktops`（`orbs/service.go:1566`）与服务镜像、公开分享（`dropPortalState`，`internal/orbs/services.go:278-285`）。`portal_shares` 按 `(orb_id, port)` 存（`0010_services_portals.sql:21-27`）；portal 主机名用**线程短码**解析到线程当前的 orb（`internal/portal/portal.go:181-190`），分享按 `(orb, port)` 查（`portal.go:351`）。
- **特殊 orb**：runner、box、协调 orb、助手的电脑、沙箱由 `DeleteUnused` 排除（`orbs/service.go:1223-1235`）；fork copy 拒绝 runner / box（`threads.go:1178-1184`）；建线程拒绝池 orb、电脑、沙箱、协调 orb（`threads.go:188-207`）。
- **入口**：线程操作菜单 `useThreadActions`（`web/src/components/thread/ThreadHeader.tsx:360`，fork 项 `:498-502`）；`ForkDialog`（`web/src/components/thread/Dialogs.tsx:359`，dialog switch `:1880`）；对话框类型 `web/src/state/ui.ts:22`；信息面板 `OrbSection`（`web/src/components/thread/InfoPanel.tsx:451`，`OrbSpecs` `:397`）。`Orb.threadIds` 已在 API 里（`schema/openapi.yaml:13665-13667`）。
- **助手分级**：`internal/coord/apipolicy.go:171-178`（orbs 域）；orb 路径上的写操作必须 `guardOrb`（`apipolicy_test.go` 的守卫断言），计数断言在 `apipolicy_test.go:87`（当前 read 143 / write 89 / confirm 65 / deny 136）。
- **CLI**：`oryn orb pause|resume|rm`（`cmd/oryn/orb.go:72-97`）。

核心问题：**让一台 orb 上的全部线程在不丢会话、不丢工作区的前提下搬到同 provider 的另一种规格上；任何一步失败都留在旧 orb，旧盘在新 orb 验证通过、线程改绑提交之前绝不删除。**

## 已定决策

1. 第一期只做**同 provider** 换类型（规格），走快照：给旧 orb 拍快照 → `orbs.Create{SnapshotOf, SnapshotID, Type}` 建新 orb；整块磁盘继承（会话目录、依赖、被忽略的文件都在）。跨 provider 放 M39。
2. **以 orb 为单位**：这台 orb 上的全部线程（含已归档的、fork share 出来的）一起搬。对话框列出会被一起搬的线程。
3. 持久化状态单独存，不往 `fork_op` 塞新阶段。本文选**独立表 `swap_ops`**（理由见方案第 1 节），控制面重启可续作。
4. 流程：受理后暂持后续输入 → 等正在进行的工作结束 → 快照 → 建新 orb → 在新 orb 启动 agent 并验证会话能续上 → 验证通过后在一个事务里以 CAS（`WHERE orb_id = @old`）改绑全部线程 → 旧 orb 冻结保留一段时间供回滚，到期按现有无引用规则回收。任何一步失败：删新 orb，线程留在旧 orb。**绝不先删旧盘。** 不取消任何正在做的事；快照开始之前可以取消。
5. 被换下的旧 orb 重连时不能被 `Kick`（方案见第 4 节）。
6. 排除 runner、box、助手的电脑、协调 orb、沙箱、预热池 orb（含 M35 预构建 orb）。
7. 浏览器 Profile 独占租约先从旧 orb 释放、再由新 orb 取得；沿用旧 orb 的 `GithubIdentity` / `Automation`；portal、受管服务、公开分享的影响写进对话框与文档。
8. 入口：线程操作菜单「更换 Orb…」与信息面板 orb 段；REST 用 orb 级路径（理由见第 5 节）；助手按 `apipolicy` 分级。
9. **S1 是技术验证**，结论决定后续步骤的分支（见步骤 S1）。

默认值（`orynd.yaml`，见第 7 节）：旧 orb 保留 `24h`，等待静止上限 `2h`，探测超时 `5m`。

### S1 验证记录（2026-12-04）

- **V1 runc ↔ runc 已实跑通过**（Oryn KVM 沙箱，Arch、内核 6.1、Docker 29.9.3、runc；镜像取 `ghcr.io/lynricsy/oryn-orb:0.1.2` 打标为 `oryn-orb:dev`，测试会把 orbd 换成占位脚本，只验证驱动）：`ORYN_TEST_DOCKER=1 go test ./internal/providerrt/ -run 'TestSwapRealDocker|TestDockerRealSmoke' -v` 通过，`small`（1 核 1g）在 running / paused / stopped 三种状态下快照后都能以 `large`（2 核 2g）建出新容器，`NanoCpus` / `Memory` 与标记文件、会话文件字节核对一致。沙箱的根盘是 overlay，dockerd 的数据目录须放在 tmpfs 上才能解出镜像层的 whiteout。
- **未实跑**：sysbox（沙箱内核不支持模块，`sysbox-mgr` 启动时读 `/proc/modules` 失败）与 Firecracker（沙箱没有 `/dev/kvm`）。`TestSwapRealDocker` 的 runc ↔ sysbox 子用例与 `TestSwapRealFirecracker`（V2）仍待部署宿主。
- **后续按「现方案」实施**：停机来源不唤醒；从快照建 orb 可换 CPU / 内存；对话框不展示磁盘；允许 runc ↔ sysbox 换类型。
- **读代码复核**（四条结论都成立，没有改方案）：
  - 停机来源能拍完整快照：Docker `commit` 对普通容器任何状态都直接 `docker commit`，sysbox 容器 `exited` 时同样直接 commit（停机时 sysbox 已把内层目录同步回可写层，`orb_disk.go` 的 `defaultSysboxDataRoot` 注释）；Firecracker `snapshot` 在进程不在时 `vmState` 为空串，直接 `CopySparse` 可写盘。
  - 换 CPU / 内存：Docker `spawn` 新建容器时 `--cpus` / `--memory` / `--runtime` 全部取 `p.Type` 解析出的类型；Firecracker `create` 把 `vm.CPUs / vm.MemMB` 设为本次类型，`Boot` 的 `/machine-config` 用这两个值。两者对**已存在**的容器 / VM 不改规格，热换总是新建 orb，不受影响。注意：两个驱动对未知类型都静默回落到默认类型，受理时必须校验 `Type` 在 `orbTypes` 里（第 2 节已有）。
  - 磁盘：Firecracker 从快照建盘是快照盘的稀疏复制（大小 = 来源盘），只有空盘才用 provider 级 `disk_gb`；Docker 类型没有磁盘属性。
  - runc ↔ sysbox：快照是普通镜像，`spawn` 按目标类型决定 `--runtime`、`--cap-drop`、`ORYN_NESTED_DOCKER`，代码里没有绑定来源运行时的地方。sysbox → runc 时内层 Docker 的数据留在 `/var/lib/docker` 里但不再有 dockerd，属预期。
- **待主人在部署宿主上执行（唯一事项）**：
  - Docker 宿主（有 `oryn-orb:dev`，登记了 `sysbox-runc` 时同时覆盖 runc ↔ sysbox）：`ORYN_TEST_DOCKER=1 go test ./internal/providerrt/ -run TestSwapRealDocker -v -count=1`
  - Firecracker 宿主（root；`make fc-artifacts`；`deploy/firecracker/oryn-fc-net.sh up`）：`sudo ORYN_TEST_FIRECRACKER=1 go test ./internal/providerrt/ -run TestSwapRealFirecracker -v -count=1`
  - 失败时按步骤 S1 的分支改写：停机快照不完整 → `quiesce` 前对 `stopped` 来源先 `Wake` 并计入超时；某驱动换不了规格 → 该 provider 受理返回 `swap_unsupported`、对话框不列；盘大小变了 → 重新评估磁盘展示；runc ↔ sysbox 失败 → 受理拒绝跨运行时的类型。

## 决策记录（2026-12-04 主人确认：以下各条全部按建议执行）

- **D1 agent 能否自己请求换 orb**：建议本期**不支持**。agent 在回合中请求换 orb 时，静止闸门要等它自己的回合结束，换完后新 orb 上的 agent 是静止的，没人续做原任务；要做好需要「换完自动投递一条续作消息」和确认卡两件事。本期 agent 可在回复里建议主人换，主人或全局助手（确认卡）执行。以后要做：orb 内 ctl `orb.swap` → 控制面挂确认卡 → 完成后以自动化身份投递续作消息。
- **D2 工具调用边界暂持**：已定决策写的是「等正在跑的工具调用结束、暂持后续调用」。Oryn 的 agent 循环在 orb 内（omp），控制面拦不住单次工具调用的开始。建议本期落成**回合边界**：受理后暂持一切新输入，等每个线程走到静止（`TryQuiesce` 同一判定）再快照。真正的工具调用边界暂持需要 oryn-core 新增 RPC（暂停在下一次工具调用前、报告「无在跑工具」），跨仓库，留到后续。见风险 R1。

## 方案

### 共享契约（M39 沿用，改名须同步两份计划）

- 表 `swap_ops` 与 `swap_op_threads`（第 1 节），一行 = 一次搬迁。
- `kind`：M37 定义 `snapshot`（快照热换）、`rollback`（回滚到保留的旧 orb）；M39 增加 `transfer`（跨 provider 导出导入）、`restore`（从归档恢复）。
- `stage`：M37 定义 `quiesce`、`snapshot`、`create_orb`、`probe`、`rebind`，终态 `done`、`failed`、`cancelled`；M39 增加 `export`、`import`。各 kind 的阶段序列：

  | kind | 阶段 |
  |---|---|
  | `snapshot` | `quiesce → snapshot → create_orb → probe → rebind → done` |
  | `rollback` | `quiesce → create_orb`（唤醒保留的旧 orb，不新建）`→ probe → rebind → done` |
  | `transfer`（M39） | `quiesce → export → create_orb → import → probe → rebind → done` |
  | `restore`（M39） | `create_orb → import → probe → rebind → done` |

- **前向兼容**：恢复循环只处理自己认识的 `kind` 与 `stage`，遇到未知值记一条 `slog.Warn` 后跳过该行、不改动它。M37 二进制因此不会误推进 M39 的行。
- 改绑：`threads.Service.rebindTx(ctx, q, op swapOp) (int64, error)`，语义见第 3 节第 6 步；M39 的 `restore` 用同一函数，`from` 为空串时条件换成 `orb_id IS NULL AND workspace_archive_id = @archive`。
- 暂持输入：`threads.startup_frames` 里带暂持标记的帧（送达凭据逐帧持久化，见实施记录 S3）；M39 恢复期间的排队复用它。`threads.startup_after` 只记录暂持开始时的消息数，不参与送达判定。
- 探测：orbd ctl `swap.probe`（第 4 节），M39 导入后同样调用。
- 旧 orb 豁免：`ownThread` 查 `swap_op_threads`（第 4 节）。

### 1. 数据与迁移

迁移 `internal/store/migrations/0092_swap_ops.sql`（M37 预留 0092–0093，只用 0092；原计划 0091，因上游 `0089_thread_work_states.sql` 整体顺延一位）：

```sql
-- +goose Up
-- M37：orb 搬迁（热换 / 回滚；M39 增加跨 provider 与恢复）的持久化续作。
CREATE TABLE swap_ops (
    id               TEXT    PRIMARY KEY,                 -- swp_<ULID>
    kind             TEXT    NOT NULL,                    -- snapshot | rollback（M39：transfer | restore）；不加 CHECK，见前向兼容
    stage            TEXT    NOT NULL,                    -- 见共享契约；终态 done | failed | cancelled
    from_orb_id      TEXT    REFERENCES orbs (id),        -- 被换下的 orb；软删除后行仍在
    to_orb_id        TEXT    REFERENCES orbs (id),        -- 新 orb；create_orb 阶段与 orb 同一事务写入
    snapshot_id      TEXT,                                -- kind = snapshot：受理时生成、先落库再入队
    target_provider  TEXT    NOT NULL,                    -- provider id
    target_type      TEXT    NOT NULL,
    requested_by     TEXT    NOT NULL,                    -- owner | assistant
    error_code       TEXT,
    error            TEXT,
    retain_until     INTEGER,                             -- done 后旧 orb 保留到此刻（毫秒）；NULL = 不保留
    from_released_at INTEGER,                             -- 旧 orb 已交给 DeleteUnused 的时刻
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    finished_at      INTEGER
);
-- 同一台 orb 同时至多一个未结束的搬迁（作为来源或目标）
CREATE UNIQUE INDEX swap_ops_active_from ON swap_ops (from_orb_id) WHERE finished_at IS NULL;
CREATE UNIQUE INDEX swap_ops_active_to   ON swap_ops (to_orb_id)   WHERE finished_at IS NULL AND to_orb_id IS NOT NULL;
CREATE INDEX swap_ops_retain ON swap_ops (retain_until) WHERE stage = 'done' AND from_released_at IS NULL;

-- 受理时这台 orb 上的线程（改绑的对象；也是旧 orb 重连豁免的依据）
CREATE TABLE swap_op_threads (
    op_id     TEXT NOT NULL REFERENCES swap_ops (id) ON DELETE CASCADE,
    thread_id TEXT NOT NULL,                              -- 不加外键：线程删除后保留，豁免照样成立
    PRIMARY KEY (op_id, thread_id)
);
CREATE INDEX swap_op_threads_thread ON swap_op_threads (thread_id);

-- 暂持输入（热换期间、M39 恢复期间）：startup_frames 里的 prompt 只有在主会话消息数 > startup_after 时才视为已送达
ALTER TABLE threads ADD COLUMN startup_after INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE threads DROP COLUMN startup_after;
DROP TABLE swap_op_threads;
DROP TABLE swap_ops;
```

选独立表而不是 `orbs.swap_op` 列或 `threads` 列的理由：
- 搬迁是 orb 级操作，涉及两台 orb；放在来源 orb 行上，目标 orb 无从知道自己是「未绑定的搬迁目标」（空闲评估、恢复都要用）；放在线程行上要在 N 行之间保持一致。
- 完成后行要保留：回滚窗口、旧 orb 重连豁免都靠它；M39 的 `restore` 来源 orb 已删除，也需要独立的行。
- 部分唯一索引把「一台 orb 同时一个搬迁」交给数据库保证，受理与并发受理串行。

查询文件 `internal/store/queries/swap_ops.sql`（`make gen` 生成）：`CreateSwapOp`、`AddSwapOpThread`、`GetSwapOp`、`GetActiveSwapOpByOrb(orb)`（来源或目标）、`ListUnfinishedSwapOps`、`SetSwapOpStage`、`SetSwapOpToOrb`、`FinishSwapOp`、`ListSwapOpThreads`、`ThreadSwappedAway(orb, thread)`（`EXISTS` 该线程属于一条 `stage = 'done'`、`from_orb_id = orb` 的搬迁）、`ListExpiredRetainedOrbs(now)`、`MarkFromReleased`、`ListSwapOrbIDsActive`（空闲评估跳过用）、`RebindThreadsCAS`：

```sql
-- name: RebindThreadsCAS :execrows
UPDATE threads SET orb_id = CAST(@to_orb AS TEXT), updated_at = @updated_at
WHERE orb_id = CAST(@from_orb AS TEXT);
```

`SetThreadStartupFrames` 增加 `startup_after` 参数（新查询 `SetThreadStartupHold`），旧查询保持原签名以免改动建线程路径。

### 2. 控制面：受理

新文件 `internal/threads/swap.go`，热换归线程服务（改绑、暂持、静止闸门都在这里），orb 侧只加最小钩子。

```go
type SwapRequest struct {
    OrbID       string
    Type        string // 必填
    Provider    string // 可选；M37 只接受空或与来源相同
    RequestedBy string // owner | assistant
}
func (s *Service) SwapOrb(ctx context.Context, r SwapRequest) (apigen.OrbSwap, error)
func (s *Service) CancelSwap(ctx context.Context, orbID string) (apigen.OrbSwap, error)
func (s *Service) RollbackSwap(ctx context.Context, orbID string, by string) (apigen.OrbSwap, error)
func (s *Service) SwapOf(ctx context.Context, orbID string) (*apigen.OrbSwap, error) // Orb.swap 的数据源
```

受理校验（失败码见第 5 节），全部通过后在**一个事务**里：插 `swap_ops`（`stage = quiesce`、`snapshot_id = ids.Snapshot()`、`target_provider = 来源 provider`）、按 `ListThreadsByOrb` 插 `swap_op_threads`、复核来源 orb 不在 `deleting / deleted`（同 `checkOrbTx`）。然后后台 `runSwap`。

- 来源必须是普通 orb：拒绝 `IsRunner`、`Box != 0`、`Computer != 0`、`Coordinator`、`IsSandbox`、`PoolState != nil`、`state ∈ {deleting, deleted, requested}`。
- 至少一个线程，且全部 `kind = work`。
- 线程有未完成的 `fork_op` → 拒绝（fork copy 正在以这台 orb 为源拍快照）。
- `Type` 存在于来源 provider 的 `orbTypes` 且不等于当前类型。
- provider 已停用 / 离线 → `orb_create_failed` 照常在建 orb 时报，不提前判。

搬迁期间（`GetActiveSwapOpByOrb` 命中）的互斥：
- `Fork`（share 与 copy）、建线程 `executor.kind = orb` 指向来源、`SetOrbProfile`、`orbs.Pause/Delete` 的 REST 入口 → 409 `orb_swapping`。删除线程不拦（CAS 能处理）；删除 orb 不拦会让改绑落空，所以拦。
- `EvaluateIdle` 跳过来源与目标（`ListSwapOrbIDsActive`），避免在途搬迁被冻结。

### 3. 控制面：状态机 `runSwap`

每推进一步先写 `stage` 再做下一步；`ctx` 取消（控制面关闭）时保留阶段返回，重启由 `recoverSwaps`（`Service.Run` 启动时，与 `recoverForks` 并列）按 `ListUnfinishedSwapOps` 续作。单飞：`s.swapRunning map[opID]bool`。

1. **`quiesce`**（可取消）
   - 暂持：搬迁期间到达的消息类命令（`prompt`、`follow_up`、`abort_and_prompt` 及带附件的同类）与自动化投递（`Deliver`）不下发到 agent，而是 `holdLocked(t, frame, p)`：追加进 `threads.startup_frames`；该列为空时同时写 `startup_after = CountThreadMessageEntries`；内存里把 `pendingCmd`（应答回调、投递标签、来源）挂在 `t.swapHeld`。`steer`、`abort`、只读查询照常放行（`steer` 只作用于当前回合，`abort` 能让静止来得更快）。其余改变 agent 状态的命令 → 409 `orb_swapping`。
   - 等静止：每 2 秒调 `TryQuiesce(from, commit)`，`commit` 里把阶段写成 `snapshot` 并返回 true。闸门要求的 `len(t.queue)==0` 不受暂持影响，因为暂持的帧不进 `t.queue`。
   - 超过 `swap.quiesce_timeout` → `failed(quiesce_timeout)`。
   - 来源已 `frozen` / `stopped`：线程本就静止，直接进入下一步，不唤醒。
2. **`snapshot`**：`orbs.Snapshot(from, snapshot_id)`。Docker sysbox 会停机再启动、Firecracker 运行中会短暂 fsfreeze；快照后轮换令牌，旧 orbd 自行重连（现有行为）。失败 → `failed(snapshot_failed)`。
3. **`create_orb`**：先 `FindUnboundSnapshotOrb(snapshot_id)` 复用；否则 `orbs.Create(CreateParams{SnapshotOf: from, SnapshotID: snapshot_id, Type: target_type, ProjectID: 来源项目, GithubIdentity: 来源, Automation: 来源, SwapOp: op.ID})`。
   - `CreateParams.SwapOp`（新字段）：`insertOrb` 在建 orb 的同一事务里 `SetSwapOpToOrb`，同 M35 `StartProjectPrebuild` 的写法（`orbs/service.go:~965-972`），崩溃不会留下没人跟踪的目标 orb。
   - 不带 `BrowserProfileID`（租约在改绑时移交，第 6 步）。
   - 等目标 orb `ready`（订阅 orb 事件 + 周期复查）。目标 orb 盘上有 `~/.oryn/setup.done`，只跑 resume；登记表 `orbId` 不符被忽略，不会报上任何线程。目标 `failed` → `failed(create_failed)`。
4. **`probe`**：对目标 orb 调 ctl `swap.probe`（第 4 节），参数为每个线程的会话目录与控制面游标（`entries.cursors` 同源数据）。任何线程不通过 → `failed(probe_failed)`，`error` 记线程 id 与原因。超时 `swap.probe_timeout`。
5. **改绑前收尾**：对来源 orb 上每个线程，有 link 时发 `agent.stop`（同 `deleteThread`，`threads.go:857-863`）。
6. **`rebind`**：`desktop.HandOver(ctx, from, to, inTx)`（第 6 节）里执行 `inTx`：
   - `ListThreadsByOrb(from)` 必须是 `swap_op_threads` 的子集（有新挂上的线程 → 回滚事务、`failed(threads_changed)`）；
   - `RebindThreadsCAS(from, to)` 返回行数必须等于上一步的行数；
   - 复制未过期的 `portal_shares` 行到 `to`（同端口、同 `expires_at`）；
   - `SetSwapOpStage(done)`、`finished_at = now`、`retain_until = now + swap.retain_old`（为 0 时立即可回收）。
   - 提交后：对每个线程取锁，`t.orbID = to`、`t.agent = nil`、`setAgentStatusLocked(None)`、`resetLiveLocked`、`broadcastLiveResetLocked`、`publish`（照 `service.go:998-1008`）；有 `t.swapHeld` 时按原顺序 `queueStartupLocked` 并保留应答回调；之后 `scheduleStart`。
7. **旧 orb**：`orbs.Pause(from, freeze)`。`retainSweep`（挂在 `Service.Run` 的 30 秒周期）对 `ListExpiredRetainedOrbs` 调 `orbs.DeleteUnused(from, "")`，然后 `MarkFromReleased`。冻结超过 `stop_after_frozen` 照常停机（现有规则，旧 orb 已无线程，不影响）。

失败处理 `failSwap(op, code, err)`：
- `to_orb_id` 非空 → `orbs.DeleteUnused(to, "")`（目标没有线程，必删；快照随它释放）；目标还没建出来、快照已拍 → 交给 `Create` 的失败释放或单独 `releaseSnapshot`。
- 暂持的帧按原顺序放回来源 orb：内存里的 `t.swapHeld` 进 `t.queue`；重启后经 `pendingStartup` 进队列。
- `stage = failed`，写 `error_code / error / finished_at`；线程**不进 error**（它们仍在旧 orb 上，可继续用），在线程上推一条 notice（复用 `broadcastNotice` 一类的现有通道 [待核]）。
- 来源 orb 任何时候都不删。

`CancelSwap`：只在 `stage = quiesce` 时接受（条件更新 `WHERE stage = 'quiesce'`，0 行 → 409 `swap_not_cancellable`），然后按失败处理的暂持归还逻辑，`stage = cancelled`。

`RollbackSwap(orbID)`：`orbID` 是搬迁的**目标**，且存在 `stage = done`、`to_orb_id = orbID`、`from_released_at IS NULL`、`retain_until > now` 的行。新建 `kind = rollback` 的行：`from = 当前 orb`，`to = 保留的旧 orb`，`snapshot_id` 为空。阶段：`quiesce` → `create_orb`（对旧 orb `orbs.Wake`，不新建）→ `probe` → `rebind` → `done`，`retain_until = now`（被回滚掉的 orb 立即回收）。回滚会丢掉换 orb 之后在新 orb 上产生的磁盘改动（会话目录同样回到旧盘的版本），对话框必须写明；控制面转录 `entries` 不回退，探测按旧盘的会话文件长度与游标比较，旧盘短于游标 → `probe_failed`，所以**换完之后在新 orb 上有过新回合的，回滚会被探测拒绝**。这是有意的：不允许转录与盘上会话分叉。

`pendingStartup` 规则改为：含 prompt 且 `CountThreadMessageEntries > startup_after` 时视为已送达。建线程路径 `startup_after = 0`，行为不变。暂持的多条 prompt 每条得到应答后，把已送达的前缀从 `startup_frames` 移除并把 `startup_after` 更新为当时的消息数（新 helper `advanceHeldLocked`），重启后不会重复下发前面的、也不会丢后面的。

### 4. orbd 与归属校验

**ctl `swap.probe`**（`internal/orbdrt/swapprobe.go`，新特性位 `swap-probe` 加进 `runtime.go:959` 的列表）：

```
LinkCtlSwapProbeParams  { threads: [{ threadId, sessionDir, cursors: [{file, offset}] }] }
LinkCtlSwapProbeResult  { threads: [{ threadId, ok, reason?, sessionFile? }] }
```

对每个线程：
1. 每个游标文件存在、大小 ≥ `offset`，且 `offset > 0` 时第 `offset-1` 字节是 `\n`（游标落在整行边界）。
2. 把会话目录复制到 `~/.oryn/tmp/swap-probe/<threadId>`（`fsCopyTree` 同一实现，`orbdrt/fsops.go`），用与 `agentStart` 相同的 omp 启动参数在该副本上拉起一个**不登记、不转发帧**的进程，发 `open_session{sessionDir: 副本}` 与 `get_state`，要求两者成功且 `basename(sessionFile)` 等于游标里最新的主会话文件；随后杀进程、删副本。
3. 用副本而不是原目录，探测不会往真实会话里写任何东西。

这就是已定决策里「在新 orb 启动 agent 并验证会话能续上」的落法：真正的 `agent.start` 要等改绑之后才能发（之前目标 orb 不是线程的所属 orb，`ownThread` 会拒绝它的帧）。改绑后 `startAgent` 失败按现有 `markFailed` 处理；此时旧 orb 仍在保留期内，可回滚。

**旧 orb 重连**（已定决策 5）——两层都做：
- **豁免**：`ownThread` 在 `owner != orbID` 时先查 `ThreadSwappedAway(orbID, threadID)`，命中 → 回 `foreign_thread`，orbd `dropThread`（移出登记表、停 agent、不删会话目录）。不再 `Kick`。替换掉不生效的 `snapshotOf` 分支：删除 `snapshotOf` 函数与其调用，注释改写为搬迁豁免。fork copy 的源线程从不出现在目标 orb 登记表里（登记表 `orbId` 不符即忽略），不依赖这条分支。
- **主动清理**：第 3 节第 5 步的 `agent.stop` 让旧 orb 在冻结前停掉进程；登记表的清理交给下一次重连时的豁免。不新增「强制移出登记表」的 ctl，避免旧 orb 离线时无法送达而需要另一套补偿。
- 回滚时被换回的旧 orb 已 `dropThread` 过这些线程，改绑后 `agent.start` 重新登记，会话目录仍在原处。

### 5. API

路径选 **orb 级** `/api/v1/orbs/{id}/swap`，不用 `/threads/{id}/swap-orb`：
- 操作对象是整台 orb 及其全部线程，CAS 的条件就是 orb id；
- 助手的 `guardOrb`（`apipolicy.go`）已排除协调宿主、电脑、box、池 orb，线程路径要另写一套；
- 前端在线程页本就有 `Thread.orbId`。

`schema/openapi.yaml`：

| 方法与路径 | operationId | 请求 | 响应 |
|---|---|---|---|
| `POST /api/v1/orbs/{id}/swap` | `swapOrb` | `OrbSwapRequest{type, provider?}` | 202 `OrbSwap` |
| `DELETE /api/v1/orbs/{id}/swap` | `cancelOrbSwap` | — | 200 `OrbSwap` |
| `POST /api/v1/orbs/{id}/swap/rollback` | `rollbackOrbSwap` | — | 202 `OrbSwap` |

- `OrbSwap{id, kind: snapshot|rollback, stage, fromOrbId, toOrbId?, targetProvider, targetType, threadIds[], cancellable, errorCode?, error?, createdAt, updatedAt, finishedAt?, retainUntil?}`。`kind` 与 `stage` 写成带描述的 `string` 枚举，M39 追加值。
- `Orb.swap?: OrbSwap`：该 orb 作为来源或目标的未结束搬迁；`Orb.rollback?: {fromOrbId, until}`：该 orb 是一次已完成热换的目标、旧 orb 仍保留。`OrbSnapshotKind` 增加 `swap`。
- 错误码：`orb_swapping` 409、`swap_unsupported` 400（特殊 orb、非 work 线程、无线程）、`swap_cross_provider` 400（`provider` 与来源不同；M39 移除）、`swap_same_type` 400、`swap_fork_pending` 409、`swap_not_cancellable` 409、`swap_no_rollback` 409；在 `internal/api` 的错误码映射表登记（`internal/api/threads.go:25` 一带）。
- 进度推送：每次阶段变化 `s.out().Orb(...)` 推来源与目标两台 orb，前端已订阅 orb 变化。
- 助手分级（`apipolicy.go` orbs 域，全部 `guardOrb`）：`swapOrb` → `opConfirm`（会重启服务、关公开分享以外的会话状态，属后果性操作）；`cancelOrbSwap` → `opWrite`；`rollbackOrbSwap` → `opConfirm`。`apipolicy_test.go:87` 的计数在落地时的基础上 write +1、confirm +2。

### 6. Profile、身份与 orb 级状态

- **Profile 移交**：`internal/desktop` 新增

  ```go
  // HandOver 把 from 的 Profile 绑定与独占租约移交给 to：两台 orb 按 id 顺序加 orbLocks；from 独占持有时先关闭式保存；
  // 然后一个事务里 ReleaseBrowserProfileByOrb(from) → AcquireBrowserProfile(to) → UpsertOrbDesktopProfile(to, 原模式) → inTx(q)。
  // 事务失败：按原绑定重新装载 from；成功：syncLocked(to) 装载。from 没有绑定时只执行 inTx。
  func (s *Service) HandOver(ctx context.Context, from, to string, inTx func(q *db.Queries) error) error
  ```

  `threads.Service` 依赖的 Profile 接口（现有 `s.profiles`，`threads.go:213-219`）加这个方法；未配置桌面时直接执行 `inTx`。顺序满足「先释放、再取得」，且与改绑同一事务：要么线程和租约一起过去，要么都不动。只读绑定原样复制模式，不涉及租约。
- **GitHub 身份与全自动标记**：沿用来源 orb（同 `durable.go:272-277`）。
- **受管服务**：`.oryn/services.yaml` 在仓库里，随快照到新盘；新 orb 就绪后 Oryn 按现有规则拉起服务。运行中进程的内存状态、未持久化的数据会丢。
- **portal**：主机名按线程短码解析到线程当前的 orb，地址不变；改绑后指向新 orb 的同一端口。公开分享在改绑事务里复制到新 orb，旧 orb 删除时 `dropPortalState` 清它自己的行。
- **桌面**：Chromium 会被关闭（关闭式保存）后在新 orb 重新装载 Profile；`~/recordings` 等盘上文件随快照保留。
- **对话框文案**必须列出：一起搬的线程（含已归档、fork share 出的）；服务会重启、进程状态丢失；浏览器会重开；回滚窗口与回滚会丢掉新 orb 上的改动。

### 7. 配置

`orynd.yaml`（`internal/config/config.go` 新增 `Swap` 段并校验）：

```yaml
swap:
  retain_old: "24h"        # 热换完成后旧 orb 保留多久供回滚；0 = 完成即回收（此时没有回滚）
  quiesce_timeout: "2h"    # 等待全部线程静止的上限；0 = 不限（可随时取消）
  probe_timeout: "5m"      # swap.probe 的总时限；须为正
```

不进运维参数覆盖层（`opsconf`）：都是很少调整的安全边界。同步 `internal/coord/userdocs/reference/config/orynd-yaml.md` 的生成源。

### 8. 前端

- 菜单：`useThreadActions`（`ThreadHeader.tsx:360`）在 fork 项后加「更换 Orb…」，`uiStore.open({kind: "swapOrb"})`；`state/ui.ts` 加 `{ kind: "swapOrb" }`。线程无 orb、orb 是 runner / box / 电脑、或 `Orb.swap` 存在时禁用并给出原因。紧凑页头与手机菜单共用 `useThreadActions`，无需另改。
- 对话框 `SwapOrbDialog`（`Dialogs.tsx`，仿 `ForkDialog`，在 `:1880` 一带的 switch 登记）：
  - 当前规格与可选类型（`useProviders` 的 `orbTypes`，只列同 provider，标出核数 / 内存）；
  - 会一起搬的线程：`Orb.threadIds`，标题取线程索引，已归档的带标记；
  - 第 6 节的影响清单；
  - 提交后关闭，进度在信息面板显示。
- 信息面板 `OrbSection`（`InfoPanel.tsx:451`）：
  - 规格行旁加「更换…」入口；
  - `Orb.swap` 存在时显示阶段（等待回合结束 / 拍快照 / 准备新 orb / 验证 / 切换）与「取消」（仅 `cancellable`）；
  - `Orb.rollback` 存在时显示「已从旧规格换来，<时间> 前可回滚」与「回滚…」（确认框写明丢失新 orb 上的改动）；
  - 失败显示 `errorCode` 对应文案。
- 输入框：`Orb.swap.stage = quiesce` 及之后，发送的消息显示「搬迁完成后发送」的排队态（复用现有排队消息样式 [待核]）。
- i18n：`web/src/i18n/locales/{zh-CN,en}.json` 新增 `orbSwap.*`。`web/src/mock/server.ts` 补三个接口的 mock。

### 9. CLI

`cmd/oryn/orb.go`：
- `oryn orb swap <orb-id> --type <类型>` → `POST /swap`，打印 `OrbSwap`；
- `oryn orb swap cancel <orb-id>` → `DELETE /swap`；
- `oryn orb swap rollback <orb-id>` → `POST /swap/rollback`。

### 10. 文档

- `docs/features.md`「orb 跟随线程」一节：热换、保留与回滚。
- `docs/protocol.md`：三个接口、`OrbSwap`、`Orb.swap / rollback`、ctl `swap.probe`、`swap_ops` 两张表、`foreign_thread` 的新豁免、`startup_after` 语义。
- `docs/deploy.md`：`swap` 配置段。
- `internal/coord/userdocs/guide/environments/lifecycle.md`：更换 Orb 的用户说明。
- `internal/coord/userdocs/reference/config/orynd-yaml.md`。

## 步骤（每步单独提交，带测试）

1. **S1 技术验证（不改产品代码，只加真机测试）**
   - 新增 `internal/providerrt/swap_real_test.go`，沿用现有真机门控（`ORYN_TEST_DOCKER=1`，`docker_real_test.go:21-27`；Firecracker 用 `firecracker_real_test.go` 同一门控 [待核]）：
     - V1 Docker（runc 与 sysbox 各一）：建 orb、在 `$HOME` 写入标记文件与 `~/.oryn/threads/x/s.jsonl` → 分别在 running / paused / stopped（`docker stop`）三种状态下 `snapshot` → 以**另一种类型**（不同 `--cpus` / `--memory`，以及 runc ↔ sysbox）从快照 `spawn` → `docker inspect` 核对 `NanoCpus` / `Memory`，`docker exec` 读回标记文件与会话文件字节一致。
     - V2 Firecracker：同上三种状态（running / Paused / 已停机），换一个 CPU / 内存不同的类型 spawn；核对 `vm.json` 的 `CPUs / MemMB` 与 guest 内 `nproc` / `/proc/meminfo`；核对可写盘大小仍等于快照盘大小。
   - 本地执行：有 Docker 的机器 `ORYN_TEST_DOCKER=1 go test ./internal/providerrt/ -run 'TestSwapReal' -v`；有 KVM 的 Firecracker 宿主按 `docs/deploy.md` 的 firecracker 节准备 rootfs 后跑同一命令。这台开发 orb 没有 Docker 守护进程，S1 须在部署宿主上执行。
   - 结论对后续的影响（写进本文「已定决策」后面的一段验证记录再继续）：
     - 停机 orb 能拍完整快照 → `quiesce` 不唤醒已停机的来源（现方案）。不能 → `quiesce` 前对 `stopped` 来源先 `Wake`，并把唤醒计入超时。
     - 从快照建 orb 能换 CPU / 内存 → 现方案。某驱动不能 → 该驱动的 provider 在受理时返回 `swap_unsupported`，对话框不列它。
     - 磁盘大小：Firecracker 盘大小是 provider 级 `disk_gb`、不随类型变（读代码结论）；V2 确认后，对话框不展示「磁盘」一项，`非目标` 保持「不支持扩盘」。
     - runc ↔ sysbox 换类型若 V1 失败 → 受理时拒绝跨运行时的类型。
   - 验收：两组测试在对应宿主上通过，或失败项已按上面的分支改写本文。`go vet ./...` 干净。
2. **S2 迁移与查询**：`0092_swap_ops.sql`、`queries/swap_ops.sql`、`SetThreadStartupHold`；`make gen`。
   验收：`go test ./internal/store/...` 通过；`make check-gen` 干净；迁移 up / down / up 在测试库上往返通过（`internal/store` 现有迁移测试 [待核]）。
3. **S3 暂持输入与 `startup_after`**：`holdLocked`、`advanceHeldLocked`、`pendingStartup` 新规则；搬迁期间的命令分类（暂持 / 放行 / `orb_swapping`）。
   验收：`go test ./internal/threads/ -run 'TestSwapHold|TestPendingStartup'`：
   - 暂持 3 条 prompt 后重启服务，3 条按序下发一次；
   - 第 1 条已应答后重启，只下发后 2 条；
   - `steer` 与 `abort` 在暂持期间直达 agent；`bash` 返回 `orb_swapping`；
   - 建线程首条 prompt 的既有测试（`durable` 相关）原样通过。
4. **S4 归属豁免**：`ownThread` 改用 `ThreadSwappedAway`，删除 `snapshotOf`。
   验收：`own_test.go` 新增：已完成搬迁的来源 orb 报上该线程 → `foreign_thread`、不 `Kick`；无关 orb 报上 → 仍 `forbidden` 并 `Kick`；线程已删除 → `foreign_thread`（原行为）。
5. **S5 orbd `swap.probe`**：ctl 方法、特性位、`LinkCtlSwapProbe*` 类型进 openapi（`make gen`）。
   验收：`go test ./internal/orbdrt/ -run TestSwapProbe`：文件缺失、短于游标、游标不在行边界、omp 打开失败（fakeomp 返回错误）各自 `ok=false` 且原因正确；成功时副本目录被删除、原会话目录字节不变、登记表不变。
6. **S6 状态机**：`swap.go`（受理、`runSwap`、`failSwap`、`CancelSwap`、`RollbackSwap`、`recoverSwaps`、`retainSweep`）、`CreateParams.SwapOp`、`desktop.HandOver`、`EvaluateIdle` 跳过、互斥检查、`Swap` 配置与校验。
   验收：`go test ./internal/threads/ -run TestSwap ./internal/orbs/ -run TestSwap ./internal/desktop/ -run TestHandOver ./internal/config/`，用 `threadstest` harness 覆盖：
   - 正常路径：两线程（一个已归档）一起改绑；`RebindThreadsCAS` 行数 = 2；旧 orb 被 `Pause(freeze)`，`retain_until` 到期后被 `DeleteUnused`；
   - 每个阶段注入失败（快照、建 orb、目标 failed、探测失败、改绑时多出一个线程）：目标 orb 被删、线程 `orb_id` 不变、暂持消息回到旧 orb 并下发、来源 orb 从未进入 `deleting`；
   - 每个阶段之后「重启」（新建 Service 读同一库）能续作到 `done`，且不建第二台目标 orb；
   - `quiesce` 中取消成功，`snapshot` 后取消得 `swap_not_cancellable`；
   - `quiesce_timeout` 触发 `failed(quiesce_timeout)`；
   - Profile 独占时：改绑后租约在新 orb、旧 orb 无租约；注入改绑事务失败时租约仍在旧 orb 并已重新装载；
   - 公开分享复制到新 orb；
   - 回滚：保留期内回滚成功、旧 orb 重新持有线程；换后新 orb 上有新回合时回滚得 `probe_failed`；
   - 来源是 runner / box / 电脑 / 协调 / 沙箱 / 池 orb 时受理返回 `swap_unsupported`；
   - 未知 `kind` 的行被 `recoverSwaps` 跳过且不被修改。
7. **S7 API、助手、CLI**：openapi 三个操作与 schema，`make gen`；`internal/api` 处理器与错误码映射；`apipolicy.go` 分级与 `apipolicy_test.go` 计数；CLI 三个子命令。
   验收：`make lint-spec`、`make check-gen` 通过；`go test ./internal/api/ -run TestSwap ./internal/coord/ -run TestAPIPolicy ./cmd/oryn/ -run TestOrbSwap` 通过。
8. **S8 前端与文档**：菜单、对话框、信息面板、排队态、i18n、mock；第 10 节文档。
   验收：`web` 下 `bun run check`、`bun run test` 通过；新增 vitest：菜单在 runner / box / 搬迁中禁用；对话框列出含归档线程的全部线程；信息面板按 `stage` 显示取消按钮；回滚入口只在 `Orb.rollback` 存在时出现。

全部完成后跑一次 `go test ./internal/threads/ ./internal/orbs/ ./internal/desktop/ ./internal/orbdrt/ ./internal/api/ ./internal/coord/` 与 `go vet ./...`。

## 风险

- **R1 回合边界而非工具调用边界**：长回合会让搬迁等很久，期间新消息被暂持。缓解：对话框与信息面板显示「等待 N 个线程当前回合结束」，可随时取消、可 `abort`；`quiesce_timeout` 兜底。真正的工具边界暂持见 D2。
- **R2 sysbox 快照会停机重启来源容器**（`docker.go:400-414`），运行中的服务会被重启一次；Firecracker 运行中快照有短暂 fsfreeze。失败时线程留在旧 orb，但旧 orb 已经历过一次重启。
- **R3 双份磁盘**：保留期内旧 orb 与新 orb 各占一份盘，Firecracker 的快照盘还要随新 orb 存活到它删除（现有 fork copy 同样如此）。`retain_old` 可调为 0。
- **R4 Profile 关闭式保存失败**：沿用 `SetOrbProfile` 的处理（记录并继续），最近一次保存之后的浏览器状态可能丢失。
- **R5 探测与真实启动的差距**：探测在副本上打开会话，真实 `agent.start` 仍可能因环境原因失败（例如新类型内存不足）。此时线程已在新 orb，`markFailed` 可见；保留期内可回滚。
- **R6 删除 `snapshotOf` 分支**：读代码判断它从未生效；若有未覆盖的路径依赖它，S4 的测试与 `own_test.go` 现有用例会暴露。
- **R7 公开分享复制**：分享是主人对某个端口的限时授权，复制到新 orb 保持了原意；若 S1 之后发现新 orb 上服务端口变了（`services.yaml` 未固定端口），分享会指向错误的服务。`services.yaml` 的端口由仓库固定 [待核]。

## 非目标

- 跨 provider 热换、导出导入、闲置回收与恢复（M39）。
- 扩大或缩小磁盘（Firecracker 盘大小是 provider 级，S1 只确认不变）。
- 只搬一台 orb 上的部分线程（工作区会分叉）。
- 工具调用边界的暂持（D2）、agent 自助换 orb（D1）。
- runner、box、助手的电脑、协调 orb、沙箱、池 / 预构建 orb 的热换。
- 保留运行中进程或内存状态（不做 VM 内存快照迁移）。

## 实施记录

### S1 技术验证

- 新增 `internal/providerrt/swap_real_test.go`：`TestSwapRealDocker`（门控 `ORYN_TEST_DOCKER=1` + `oryn-orb:dev`，sysbox 未登记时只跑 runc ↔ runc）与 `TestSwapRealFirecracker`（门控同 `newFCReal`：`ORYN_TEST_FIRECRACKER=1`、root、产物齐全）。
- 与计划的出入：Firecracker VM 的元数据文件实际是 `vms/<orb>/meta.json`（计划写的 `vm.json`），测试读它的 `cpus / memMB`；guest 内的 `nproc` / `MemTotal` 与文件摘要由 setup / resume 脚本写到串口，测试从 `console.log` 解析（`setup.run` 不回传脚本输出）；`newFCReal` 的 `limits.max_vms = 1`，所以快照后先删来源再起目标。
- 本机无法执行，结论见「S1 验证记录」。

### S2 迁移与查询

- `0091_swap_ops.sql` 与计划第 1 节一致；`queries/swap_ops.sql` 含计划列出的全部查询，`SetThreadStartupHold` 放在 `thread_durability.sql`（与 `SetThreadStartupFrames` 并列）。
- 与计划的出入（S6 照此调用）：
  - `SetSwapOpStage(id, from_stage, stage)` 与 `FinishSwapOp(id, from_stage, stage, error_code?, error?, retain_until?)` 都带「期望的当前阶段」并返回行数（`:execrows`），只改 `finished_at IS NULL` 的行：取消即 `FinishSwapOp(from_stage = 'quiesce', stage = 'cancelled')`，0 行 → `swap_not_cancellable`；恢复循环与并发取消不会互相覆盖，也不会改动未知阶段的行。
  - `SetSwapOpToOrb`、`MarkFromReleased` 也是 `:execrows`；`ListExpiredRetainedOrbs(now)` 返回整行（`retain_until IS NULL` 视为不保留、立即到期），只列 `from_orb_id` 非空的 `done` 行。
  - `ListSwapOpThreads` 只返回 `thread_id`；`ThreadSwappedAway` 返回 `bool`。
- `internal/store/swap_ops_migration_test.go` 覆盖 up / down / up 往返（带数据）、两条部分唯一索引、阶段条件推进、改绑 CAS、豁免判定、保留期到期与级联删除；`store_test.go` 的表清单加两张表。

### S3 暂持输入与 `startup_after`

- 新文件 `internal/threads/swaphold.go`：`CodeOrbSwapping`（`orb_swapping`，API 映射留给 S7）、`swapGateLocked`（在 `t.mu` 内按 `GetActiveSwapOpByOrb` 判定，与 `TryQuiesce` 的提交互斥）、`holdLocked`、`advanceHeldLocked`，以及给 S6 的两个 helper：`releaseHeldLocked`（改绑后放出，调用方随后重算状态并 `scheduleStart`）与 `returnHeldLocked`（失败 / 取消时放回原 orb，必要时唤醒）。暂持的内存部分挂在 `t.swapHeld`（`heldCmd{frame, p}`），Deliver 的 `cancel` 能撤回暂持中的投递。
- 命令分类：只读查询、`steer`、`abort` 放行；`prompt` / `follow_up` / `abort_and_prompt`（含带附件的，`commandWithAttachments` 同样过闸）与 `Deliver` 暂持；其余（含 `bash`、`SetModel` 的 `set_model`）返回 `orb_swapping`。
- **与计划的出入**（共享契约的细化，S6 与 M39 照此使用）：
  - 计划的规则「含 prompt 且消息数 > `startup_after` 即已送达」用全线程的消息数判断单条暂持消息，会丢消息：受理时回合可能仍在写消息；更常见的是 A 得到应答后它的条目才入库，重启时把排在后面、还在上传附件或排在 `t.queue` / 消息槽位里从未下发的 B 当成已送达丢掉。改为**只凭每一帧自己的持久化凭据**判断，`startup_after` 不再参与送达判定（`holdLocked` 仍在列为空时记下暂持开始时的消息数，仅作记录）。
  - `startup_frames` 里的暂持帧带 Oryn 扩展字段（下发前全部删除）：`orynHeld`（`true` = 暂持中、从未下发；`false` = 已放出）、`orynHoldId`（`holdLocked` 分配的唯一 id，内容相同的两条也能区分）、`orynSent{seq, sha}`、`orynAcked`。
  - **写到 agent 流之前**（`dispatchLocked` 调 `pendingCmd.beforeSend` → `markSentLocked`）先持久化 `orynSent`：`seq` 是当时的 `threads.last_seq`（条目锚点），`sha` 是实际下发的 message 文本（含附件块、改稿块）的 sha256。「未送达」后重排、再次下发时凭据重写。
  - **得到应答**（`advanceHeldLocked`）只结算这一帧：有凭据的改记墓碑 `orynAcked`（不再下发，只参与内容对应），没有凭据的（排队失败）直接移除。墓碑在它的条目已入库、且没有仍待应答的带凭据帧的锚点早于该条目时移除（`pruneTombstones`），否则留着，防止后面内容相同的帧把它的条目认成自己的。
  - **重启**（`pendingStartup`）：无标记的首批命令规则不变；已放出且没有 `orynSent` 的一律重发；有 `orynSent` 没应答的，只有 `matchSent` 找到属于它的条目才视为已送达——锚点之后的主会话 user 消息条目（非 stale），文本 sha 相同，且按 `startup_frames` 顺序与带凭据的帧（含墓碑）一一对应；找不到就去掉凭据重发（宁可重复，不丢）。对应上的墓碑移除，对应不上的保留。暂持中的帧一律保留，搬迁未结束时回到 `t.swapHeld`，否则加载时立即放出。
  - 重复只发生在「已写出、应答与条目都还没回来」时重启：omp 可能已在处理或排着它，重发后会执行两次；也包括 omp 改写了正文（如展开斜杠命令）导致文本对不上的情况。
  - 放出（release / return）只把库里的 `orynHeld` 改为 `false`，不再改 `startup_after`。
  - 首批命令得到确认时原来整列清空，现在只移除无标记的帧（`clearStartupBatchLocked`），同列里的暂持帧保留。
  - 已放出的消息若带附件：按受理顺序排在已受理消息之后投递，失败时仍发送并在消息末尾注明（同首条提示词），因此 `startDeliveryLocked` 多了 `front` 参数。
- 测试 `internal/threads/swaphold_test.go`：`TestSwapHold*`（重启后 3 条按序下发一次、第 1 条已应答后只下发后 2 条、命令分类与撤回、附件、应答回调保留；回归：A 应答后条目迟到入库、B 仍在上传附件 / 仍排在 `t.queue` 时重启 B 恰好下发一次且 A 不重发，B 已写出且会话里有它的条目时不重发、没有时重发，两条内容相同时条目一一对应、第二条仍下发）与 `TestPendingStartup*`（暂持帧不受消息数影响、首批命令确认不清暂持帧）；`fixes_test.go` 的首批命令测试原样通过。

### S4 归属豁免

- `ownThread` 在 `owner != orbID` 时查 `ThreadSwappedAway(orbID, threadID)`，命中回 `foreign_thread`（orbd `dropThread`），不 `Kick`；查询出错回 `internal`。删除了不生效的 `snapshotOf` 及其调用，注释改为搬迁豁免，并写明快照派生的新 orb 靠登记表 `orbId` 不符被忽略、不依赖这里。
- `own_test.go` 新增 `TestOwnThreadSwappedAwayIsDroppedNotKicked`：搬迁未完成时来源 orb 仍 `forbidden` 并 `Kick`；完成后来源 orb 报上 → `foreign_thread`、不 `Kick`；无关 orb → `forbidden` 并 `Kick`；线程删除后 → `foreign_thread`。与计划一致。

### S5 orbd `swap.probe`

- 实现：`internal/orbdrt/swapprobe.go`；`runtime.go` 加特性位 `swap-probe`（只由普通 orbd 上报）、ctl 分派（runner 回 `not_supported`，协调宿主与沙箱沿用现有规则回 `unknown_method`）；控制面薄封装 `orbs.Service.SwapProbe(ctx, orbID, threads, timeout)`（`internal/orbs/swapprobe.go`，`FeatureSwapProbe`、`DefaultSwapProbeTimeout = 5m`），只做 link / 特性检查、下发时限并核对结果与参数一一对应，不含状态机。
- 与计划的出入：
  - 参数比第 4 节多两项：`timeoutSeconds`（整次探测时限，缺省 300；封装把 `timeout` 向上取整到秒下发，请求本身多等 30s 让 orbd 收尾）与每线程可选的 `cwd`（同 `agent.start` 的 `cwd`，S6 取 `t.cwd`）。结果多一项 `detail`；`reason` 是枚举 `LinkCtlSwapProbeReason`：`cursor_file_missing`、`cursor_beyond_eof`、`cursor_mid_line`、`copy_failed`、`open_failed`、`session_mismatch`、`timeout`。
  - 「与 `agentStart` 相同的启动参数」落成共用代码：从 `agentStart` 抽出 `agentEnv`（基础环境 + setup 环境 + 登录 shell + Oryn 变量）与 `orbAgentArgs`（rpc-ui、cwd、会话目录、orb 扩展、项目层、记忆覆盖层、桌面覆盖层），`agentStart` 与探测都调用它们（因此改了 Target 之外的 `internal/orbdrt/agent.go`，行为不变）。探测不带只有 `agent.start` 才有的记忆、角色工具 / 提示词、`p.Env` 与浏览器转发前门。
  - 「最新的主会话文件」= 游标中顶层 `*.jsonl` 按名称最大者（同 tailer 的排序）；没有主会话游标（线程还没入库转录）时不比较。会话目录不存在时副本为空目录、omp 照常新建会话，探测仍要求它能起来。会话目录本身是符号链接时复制其指向的目录。
  - 复制用 `fs.copyTree` 的同一实现（`r.copies.do` → `copyTreeStaged`，按目标单飞、暂存后原子发布）；副本在 `~/.oryn/tmp/swap-probe/<线程>`，orbd 启动时整个 `~/.oryn/tmp` 被清空，异常退出也不会长期残留。
  - 探测中 omp 弹出的对话框一律以取消作答（同工具执行器）；同一时刻只受理一个 `swap.probe`，另一个回 `busy`；线程依次探测，到时后剩余线程 `reason=timeout`。
  - 测试：`internal/orbdrt/swapprobe_test.go`（`TestSwapProbe`、`TestSwapProbeEmptyAndInvalid`；omp 打开失败用没有会话头的会话文件触发 fakeomp 的 `open_session` 失败，未改 fakeomp）、`internal/orbs/swapprobe_test.go`（`TestSwapProbeCall`）；`localapi_test.go` 的特性表断言加 `swap-probe`。

### S6 状态机

- 实现：`internal/threads/swap.go`（`SwapOrb`、`CancelSwap`、`RollbackSwap`、`SwapOf`、`RollbackOf`、`runSwap` 各阶段、`failSwap`、`recoverSwaps`、`retainSweep`）；`orbs.CreateParams.SwapOp`（`insertOrb` 同一事务 `SetSwapOpToOrb`，0 行即不建 orb）、`EvaluateIdle` 跳过 `ListSwapOrbIDsActive`、`orbs.Pause / Delete` 返回 `ErrSwapping`；`desktop.Service.HandOver`；`config.Swap`（`retain_old` 24h、`quiesce_timeout` 2h、`probe_timeout` 5m；前两项 0 = 不保留 / 不限、不能为负，`probe_timeout` 须为正）与 `orynd-yaml.md` 的 swap 段；`server.go` 装配。
- 与计划的出入：
  - 线程服务没有 `Service.Run`：恢复与 30 秒保留期回收由新方法 `threads.Service.StartSwaps()` 启动，server 在 `SetHandOver(desktop)` 之后调用（续作可能直接走到改绑，必须先有 Profile 移交）；测试的「重启」同样 `New → SetHandOver → StartSwaps`。
  - Profile 移交没有加进 `Profiles` 接口，而是单独的 `threads.ProfileHandOver`（`SetHandOver`），免得改动 api 包的测试替身；未设置时改绑直接在 `st.Tx` 里执行。
  - `HandOver` 的细化：只有 from 当前确实持有租约时才「关闭式保存 → 释放 → 由 to 取得」；租约已被别的 orb 接管（或无人持有）时只复制绑定，to 装载时按现有规则处理。to 以原模式（独占 / 只读）写绑定，from 的绑定清为「不用」（旧 orb 冻结前的保存钩子不再对已移交的 Profile 报保存失败）；`proxy_override`（含临时直连 `''`）原样复制到 to（契约 8）。成功后 `BindingChanged(to)` 再 `syncLocked(to)`；装载失败只记录（改绑已提交）。
  - 目标 orb 以 `swap_ops.to_orb_id` 为准（与 orb 同一事务写入），`FindUnboundSnapshotOrb` 只作没有 `to_orb_id` 的旧行的回退；`failSwap` 先重读行，阶段中途刚建出的目标同样被 `DeleteUnused`。
  - 新增查询 `GetRetainedSwapOpByTarget(orb)`（`swap_ops.sql`，`make gen`）：回滚与 `Orb.rollback` 的数据源（最近一条 `done`、`to_orb_id = orb`、`from_released_at IS NULL` 的行，调用方比较 `retain_until`）。
  - 回滚：`target_provider / target_type` 取旧 orb 的；回滚改绑事务里对被回滚的那条热换 `MarkFromReleased`（不能再回滚一次，也不再被 `retainSweep` 回收——它的旧 orb 现在又有线程了）；回滚失败时把唤醒的旧 orb 重新 `Pause(freeze)`、不删；`retainSweep` 跳过正参与在途搬迁的旧 orb。
  - 受理的错误码：`type` 为空或不在类型表 → `invalid`（与 S7 约定）；orb 不存在 → `not_found`；`requestedBy` 只接受 `owner` / `assistant`（空 = owner），否则 `invalid`；`CancelSwap` 在没有未结束的搬迁时同样回 `swap_not_cancellable`（S7 约定）。`provider` 接受来源 provider 的名字或 id。
  - `swap_fork_pending` 除了「这台 orb 上的线程有 fork_op」，还包括「某个 fork copy 正以这台 orb 为源、停在 snapshot / create_orb」（子线程此时还没有 orb_id）；`forkCopy` 写 fork_op 的事务里反向复核在途搬迁。
  - 失败原因（`error_code`）：`quiesce_timeout`、`snapshot_failed`、`create_failed`（含建 orb 失败、目标 failed / 被删、回滚唤醒旧 orb 失败）、`probe_failed`、`threads_changed`，另加 `rebind_failed`（改绑事务的其它错误，例如 Profile 在移交时被别的 orb 取得）。
  - 互斥落点：`checkOrbTx`（建线程挂已有 orb、fork share 的子线程，与受理同一把写锁）、`Fork` 入口预检与 `forkCopy` 事务复核、`desktop.SetOrbProfile`（锁内与事务内）、`browserproxy.SetOrbOverride`（事务内）都回 409 `orb_swapping`；`orbs.Pause / Delete` 回 `ErrSwapping`，`internal/api/server_orbs.go` 的 `writeOrbErr` 映射为 409 `orb_swapping`（S6 里加了这一条）。搬迁自己回收目标走 `DeleteUnused`、冻结旧 orb 在 `done` 之后，不受闸门影响。
  - 暂持输入的放回：没有改 `swaphold.go`。`swapEnded`（失败 / 取消）对有 `t.swapHeld` 的线程调 `returnHeldLocked`，另外在来源已冻结 / 停机（`returnHeldLocked` 不唤醒）或线程在搬迁结束后才加载（暂持帧已在 `get` 里放出）且队列有待下发输入时补一次 `wake`。改绑后 `rebound` 按计划重置内存状态、`releaseHeldLocked`，归档线程只在有待下发输入时启动 agent（同 `handleOrbEvent` 的就绪规则）。
  - `OrbSnapshotKind` 是 apigen 枚举，`swap` 值与 `view.go` 的标注留给 S7。不可信标记：M38 尚未引入 `orbs.untrusted`，建目标 orb 处留了注释（契约 10 由 M38 补）；热换只用本 orb 自己的快照，满足契约 11。
  - `orbs.providerTypes` 导出为 `orbs.ProviderTypes`（受理校验目标类型用）。
- 测试：
  - `internal/threads/swap_test.go`（外部测试包，`threadstest` harness + 真实 fakeomp；`export_test.go` 把轮询间隔调到 20ms，并导出 `RetainSweepForTest` 与 `BlockQuiesceForTest`（借只挡冻结闸门的 `cfgSyncs` 计数让线程不静止））：`TestSwapHappyPath`（两线程含归档、CAS 2 行、沿用身份与全自动、只复制未过期分享、旧 orb 冻结、到期后 `DeleteUnused`、新 orb 上续会话、归档线程不启动）、`TestSwapFailures`（快照 / 建 orb / 目标 failed / 探测失败且暂持消息回旧 orb 下发 / 改绑时多出线程）、`TestSwapRestartResumes`（quiesce / snapshot / create_orb / probe / rebind 各阶段重启续作，只一台目标、快照 id 不变）、`TestSwapCancelAndQuiesceTimeout`、`TestSwapRollback`（成功、换后有新回合 → `probe_failed`、无可回滚）、`TestSwapValidationAndExclusion`（六类特殊 orb、requested、无线程、同类型、未知类型、跨 provider、fork 未完成、搬迁中再受理 / fork share / fork copy / 建线程）、`TestSwapRecoverSkipsUnknown`。
  - harness（`threadstest`）：`Create` 记下 `Type`、`GithubIdentity`、`Automation` 并在同一事务写 `SwapOp`；新增 `Pause`、`SwapProbe`（fake orbd 的 `swap.probe` 只核对游标文件存在且不短于游标）、`FailSnapshots`、`FailCreate`、`Fail`、`FailSwapProbe`、`Pauses`。
  - `internal/orbs/swap_test.go`（`TestSwapCreateRecordsTarget`、`TestSwapIdleSkipAndGates`）、`internal/desktop/handover_test.go`（`TestHandOver`：独占移交含契约 8 的 `proxy_override` 与模式断言、只读与临时直连、事务失败租约留在旧 orb 并重新装载、无桌面行；`TestHandOverSetOrbProfileBlockedWhileSwapping`）、`internal/config` 的 `TestSwapConfig`。

### S7 API、助手、CLI（契约部分）

- openapi：`POST /api/v1/orbs/{id}/swap`（`swapOrb`，请求 `OrbSwapRequest{type, provider?}`，202 `OrbSwap`）、`DELETE …/swap`（`cancelOrbSwap`，200）、`POST …/swap/rollback`（`rollbackOrbSwap`，202），tag `orbs`、安全与响应引用同 `pauseOrb`；`make gen` 更新 `internal/apigen` 与 `web/src/api/schema.d.ts`。三个操作暂由 `apigen.Unimplemented` 回 501，处理器等 S6 合入后接线。
- schema：`OrbSwap{id: SwapOpId, kind: OrbSwapKind, stage: OrbSwapStage, fromOrbId, toOrbId?, targetProvider, targetType, threadIds[], cancellable, errorCode?, error?, createdAt, updatedAt, finishedAt?, retainUntil?}`；`Orb.swap?: OrbSwap`、`Orb.rollback?: OrbRollback{fromOrbId, until}`；`OrbSnapshotKind` 加 `swap`；`Error.code` 描述加 M37 一行。
- 与计划的出入：
  - 新增 `SwapOpId`（`^swp_[0-9A-Z]{26}$`，同其它 `xxx_<ULID>` 大写）。`Orb.rollback` 做成命名类型 `OrbRollback`，Go 侧得到 `apigen.OrbRollback`。
  - `OrbSwapKind` / `OrbSwapStage` 带 `x-enum-varnames`（`OrbSwapKindSnapshot`、`OrbSwapStageCreateOrb` 等）：值 `snapshot` 与 `JobOp` 的常量 `Snapshot` 重名，不显式命名时 oapi-codegen 会把 `JobOp` 的全部常量改成 `JobOpSpawn` 等，打断 `providerrt`。M39 追加值时同样要补 varnames。
  - 错误语义（与 S6 对齐）：`type` 不在 provider 的 `orbTypes` 里 → 400 `invalid`（threads 通用码）；没有未结束的搬迁时取消也回 409 `swap_not_cancellable`。
  - 错误码映射登记在 `internal/api/threads.go` 的 `threadErrStatus`：`orb_swapping` 用 S3 的 `threads.CodeOrbSwapping`，其余 6 个用字符串字面量（基线上还没有对应常量；S6 新增 `threads.CodeSwap*` 后接线时改用常量）。`orbs.Pause/Delete` 的 `orbs.ErrSwapping` → 409 `orb_swapping` 由 S6 在 `writeOrbErr` 里加。
- 助手：`apipolicy.go` orbs 域 `cancelOrbSwap` → `opWrite`，`swapOrb`、`rollbackOrbSwap` → `opConfirm`，均 `guardOrb`；计数断言：`apipolicy_test.go` write 91 → 92、confirm 65 → 67，`skill_test.go` 开放操作 300 → 303，`apispec_test.go` 路由 439 → 442。`skilldocs/orbs.md` 加一条用法说明。
- CLI：`oryn orb swap <orb-id> --type <类型> [--provider <id>]`、`oryn orb swap cancel <orb-id>`、`oryn orb swap rollback <orb-id>`（`newOrbSwapCmd(client)`，可注入假服务端），默认逐行打印 `id / kind / stage / from / to / type / provider / threads / cancellable`，有值时加 `retain until`、`error`；`--json` 原样输出响应；缺 `--type` 退出码 2。测试 `cmd/oryn/orb_swap_test.go`（`TestOrbSwap*`）。`userdocs/reference/cli/orb.md` 与 `index.md` 按 `--help` 输出补 swap 三节与输出说明（同 M36 S6 的手改先例，文档站下次导出时需同步）。
- 处理器接线待办（S6 合入后）：实现 `Server.SwapOrb / CancelOrbSwap / RollbackOrbSwap`（解码 `OrbSwapRequest`，`RequestedBy` 按调用方取 owner / assistant，调 `threads.Service` 对应方法，threads 的 `OrbSwap` 转 `apigen.OrbSwap`：空串 `ToOrbID / ErrorCode / Error` 省略，错误走 `writeThreadErr`）；`getOrb` / `listOrbs` / orb 推送填 `Orb.swap`（`SwapOf`）与 `Orb.rollback`（`RollbackOf`）；映射表改用 `threads.CodeSwap*` 常量；补 `go test ./internal/api/ -run TestSwap`。

### S7（处理器接线）

- 处理器：`internal/api/orbswap.go` 实现 `SwapOrb`（202）、`CancelOrbSwap`（200）、`RollbackOrbSwap`（202）。`requestedBy`：主体是全局助手（`auth.KindAssistant`，经 `api.Internal`）时为 `assistant`，其余为 `owner`；响应用 `threads.SwapToAPI`（空串的 `toOrbId / errorCode / error` 省略，`requestedBy` 不对外）；错误走 `writeThreadErr`。`threadErrStatus` 的 6 个字面量换成 `threads.CodeSwap*`。
- `Orb.swap` 语义（主线程定）：未结束的搬迁；没有时，取该 orb 参与的最近一次搬迁，它以该 orb 为来源、`stage = failed`、`finishedAt` 在 1 小时内时给出（之后有更新的搬迁、或超过 1 小时即省略）。openapi 的 `Orb.swap` 描述同步；`OrbSwap.errorCode` 描述补上 S6 加的 `rebind_failed`。
- 数据源：`threads.Service.SwapStates(ctx, orbIDs...)` 一次给出一批 orb 的 `OrbSwapState{Swap, Rollback}`。新增查询（`make gen`）`ListRecentSwapOps(since)`（未结束的、或在 `since` 之后创建 / 结束的行）与 `ListRetainedSwapOps`（`done`、`from_released_at IS NULL` 的行）：两次小集合查询后在内存里按 orb 挑选，只对给出的搬迁读 `swap_op_threads`、只对回滚候选读旧 orb，列表接口没有逐台查询。`SwapOf` 改为同一规则（`SwapStates` 的单台形式）；`RollbackOf` 仍走 `GetRetainedSwapOpByTarget`，与批量路径共用 `rollbackOK`（快照热换、未过保留期、旧 orb 未删除）。`threads.ApplySwapState` 把结果填进 `apigen.Orb`。
- 填充点：`getOrb`（含 pause / resume / delete 的响应）、`listOrbs`（先按 `state` 过滤再批量读）与实时推送（`threads.orbAPI`，`handleOrbEvent` 与 `publishOrbs` 都经它）。助手的电脑（`coord.OrbMachines`，直接 `orbs.View`）不填：电脑不能热换。
- 推送核对：受理、每次阶段推进（`advanceSwap`）、建出目标、取消、失败、改绑完成、保留期回收都 `publishOrbs(来源, 目标)`；改绑完成的推送在事务提交与 `rebound` 之后，目标的 `threadIds` 已是改绑后的线程，无需补。`TestSwapHappyPath` 加推送断言（两台都推阶段、改绑后来源无 `swap` 与线程、目标带 `rollback` 与两个线程）。
- `OrbSnapshotKind = swap`：`orbs.View` 在快照不是项目快照时查新增的 `IsSwapSnapshot(snapshot_of)`（`swap_ops.snapshot_id` 命中），否则仍为 `fork`。
- 确认卡：摘要机制是通用的（标题、路径、打码后的参数），但看不出后果；`swapOrb`、`rollbackOrbSwap` 各加一条 `opPolicy.Note`（进确认卡正文与操作文档）：热换会把全部线程（含归档）搬到新类型的 orb、服务重启、进程状态丢失、浏览器重开、旧 orb 保留供回滚；回滚会丢掉这台 orb 盘上自热换以来的改动、之后删除这台 orb、有过新回合时被拒绝。分级与计数不变。
- **改绑窗口的闸门（M37 合入门槛）**：改绑事务提交（搬迁已是 `done`）到 `rebound` 改 `t.orbID` 之间，`HandOver` 还要在新 orb 上装载 Profile；原来 `swapGateLocked` 只看 `GetActiveSwapOpByOrb(t.orbID)`，此时查不到，命令会按旧 orb 路由（发给旧 orb 的 agent 或唤醒旧 orb）。规则：没有活动搬迁时再判定 `rebindPendingLocked`——库里该线程的 `orb_id` 与内存 `t.orbID` 不同、且 `ThreadSwappedAway(t.orbID, t.id)` 为真，就按搬迁中处理（`heldCommands` 暂持，其余回 `orb_swapping`）。必须两者同时成立：回滚完成后线程回到旧 orb，`ThreadSwappedAway` 仍为真，只看它闸门会永远关着。`command`、带附件的命令与自动化投递（`Deliver` 经 `command`）都经这个闸门；`rebound` 拿锁改 `t.orbID` 后照常 `releaseHeldLocked`。
  - 窗口内才从库加载的线程：`orb_id` 已是目标，命令照常在新 orb 上排队 / 下发；`rebound` 原先会对它关 agent、重置状态，可能丢掉新 orb 上的在途应答。改为 `t.orbID` 已是目标时不重置，只在没有 agent、也不在启动时补一次 `scheduleStart`（归档规则同前）。
  - 测试：`TestSwapRebindWindowHolds`（`recHandOver` 支持提交后阻塞）：窗口内 prompt 进了暂持（`startup_frames` 有 `orynHeld`）、`bash` 回 `orb_swapping`、旧 orb 没收到任何 ctl / agent.start、转录里没有这条消息、旧 orb 未冻结；放开后只在新 orb 上下发一次、暂持已放出。`TestSwapRollback/ok` 回滚后在原 orb 上 prompt 正常下发且未被暂持。
- 测试 `internal/api/orbswap_test.go`：`TestSwapAPI`（受理 202 且响应不含 `requestedBy / toOrbId`、完成后来源无 `swap`、目标带 `rollback` 与 `snapshotKind = swap`、列表同样带、回滚 202、取消 200）、`TestSwapAPIErrors`（`invalid`、`swap_same_type`、`swap_cross_provider`、`swap_unsupported` 400，`not_found` 404，`swap_not_cancellable`、`swap_no_rollback`、`swap_fork_pending`、`orb_swapping` 409，以及过了等待静止后取消 409）、`TestSwapOrbView`（搬迁中带 `swap`、失败 1 小时内带 failed 的 `swap`、超过 1 小时或之后有更新的搬迁时不带）、`TestSwapAPIAssistant`（经 `api.Internal` 的热换与回滚记 `requestedBy = assistant`）。环境同时挂 threads（harness）与只读的 `orbs.Service`，不调 `StartSwaps`，直接写进库的搬迁行不被推进。
- 与计划的出入：`threads` 导出 `SwapStates`、`OrbSwapState`、`SwapToAPI`、`ApplySwapState`（计划只写了 `SwapOf / RollbackOf`），因为推送（threads 内）与 REST（api 内）都要转换；`export_test.go` 导出 `NopSink` 给外部测试包记录推送。harness 的 `snapshot_of` 记的是来源 orb（真实服务记快照 id），`TestSwapAPI` 按真实形态改写后再看 `snapshotKind`。

### S8（前端）

- 判定集中在 `web/src/lib/orb-swap.ts`：`swapBlock(orb)`（无 orb、runner、box、电脑、沙箱、协调、池 orb、`deleting / deleted / requested`、搬迁未结束 → 不可换，与受理校验同一口径）、`swapActive`（`stage` 不在 `done / failed / cancelled` 即未结束，**未知阶段算进行中**）、`swapStageKey` / `swapFailKey`（未知阶段、未知失败码退到通用文案）、`threadOrbNow`（非 hook 版 `useOrbOf`）。`kind` / `stage` 一律按字符串处理，M39 追加值不会崩。
- 菜单：`useThreadActions` 在 fork 后加 `swapOrb` 项（图标 `swap`，原生菜单 `arrow.left.arrow.right`），不可换时置灰并以 `title` 给出原因；`stage = failed` 不置灰。手机菜单按 key 挑选，`CompactThreadHeader` 的分组里补了 `swapOrb`（计划写「无需另改」不成立）。`state/ui.ts` 加 `{ kind: "swapOrb" }`。
- 对话框 `components/thread/SwapOrbDialog.tsx`（独立文件，`Dialogs.tsx` 的 switch 登记）：当前规格；同 provider（按 `Orb.providerId` 匹配 `Provider.id`）的 `orbTypes`，标核数 / 内存与 Docker 徽标，当前类型置灰标「当前」，不展示磁盘；一起搬的线程取 `Orb.threadIds`，标题先查线程索引、缺的再拉归档列表，已归档带标记、本线程带标记；影响清单四条（回合与暂存、服务重启与进程状态、浏览器重开、回滚窗口与丢改动）；请求体只带 `{type}`，成功后关闭。
- 信息面板 orb 块：规格行末「更换…」（可换时）；`SwapNotice` 在故障提示行之后：进行中显示「正在换成 <类型> · <阶段>」（回滚为「正在回滚 · <阶段>」），`cancellable` 时有「取消」；`stage = failed` 显示「更换失败：<原因>」（`title` 带 `error` 原文）与「再试一次…」（重新打开对话框；回滚失败不给，回滚入口仍在）；`Orb.rollback` 存在且没有进行中的搬迁时显示「已从 <旧类型> 换来，<月/日 时:分> 前可回滚」（新增 `formatShortDateTime`，完整时间在悬停提示；旧 orb 不在索引里时写「旧规格」）与「回滚…」，确认框写明丢失新 orb 上的改动、换后有过新回合会被拒绝。
- queries：`useSwapOrb` / `useCancelOrbSwap` / `useRollbackOrbSwap`（mutation 变量带 orb）。应答是 `OrbSwap`，按 `mutateOrb` 同样的推送标记规则并进索引里的 orb（`swap` 换成应答；回滚同时去掉 `rollback`），不必等推送。错误码 `orb_swapping`、`swap_*` 七个进 `FRIENDLY_CODES`，中英文案在 `errors.*`；界面文案在 `orbSwap.*`。
- 输入框暂存态：发送时线程的 orb 搬迁未结束且不是引导（steer），消息走乐观排队项（`OptimisticQueuedMessage.held`，`followUp` 道），排队条标「搬迁完成后发送」（复用排队条样式，`data-queue-held`），不再走「发送中」气泡。命令时限放宽到 3 小时（`SWAP_HOLD_TIMEOUT_MS`）；超时或写出后断线视为服务端已持久化暂存（S3），不放回草稿，乐观项标 settled 等 user 条目落盘清理；「未连接」等真失败仍撤回并放回草稿。斜杠命令里的 prompt、`!` bash 不改（后者由服务端回 `orb_swapping`，走友好文案）。
- mock：三个接口（校验同 orynd：特殊 orb / 无线程 → `swap_unsupported`、未结束 → `orb_swapping`、跨 provider、同类型、未知类型 `invalid`；取消只在 `quiesce`；回滚要求 `Orb.rollback` 未过期）；阶段按 `localStorage["oryn.mock.swap-delay"]`（默认 1500ms，`quiesce` 两倍）推进 `quiesce → snapshot → create_orb → probe → rebind`，`create_orb` 建出目标 orb（`snapshotKind = swap`），完成后线程改绑、旧 orb 冻结、新 orb 带 `rollback{until = +24h}`；回滚唤醒旧 orb、改绑回去、回收被回滚的 orb。搬迁未结束时 `prompt / follow_up / abort_and_prompt` 命令暂不应答，搬完再处理（同 S3 暂持）。夹具：主 orb 上加一个已归档线程；Docker orb 带一条 `probe_failed` 的失败搬迁（演示失败态）。
- 对后端的依赖：`Orb.swap` 在没有未结束搬迁时带最近一次 1 小时内的失败搬迁（主线程已定，处理器接线时实现），否则前端失败态不会出现；阶段变化经 orb 推送到达（来源与目标两台，且目标 orb 的推送带 `threadIds` 才会进线程 store）；暂存的 prompt 在放出、agent 接下后才应答。
- 测试：`components/thread/SwapOrb.test.tsx`（菜单在 runner / box / 搬迁中 / 未知阶段 / 无 orb 时置灰、失败后可用；对话框列出含已归档的全部线程、只列同 provider 类型且当前类型不可选、提交发 `POST …/swap {type:"large"}` 并关闭、应答并进索引；`SwapNotice` 各阶段的取消按钮只在 `quiesce`、未知种类 / 阶段不崩、失败文案与「再试一次…」、未知失败码、回滚入口只在 `Orb.rollback` 存在且无进行中搬迁时出现；排队条暂存态）。`bun run check`、`bun run test` 通过。

### S8（文档）

- 依据：实施记录 S1–S8 与代码（`internal/threads/swap.go`、`swaphold.go`、`internal/orbdrt/swapprobe.go`、`schema/openapi.yaml`、`internal/config` 的 `Swap`、`web/src/i18n/locales/zh-CN.json` 的 `orbSwap.*`），与计划原文不同处以实现为准。
- `docs/features.md`「orb 跟随线程」：新增「更换 Orb（热换）」一段（以 orb 为单位、过程与验证、Profile / 出口覆盖 / 身份 / 公开分享的移交、搬迁期间消息暂存与命令分类、取消、失败、保留与回滚及被拒情形、影响清单、助手与 agent 的权限）。
- `docs/protocol.md`：在 M11a 之后新增「M37：orb 热换」节：三个接口与受理校验、`OrbSwap` / `Orb.swap`（含 1 小时内的失败态）/ `Orb.rollback` / `OrbSnapshotKind = swap`、状态机各阶段（`CreateParams.SwapOp` 同事务写 `to_orb_id`、`HandOver` 移交 Profile 与 `proxy_override`、`rebind_failed`）、`StartSwaps` 与 `SetHandOver` 的装配顺序、互斥落点、暂持输入（命令分类、改绑窗口闸门、`orynHeld` / `orynHoldId` / `orynSent{seq,sha}` / `orynAcked` 的持久化格式与重启恢复规则，`startup_after` 只作记录）、ctl `swap.probe`（参数含 `timeoutSeconds`、`cwd`，结果含 `detail`，原因枚举）与特性位 `swap-probe`、`foreign_thread` 的搬迁豁免（替代快照链）、`0092_swap_ops.sql` 两张表与查询、错误码、配置。
- `docs/deploy.md` 第 10 节：新增「orb 热换（M37）」：`swap` 配置段与 0 的含义、双份磁盘的容量提示、规格与运行时、来源被打扰一次、已实跑范围与部署宿主上待执行的两条命令。
- 用户文档：`guide/environments/lifecycle.md` 新增「更换环境规格」（发起、搬迁过程与期间的限制、换完后的影响、取消与失败原因、回滚及被拒情形、全局助手）；`reference/cli/orb.md` 的 `error` 行补 `rebind_failed`，其余与 S7 一致；`reference/config/orynd-yaml.md` 的 swap 段与 `config.Swap` 一致，未改。
- `README.md`：执行环境列表加「更换规格」一条。
- 与实施记录的出入：S2 小节写的 `0091_swap_ops.sql` 实为 `0092_swap_ops.sql`（第 1 节已写明顺延），文档按 0092 写。
- 验收：`go test ./internal/coord/ -count=1` 通过；`make check-gen` 无改动。

### 合入上游后：开场应答不再清掉暂持帧

- 问题：上游的 goal / loop 开场（`queueStartGateLocked` 受理开启命令）与开场被拒（`refuseStartLocked`）用 `clearStartupLocked` 把整列 `startup_frames` 写成 NULL；热换 quiesce 期间受理的消息正是暂持在同一列里。开场应答晚于暂持、随后在搬迁结束前重启时，已受理的消息丢失。
- 修法：两处改用 `clearStartupBatchLocked`（只移除无标记的首批帧，暂持帧保留），删掉不再使用的 `clearStartupLocked`。另外两处整列写 NULL（`agent.go` 主线模型同步、`coordinator.go` 主线恢复默认）只作用于主线，主线不参与热换与回收，没有暂持帧，不改。
- 测试：`TestStartModeAnswerKeepsSwapHeld`（goal / loop / plan × 受理 / 拒绝）：开场线程就绪 → 开始搬迁 → 发一条消息（暂持）→ 开场应答 → 库里仍有那条暂持帧 → 重启后仍在暂持。变异：恢复整列写 NULL，会走到清除路径的 5 例失败（plan 受理不清除，作对照）。
