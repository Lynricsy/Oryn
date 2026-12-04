# M39 — 工作区导出 / 导入：闲置 orb 回收与跨 provider 热换：实施计划

> 状态：已完成（S1–S9 合入，2026-12-04）。前置：`docs/plan-m37.md` 全部落地。
> 调研底稿：`agent://OrbSwapScout`（热换与闲置回收）、`agent://ThreadApiScout`（API、助手分级、设置页）、`agent://BrowserProfileScout`（Profile、密钥库与加密落盘）。
> 本文自包含；工作区由多个会话共用，提交时只带本步骤改的行。行号只作提示，动手前按符号重读；标「[待核]」的引用未逐行复核。

## Context

**前提：M37 已完成。** 本文依赖它留下的以下契约（定义见 `docs/plan-m37.md`「共享契约」）：
- 表 `swap_ops` / `swap_op_threads`（迁移 `0092_swap_ops.sql`）；`kind` 为 `snapshot | rollback`，`stage` 为 `quiesce | snapshot | create_orb | probe | rebind | done | failed | cancelled`。恢复循环跳过未知的 `kind` / `stage`，所以本文追加的值不会被旧二进制误推进。
- `threads.Service` 的 `SwapOrb`、`runSwap`、`failSwap`、`recoverSwaps`、`retainSweep`、`rebindTx`；`CreateParams.SwapOp`（目标 orb 与搬迁行同一事务写入）；`desktop.HandOver(ctx, from, to, inTx)`。
- 暂持输入：`threads.startup_frames` 里的暂持帧（`orynHoldId`、发出前写的 `orynSent{seq, sha}`、应答后的墓碑 `orynAcked`），重启时只凭每一帧自己的投递凭据与会话条目一一对应才跳过，否则重发（见 `docs/plan-m37.md`「实施记录」S3）；`holdLocked` / `releaseHeldLocked` / `returnHeldLocked`。
- orbd ctl `swap.probe`（在会话目录副本上起 omp 验证能续上）；`ownThread` 对「已迁出 orb」回 `foreign_thread`（查 `swap_op_threads`）。
- REST `POST|DELETE /api/v1/orbs/{id}/swap`、`POST /api/v1/orbs/{id}/swap/rollback`，`Orb.swap` / `Orb.rollback`；M37 对 `provider` 与来源不同的请求回 `swap_cross_provider`。
- `swap` 配置段（`retain_old`、`quiesce_timeout`、`probe_timeout`）。

现状（源码，M37 不改动的部分）：

- **线程没有 orb 时一律回 `no_orb`**：
  - `internal/threads/agent.go:1522-1525`（`Command`）、`:1724-1727`（`commandWithAttachments`）、`:1924-1927`（`call`）、`:2077-2080`（`Wake`）、`:2129-2132`（`UIResponse`）；`waitAgentReady` 在 `:1892-1894` 回 `thread has no orb`；
  - `internal/threads/threads.go:1156-1157`（`Fork`）；
  - 助手与 orb 内工具：`internal/coord/filetools.go:176`、`internal/coord/orbmethods.go:381`；
  - `Deliver`（`internal/threads/coordinator.go:630`）对工作线程最终走 `command`。
  - 只有协调线程无 orb 时会懒挂回协调 orb（`ensureCoordOrb`，`agent.go:1496`）。
- **orb 删除后线程变只读**：`handleOrbEvent` 的 deleted 分支置空 `orb_id`（`internal/threads/service.go:998-1008`），`Thread.orbId` 省略（`schema/openapi.yaml:13389-13392`）。
- **orb 生命周期**：`EvaluateIdle`（`internal/orbs/service.go:1727-1779`）只扫 `ready` 与 `frozen`，跳过 runner、box、协调 orb、沙箱（`:1735`）；冻结超过 `idle.stop_after_frozen`（默认 24h，`internal/config/config.go:440`）停机。没有任何把停机 orb 删除的机制；删除只来自线程删除（`releaseOrb`，`threads.go:926-934`）与定时 `keepLast`（`internal/schedule/loop.go:597-622`）。
- **唤醒会跑什么**：`runPhase`（`internal/orbs/link.go:531-575`）对 `everReady` 的 orb 走 `resume.run`，setup 不重跑（`~/.oryn/setup.done` 在盘上）；orb 进入 ready 后线程服务对每个未归档的工作线程 `scheduleStart`（`service.go:1032-1045`）——**普通唤醒会拉起 agent**。
- **活动时间**：`threads.last_message_at` 随条目入库更新（`internal/threads/entries.go:231-235`）；`orbs.last_agent_activity_at` 由 `touchAgent` 写（agent 帧、自动化投递，`service.go:871-885`）；`last_user_interaction_at` 由 `touchUser` 写，**线程 `Wake` 也会写**（`agent.go:2081`），打开线程触发的唤醒因此会刷新它。
- **会话目录不能用现有通道搬**：`/fs/tar` 拒绝 `$HOME/.oryn`（`internal/orbdrt/fstar.go:24-27`）；停机 orb 的离线读只有 `list / read / roots / stat`（底稿第 3 节）。
- **`oryn sync` 不能当恢复格式**：`syncSnapshot`（`internal/orbdrt/syncapi.go:271-308`）只把 HEAD + 工作树写成一个快照提交，暂存区、其它本地分支、stash、本地 tag 都不带；浅克隆里拒绝独立全量包（`:325-335`）。可借用的是它的传输方式：控制面经 `orbs.Do` 流式中转（沙箱 `cp` 同款，`internal/sandboxes/stream.go:503-580`）。
- **加密落盘样板**：浏览器 Profile 归档（`internal/desktop/sync.go:~440-480`）：临时文件 `0600` → `Box.SealStream(tmp, name)`（`internal/secrets/stream.go:60`，`name` 作关联数据）→ 明文边写边算 sha256 → `Close` → `fsync` → `rename`。解密 `OpenStream`（`stream.go:150`）。
- **沙箱**：
  - 创建只经 owner orb 的 `sandbox` 流（`internal/sandboxes/stream.go:83-115`），`create` 需要 owner orb 与线程（`:223-249`）；`start` 核配额、`orbs.Create{Provider, Type, SandboxNetwork}`、写 `sandboxes` 行（`:252-298`）。表里 `owner_orb_id`、`owner_thread_id` 都是 `NOT NULL`（`0064_sandboxes.sql:9-10`），线程归档 / 删除、owner orb 消失都会触发回收（`sandboxes.go:51-64` 的原因表）。
  - **没有控制面直接建沙箱的入口**，需要新增（S2）。
  - 沙箱 orbd 是精简模式，只服务 `/fs/` 与 `/sandbox/` 路由（`internal/orbdrt/localapi.go:77-90`），特性位只有 `fs, fs-tar, metrics, sandbox`（`runtime.go:977`）。
  - `network = none` 时没有网卡（Firecracker `NoNIC`，Docker `--network none`），默认开启（`config.go:469-475`），`max_total` 8。
- **运维参数覆盖层**：`opsconf.Fields`（`internal/opsconf/opsconf.go:44-57`）+ `ref`（`:368-396`）；时长与容量的范围检查允许 0（`checkRange`，`:314-321`），最终由 `config.ValidateOps` 校验。API `OpsSettings`（`openapi.yaml:15328` 起，`stopAfterFrozenMs` `minimum: 1`，`:15339`）；设置页 `web/src/pages/settings/ServerSettings.tsx:83-88`。
- **前端**：提示条 `web/src/lib/env-banner.ts`（类型 `:16-21`，`envBannerCandidates` `:46`，orb 为 deleted / deleting 时直接返回空 `:59`），组件 `web/src/components/thread/EnvBanner.tsx:241`（挂在 `ThreadPage.tsx:851`）；信息面板无 orb 时只显示 `panel.noOrb`（`InfoPanel.tsx:461`）。
- **agent 的指引**：orb 系统提示 `internal/orbdrt/assets/oryn-orb.ts`，环境技能 `internal/orbdrt/assets/oryn-setup/SKILL.md`；工作区根是 `~/workspace/repo`，无仓库时 `~/workspace`（`internal/orbdrt/setup.go:182-184`）。

核心问题：**给「停机很久的 orb」一个可验证的离盘保存，让它的磁盘能被删掉；线程再被使用时在新 orb 上原样恢复。同一条导出 / 导入通道顺带支撑跨 provider 热换。**

## 已定决策

1. 导出 / 导入通道由「闲置回收」与「跨 provider 热换」共用。
2. **归档格式 = 方案 A**：
   - 整个 `.git` 目录原样（暂存区、全部本地 refs、stash、`shallow`、分支配置、hooks）；
   - `git ls-files --cached --others --exclude-standard` 列出的工作区文件；
   - **所有引用该 orb 的线程**的会话目录（含子 agent 产物子目录）；
   - 约定备份目录 `~/orb-backup/`（对标 Amp 的 `.amp/in/orb-backup/`，在系统提示与 `oryn-setup` 技能里告诉 agent）。
   - 不用 `oryn sync` 的快照格式，只复用「控制面经 `orbs.Do` 流式中转」的传输思路。会话目录在 `$HOME/.oryn` 下，由 orbd 新增的专用导出 / 导入操作处理。
3. 存放：控制面 `data_dir/workspace-archives/`，`SealStream` 加密，临时文件 + fsync + rename，sha256。
4. 回收参数全部可配置，0 = 不进行对应回收 / 限制。默认：
   - 无活动满 **7 天**回收（0 = 永不回收）；
   - 到期前 **3 天**显示提示条（0 = 不提示）；
   - 备份保留时长 **0 = 跟随线程**（线程全部删除才删备份；设为 N 天则到期删除，之后线程只读、不能恢复）；
   - 备份总量上限 **200 GB**（0 = 不限），超限时不回收、保留原 orb。
   - 配置走 `orynd.yaml` + 运行时运维参数（同 `idle.stop_after_frozen`）。
   - **触发口径定为「线程最后活动」**，并以 orb 已 `stopped` 为前提（论证见方案第 2 节）。
5. 回收时**先唤醒一次再在线备份**，不做 provider 离线导出；这次唤醒不跑 setup、不拉起 agent。
6. **删盘前验收**：用 Agent 沙箱（零凭据、断网）拉一台独立环境恢复归档，逐项比对 HEAD 指向、`git for-each-ref` 全部引用、暂存区树、`git status --porcelain=v2`、`.git/shallow`、每个会话目录的校验和；全部一致才删盘，否则不回收、保留原 orb并记录原因。测试必须覆盖部分暂存文件、多个本地分支 + stash、浅克隆。
   **补充（字节级清单）**：`git status --porcelain=v2` 只反映状态，不反映内容：两份内容不同的未跟踪文件、两份字节不同但都显示 `M` 的已跟踪文件，状态完全一样。所以比对还必须包含归档范围内每个条目的清单 `(相对路径, 类型, 模式, 大小, sha256 或符号链接目标)`，源端在导出时、恢复端在导入后各算一份，必须逐条相等；任何一条不同都拒绝删盘。
7. 恢复：**发消息即自动恢复**，消息先排队（复用 M37 的 `startup_frames` 暂持）；以 orb 为单位，所有引用该归档的线程改绑到同一台新 orb；新 orb 可用项目快照 / 预热池。失败：保留备份，线程进 error 并给出重试入口。
8. 线程无 orb 时各处回 `no_orb` 的入口，有备份就改为触发恢复。前端：到期提示条、「已保存工作区，发消息即恢复」状态、服务器设置里的四个参数。
9. 跨 provider 热换 = 导出 → 在目标 provider 建 orb → 导入 → 验证 → 改绑（套 M37 的状态机与 CAS）；会丢的东西（被忽略的文件、系统软件包、运行中的服务）在对话框里写明。
10. 排除集与 M37 相同：runner、box、助手的电脑、协调 orb、沙箱、预热池 / 预构建 orb。

## 决策记录（2026-12-04 主人确认：以下各条全部按建议执行）

- **D1 定时任务线程是否参与回收**：建议**参与，规则不分叉**。`keepLast` 已经把超出保留数的运行线程连 orb 一起删掉（`schedule/loop.go:597-622`），剩下的就是主人想留的那几个，它们与普通线程一样值得保存；`in_thread` 模式的定时投递进的是普通线程。备选：`schedule_id` 非空的线程所在 orb 回收时不备份、直接删盘（省空间，但这些线程从此只读）。
- **D2 恢复后 setup 输入不一致**：导入会让仓库回到导出时的状态，而新 orb 的依赖（被忽略的文件、系统包）来自项目快照或全新 setup，可能与归档里的 `.oryn/setup` 不对应。建议**不自动重跑 setup**；导入时比较 setup 输入文件（M35 的 `internal/setupinputs` 清单）在导入前后的摘要，不同则在线程里推一条 notice：「工作区已从备份恢复，环境脚本与当前 orb 不同，必要时运行 `oryn orb setup run`」。备选：删 `setup.done` 并在探测前补跑 `setup.run`（恢复变慢，且 setup 失败会让恢复失败）。
- **D3 归档的单个上限**：建议**不另设**单个上限，只受总量上限与验收沙箱的磁盘约束（Firecracker 沙箱盘为 provider 级 `disk_gb`，默认 40）；装不下时验收失败、不回收、记 `verify_failed: no_space`。

## 方案

### 1. 共享契约增量（在 M37 的基础上）

- `swap_ops.kind` 增加 `transfer`、`restore`；`stage` 增加 `export`、`import`。阶段序列：

  | kind | 阶段 |
  |---|---|
  | `transfer` | `quiesce → export → create_orb → import → probe → rebind → done` |
  | `restore` | `create_orb → import → probe → rebind → done` |

- `swap_ops` 新列 `archive_id`（`transfer`：本次导出的临时归档；`restore`：被恢复的归档）。`restore` 行的 `from_orb_id` = 归档来源 orb（已软删除）。
- `rebindTx` 的 `restore` 分支：

  ```sql
  -- name: RebindArchivedThreadsCAS :execrows
  UPDATE threads SET orb_id = CAST(@to_orb AS TEXT), workspace_archive_id = NULL, updated_at = @updated_at
  WHERE orb_id IS NULL AND workspace_archive_id = CAST(@archive_id AS TEXT);
  ```

  行数必须等于 `CountThreadsByArchive(archive)`（同一事务里先读）；并发的线程删除只会让两者一起变小。
- `ownThread` 的豁免对 `transfer` 同样成立（查 `swap_op_threads`，不看快照关系）。
- 归档状态机（回收）与搬迁状态机（转移、恢复）分开：回收不改绑线程，只在删盘事务里给线程挂上 `workspace_archive_id`。

### 2. 回收触发与口径

**口径：线程最后活动，前提是 orb 已 `stopped`。**

```
lastActivity(orb) = max(
    MAX(threads.last_message_at) over 该 orb 的全部线程（含已归档）,
    orbs.last_agent_activity_at,
    orbs.created_at)
reclaimAt(orb)    = lastActivity + workspace.reclaim_after
候选：state = stopped，now ≥ reclaimAt，且不在排除集
```

理由：
- 用停机时长会被「打开线程」重置：`idle.wake_on_focus` 打开即唤醒，线程 `Wake` 还会写 `last_user_interaction_at`（`agent.go:2081`）。主人只是翻看一个旧线程，回收时钟就被推迟，与 Amp「打开线程不算」相反。
- `last_message_at` 覆盖用户消息、agent 回复、自动化投递带来的消息；`last_agent_activity_at` 覆盖不产生消息的 agent 工作（工具执行）与自动化投递。两者都不含「打开 / 唤醒」。
- 只回收 `stopped` 的 orb：冻结与停机的既有链路（`idle` → `stop_after_frozen`）不变，回收不会抢在它前面停掉一台还在冻结窗口内的 orb；`stop_after_frozen` 被调得很大时，回收自然推迟，这一点写进文档。

到期提示条：`now ≥ reclaimAt − workspace.reclaim_notice` 且 orb 符合候选条件（不要求已停机）时显示；`reclaim_notice = 0` 不显示。

排除：`IsRunner`、`Box != 0`、`Computer != 0`、`Coordinator`、`IsSandbox`、`PoolState != nil`、没有线程、从未 ready（`OrbEverReady` 为假）、存在未结束的 `swap_ops`、存在 `exporting / verifying` 的归档。任一线程 `kind != work` 也排除。

### 3. 数据与迁移

迁移 `internal/store/migrations/0096_workspace_archives.sql`（M39 预留 0096–0097，只用 0096；原计划 0095，因上游 `0089_thread_work_states.sql` 整体顺延一位）：

```sql
-- +goose Up
-- M39：工作区归档（闲置回收的离盘保存；跨 provider 热换的中转）。文件在 data_dir/workspace-archives/<id>.oss。
CREATE TABLE workspace_archives (
    id              TEXT    PRIMARY KEY,               -- wsa_<ULID>
    orb_id          TEXT    NOT NULL REFERENCES orbs (id),  -- 来源 orb；软删除后行仍在
    project_id      TEXT    REFERENCES projects (id) ON DELETE SET NULL,
    provider_id     TEXT    NOT NULL,                  -- 来源规格，恢复时优先沿用
    type            TEXT    NOT NULL,
    github_identity TEXT,
    automation      INTEGER NOT NULL DEFAULT 0,
    untrusted       INTEGER NOT NULL DEFAULT 0,        -- 来源 orb 的不可信标记（M38），恢复原样沿用
    desktop_state   BLOB    NOT NULL DEFAULT '{}',     -- JSON：{profileId: "bpf_…" | "" (显式无), profileMode, egressOverride}，导出时从来源 orb 读取；"" 与缺省都表示无 Profile，恢复绝不回落到项目默认
    purpose         TEXT    NOT NULL,                  -- reclaim | transfer
    state           TEXT    NOT NULL,                  -- exporting | verifying | ready | failed | deleted
    size_bytes      INTEGER NOT NULL DEFAULT 0,        -- 密文字节数（总量上限按它算）
    content_sha256  TEXT,                              -- 明文 tar 流的 sha256
    manifest        BLOB,                              -- JSON：见第 4 节；含源端 inspect 结果
    error_code      TEXT,                              -- quota_exceeded | export_failed | verify_failed | no_sandbox | user_activity | …
    error           TEXT,
    started_at      INTEGER NOT NULL,
    ready_at        INTEGER,
    expires_at      INTEGER,                           -- 保留时长 > 0 时 = 删盘时刻 + 保留时长；NULL = 跟随线程
    deleted_at      INTEGER
);
CREATE INDEX workspace_archives_orb   ON workspace_archives (orb_id, state);
CREATE INDEX workspace_archives_state ON workspace_archives (state, expires_at);

ALTER TABLE threads ADD COLUMN workspace_archive_id TEXT REFERENCES workspace_archives (id) ON DELETE SET NULL;
CREATE INDEX threads_workspace_archive ON threads (workspace_archive_id) WHERE workspace_archive_id IS NOT NULL;

ALTER TABLE swap_ops ADD COLUMN archive_id TEXT REFERENCES workspace_archives (id);

-- 控制面直接建的验收沙箱（不属于任何线程）
ALTER TABLE sandboxes ADD COLUMN purpose TEXT NOT NULL DEFAULT 'agent';   -- agent | restore_check

-- +goose Down
ALTER TABLE sandboxes DROP COLUMN purpose;
ALTER TABLE swap_ops DROP COLUMN archive_id;
DROP INDEX threads_workspace_archive;
ALTER TABLE threads DROP COLUMN workspace_archive_id;
DROP TABLE workspace_archives;
```

查询 `internal/store/queries/workspace_archives.sql`：`CreateWorkspaceArchive`、`SetWorkspaceArchiveState`、`GetWorkspaceArchive`、`ListArchivesByState`、`SumArchiveBytes`（`state IN ('exporting','verifying','ready')`）、`CountThreadsByArchive`、`AttachArchiveToOrbThreads(orb, archive)`（`UPDATE threads SET workspace_archive_id = @archive WHERE orb_id = @orb`）、`ListExpiredArchives(now)`、`ListReclaimCandidates`（第 2 节口径一次查出，带 `lastActivity`）、`OrbReclaimAt(orb)`（API 用）、`RebindArchivedThreadsCAS`。

### 4. orbd：导出、导入、比对

新文件 `internal/orbdrt/wsarchive.go`，本机 API 三条路由，特性位 `workspace-archive`（普通 orb 加进 `runtime.go:959` 的列表；沙箱的 `:977` 列表也加，并把 `/workspace/import`、`/workspace/inspect` 加进 `localapi.go:87` 的沙箱放行前缀）。runner 不提供（同 `/fs/tar` 的 runner 拦截，`localapi.go:~91`）。

- `GET /workspace/export?thread=<id>&thread=<id>…` → `application/x-tar` 流，响应头 `X-Oryn-Archive-Manifest`（base64 JSON，tar 末尾也有一份 `manifest.json`）。
- `PUT /workspace/import` ← tar 流 → `{files, bytes, setupInputsChanged: bool}`。
- `GET /workspace/inspect?thread=<id>…` → `WorkspaceInspect`（下面的比对项）。

tar 布局：

```
manifest.json                 {version:1, root:"workspace/repo"|"workspace", mode:"git"|"plain", threads:[…], inspect:WorkspaceInspect}
repo/.git/**                  原样（含 index、refs、packed-refs、logs、stash、shallow、config、hooks、modules）
repo/<ls-files 列出的路径>      保留模式位与符号链接；已删除的已跟踪文件不出现（索引里仍有，status 自然复现）
threads/<threadId>/**         ~/.oryn/threads/<threadId> 整个目录
backup/**                     ~/orb-backup/
```

规则：
- 工作区根：`~/workspace/repo/.git` 存在用它；否则 `~/workspace/.git` 存在用 `~/workspace`；都没有 → `plain` 模式，打包 `~/workspace` 下全部常规文件与符号链接。
- 文件清单：`git -c core.quotepath=off ls-files -z --cached --others --exclude-standard`；检出的子模块对其目录递归同一命令（子模块的 `.git` 是指向 `.git/modules/…` 的文件，已随整个 `.git` 带上）。
- 导出前不运行任何会改动仓库的 git 命令；`inspect` 用临时索引副本（`GIT_INDEX_FILE` 指向 `$TMPDIR` 下的拷贝）执行 `write-tree`，`status` 带 `--no-optional-locks`，源仓库的 `.git` 不被改写。
- 导入：先删掉目标工作区根下 `ls-files --cached --others --exclude-standard` 列出的文件与 `.git`（被忽略的文件保留：项目快照里装好的依赖仍可用），再解包；会话目录整体替换（暂存目录写完再 rename，同 `fsCopyTree`）；`backup/` 解到 `~/orb-backup/`。路径一律做 `..` / 绝对路径 / 符号链接穿越检查，条目上限沿用 `/fs/tar` 的 50 万（`fstar.go:31-32`）。
- 导出与导入都按请求单飞；导入期间拒绝同一 orb 上的第二次导入。

`WorkspaceInspect`（比对项，全部由 orbd 计算，控制面逐字段比较）：

| 字段 | 计算方式 |
|---|---|
| `head` | `symbolic-ref -q HEAD` 有值记 `ref:<名>`，否则 `sha:<rev-parse HEAD>` |
| `refs` | `for-each-ref --format='%(refname) %(objectname)'` 全部（含 `refs/stash`、tag、远端跟踪分支） |
| `indexTree` | 临时索引副本上的 `write-tree` |
| `status` | `status --porcelain=v2 -z --branch --untracked-files=all --no-optional-locks` 的 sha256 |
| `shallow` | `.git/shallow` 内容的 sha256，不存在为空串 |
| `threads[id]` | 会话目录逐项 `(相对路径, 模式, 大小, sha256)` 排序后的 sha256 |
| `backup` | `~/orb-backup/` 同上 |
| `tree` | 归档范围内全部条目（`.git/` 下全部文件、`ls-files --cached --others --exclude-standard` 列出且存在的工作区文件、空目录除外）逐项 `(相对路径, 类型 file/symlink, 模式, 大小, 文件内容 sha256 或链接目标)`，按路径字节序排序后整体的 sha256；manifest 里另存逐项清单，比对失败时据此报出第一条差异路径。源端清单在导出流里与打包同一遍计算，保证与归档内容同一时刻 |
| `plainTree` | `plain` 模式下 `~/workspace` 同上（取代前五项） |

### 5. 控制面：归档服务与回收

新包 `internal/wsarchive`：

```go
type Config struct {
    Dir    string        // data_dir/workspace-archives
    Box    *secrets.Box
    Now    func() time.Time
    Tick   time.Duration // 对账周期，默认 60s
}
type Service struct{ … }
func New(cfg Config, st *store.Store, o Orbs, sb Sandboxes, th Threads) *Service
func (s *Service) Run(ctx context.Context)                                   // 回收对账、到期清理、启动时续作
func (s *Service) Export(ctx context.Context, orbID string, threads []string, purpose string) (db.WorkspaceArchive, error)
func (s *Service) Import(ctx context.Context, archiveID, orbID string) (ImportResult, error)
func (s *Service) Inspect(ctx context.Context, orbID string, threads []string) (apigen.WorkspaceInspect, error)
func (s *Service) Release(ctx context.Context, archiveID string)             // 删文件 + state = deleted
func (s *Service) ReclaimAt(ctx context.Context, orbID string) (int64, bool) // Orb.reclaimAt 的数据源
func (s *Service) Usage(ctx context.Context) (apigen.WorkspaceArchiveUsage, error)
func (s *Service) AbortReclaim(ctx context.Context, orbID string) bool          // 维护期内有人使用：取消回收，返回是否取消了一次
func (s *Service) Reclaiming(orbID string) bool                                 // 线程服务据此跳过 scheduleStart，EvaluateIdle 据此跳过
```

- **写盘**：`Export` 经 `orbs.Do(GET /workspace/export)` 读流 → `data_dir/workspace-archives/<id>.tmp`（`0600`）→ `SealStream(tmp, "workspace-archive/"+id)` → 明文 sha256 → `Close` → `fsync` → `rename` 到 `<id>.oss` → 同步目录。行在开始时以 `exporting` 写入，完成写 `size_bytes`、`content_sha256`、`manifest`。中断：重启时 `exporting` 的行一律 `failed(export_interrupted)` 并删临时文件，不续传。
- **读盘**：`Import` 用 `OpenStream` 解密，边读边算 sha256，经 `orbs.Do(PUT /workspace/import)` 流给目标；sha256 不符 → 失败，不信任已导入的内容（导入方会被删除或重试）。

**回收流程** `reclaim(orb)`（每轮对账至多一台，全局串行）：
1. 预检：`workspace.reclaim_after > 0`；`archive_max_total_gb = 0` 或 `SumArchiveBytes < 上限`，否则记 `quota_exceeded` 跳过（不唤醒）；有可用的沙箱 provider，否则记 `no_sandbox` 跳过。
2. 写 `workspace_archives` 行 `exporting`（这一行同时是「维护中」的标记）。
3. **维护唤醒**：`orbs.Wake(orb)`。线程服务在 orb 进入 ready 时跳过 `scheduleStart`（`service.go:1032-1045` 增加条件：orb 有 `exporting / verifying` 的归档行）；`EvaluateIdle` 同样跳过。everReady 的 orb 只跑 resume、不跑 setup（`link.go:531-575`），本期不另加「跳过 resume」的模式：resume 按约定是快速幂等的自检。
4. 记 `startedAt`；`Inspect`（源端）→ `Export`。导出后 `SumArchiveBytes` 超上限 → 删除归档、`quota_exceeded`、保留 orb。
5. `verifying`：**删盘前验收**（第 6 节）。不一致或出错 → `failed(verify_failed)`，记差异字段，保留 orb，`Pause(stop)` 让它回到停机。
6. **删盘提交**：`orbs.deleteIf(orb, check)`，`check` 在同一事务里：
   - 归档仍是 `verifying` 且 `ListThreadsByOrb(orb)` 与 manifest 的线程集合相同；
   - 每个线程 `last_message_at ≤ startedAt`，且 `orbs.last_agent_activity_at ≤ startedAt`（期间有人用过 → 拒绝）；
   - `AttachArchiveToOrbThreads(orb, archive)`、归档 `state = ready`、`ready_at = now`。
   - 返回 false → 归档 `failed(user_activity)` 并 `Release`，orb 照常。
   - 提交后现有链路完成删除，`handleOrbEvent` 置空 `orb_id`；`workspace_archive_id` 保留。
7. **期间的用户活动**：维护期内对该 orb 线程的 `Command` / `Deliver` / `Wake` 会取消回收：归档 `failed(user_activity)`、`Release`，然后对 orb 上未归档线程补 `scheduleStart`，命令照常排队下发。实现：线程服务在这些入口调用 `wsarchive.AbortReclaim(orb)`（同步删除维护标记后再继续）。

**到期与跟随线程**：
- `archive_retention > 0`：删盘时写 `expires_at`；`Run` 对过期的 `ready` 归档 `Release`。归档行是软删（`state = deleted`），外键的 `ON DELETE SET NULL` 不会触发，所以 `Release` 在同一事务里显式执行 `UPDATE threads SET workspace_archive_id = NULL WHERE workspace_archive_id = @id`，之后这些线程只读、不能恢复。
- `archive_retention = 0`：`deleteThread`（`threads.go:838-924`）在提交后调用 `releaseArchive(archiveID)`：`CountThreadsByArchive = 0` 时 `Release`（与 `releaseOrb` 对称）。

### 6. 删盘前验收（沙箱）

`internal/sandboxes` 新增控制面入口：

```go
type ProbeParams struct {
    OwnerOrbID string // 被回收的 orb；只用于归属与审计
    Backend    string // 空 = 默认
}
func (s *Service) CreateProbe(ctx context.Context, p ProbeParams) (db.Sandbox, error) // network = none，purpose = restore_check
func (s *Service) DestroyProbe(ctx context.Context, id string) error
```

- 复用 `start` / `awaitReady`（`stream.go:252-298`），行写 `purpose = 'restore_check'`、`owner_thread_id = ''`；计入 `max_total`，不计 `max_per_orb`。
- 回收器（`reap.go`）对 `restore_check` 只执行 TTL / 硬寿命（硬寿命取 2h）与 `owner_orb_gone`，不看线程归档 / 删除。
- 沙箱零凭据（不下发 egress 密钥、不登 GitHub）、`network = none`；沙箱 orbd 的路由放行见第 4 节。

验收：`CreateProbe` → `Import(archive, probe)` → `Inspect(probe)` → 与 manifest 里的源端 `WorkspaceInspect` 逐字段比较 → `DestroyProbe`（`defer`，失败只记录，硬寿命兜底）。比对要求**全部字段相等**，差异字段名写进 `error`。

### 7. 恢复（`swap_ops.kind = restore`）

触发入口（第 Context 列出的 `no_orb` 点）改为调用 `s.restoreOrNoOrb(ctx, t)`：
- 线程 `orb_id` 为空且 `workspace_archive_id` 指向 `ready` 归档 → 启动（或加入已有的）恢复，返回「已受理」；否则仍回 `no_orb`。
- `Command` / `commandWithAttachments` / `Deliver`：消息类命令走 M37 的 `holdLocked`（持久化进 `startup_frames`，`startup_after` = 当前消息数），然后启动恢复；非消息命令回 409 `workspace_restoring`。
- `Wake`：启动恢复。
- `call`、`waitAgentReady`、`UIResponse`、`Fork`、`coord/filetools.go:176`、`coord/orbmethods.go:381`：不触发恢复，错误码改为 `workspace_saved`（消息「工作区已保存，发消息即可恢复」），让调用方给出可操作的提示。
- 同一归档上已有未结束的 `restore` 行（`swap_ops_active_from` 的来源是归档的 orb）→ 直接加入。

阶段：
1. `create_orb`：目标规格优先沿用归档的 `provider_id` / `type`；provider 已停用或类型已不存在 → 项目默认（`resolveTarget` 原有顺序）。`orbs.Create{ProjectID, Provider, Type, GithubIdentity, Automation, Untrusted, SwapOp}`，`GithubIdentity`、`Automation`、`Untrusted` 一律取归档行（共享契约 10）。
   **桌面状态原样还原，绝不重新继承**（共享契约 8）：Profile、模式与出口覆盖取归档的 `desktop_state`，按「显式指定」传入（`BrowserProfileID` 指向归档里的值，空串即显式无 Profile），**不调用** `ResolveForNewOrb` 的项目默认分支。归档记的 Profile 已被删除 → 以无 Profile 恢复，并给线程推一条 notice。`untrusted = 1` 的归档：`desktop_state.profileId` 非空 → 恢复直接失败 `restore_failed: untrusted_profile`（硬拒绝，正常情况下 M38 已保证它为空，这里是纵深防御）；出口覆盖照常还原。
   预热池与项目快照：可信且无 Profile 时可以 `ClaimPool`（认领后与搬迁行同事务关联）或走项目快照；`untrusted = 1` 时两者都不用，从基础镜像起（共享契约 11）。等 ready。
2. `import`：`wsarchive.Import(archive, to)`；`setupInputsChanged` 为真时按 D2 推 notice。
3. `probe`：M37 的 `swap.probe`。
4. `rebind`：`desktop.HandOver` 不需要（来源已删）；直接 `rebindTx` 的 `restore` 分支，提交后 `wsarchive.Release(archive)`、线程内存状态切换、`queueStartupLocked` 暂持的消息、`scheduleStart`。
5. 失败：删目标 orb；**归档保留**；对每个线程 `markFailed(restore_failed: …)`，`Thread.workspace.state = restore_failed`；暂持的消息留在 `startup_frames`，下一次恢复成功后下发。重试入口：`POST /api/v1/threads/{id}/workspace/restore`，以及再发一条消息。

### 8. 跨 provider 热换（`swap_ops.kind = transfer`）

`SwapOrb` 去掉 `swap_cross_provider` 拒绝：`provider` 与来源不同 → `kind = transfer`。
1. `quiesce`：同 M37。来源已停机 → 先 `Wake`（维护唤醒同一机制：不拉起 agent）。
2. `export`：`wsarchive.Export(from, threads, "transfer")`，`swap_ops.archive_id` 写入。总量上限对 `transfer` 同样生效（超限 → `failed(quota_exceeded)`）。
3. `create_orb`：目标 provider / type；`GithubIdentity`、`Automation`、`Untrusted` 沿用来源 orb；Profile 不在此处解析，由第 4 步 `desktop.HandOver` 从旧 orb 原样交接（含显式无 Profile 与出口覆盖）。可信且无 Profile 时允许项目快照与预热池；`untrusted = 1` 时两者都不用。
4. `import` → `probe` → `rebind`（`desktop.HandOver(from, to, inTx)`，与 M37 相同）→ `done`，`Release(archive)`。
5. 旧 orb 冻结保留 `swap.retain_old`，回滚沿用 M37 的 `rollback`（同 provider 判定不适用：回滚目标就是保留的旧 orb，不建新 orb）。
6. 失败：删目标 orb、`Release(archive)`、线程留在旧 orb（M37 的 `failSwap`）。

对话框写明会丢的东西：被 `.gitignore` 忽略的文件（依赖目录、构建产物，由新 orb 的 setup / 项目快照重新提供）、`~/workspace` 之外的家目录文件（`~/orb-backup/` 除外）、系统软件包、运行中的服务进程与其内存状态、录屏、浏览器只保留 Profile 归档。

### 9. API

`schema/openapi.yaml`（然后 `make gen`）：
- `OrbSwapRequest.provider`：去掉 M37 的限制说明；`OrbSwap.kind` 增加 `transfer | restore`，`stage` 增加 `export | import`，新增 `archiveId?`。
- `Orb.reclaimAt?: TimestampMs`：符合候选条件时的预计回收时刻（`ReclaimAt`）；`Orb.reclaimNoticeAt?`。
- `Thread.workspace?: ThreadWorkspace{state: saved | restoring | restore_failed, archiveId, savedAt, sizeBytes, expiresAt?, errorCode?, error?}`；线程 `orb_id` 为空且有归档时给出。
- 新操作：

  | 方法与路径 | operationId | 说明 | 助手分级 |
  |---|---|---|---|
  | `POST /api/v1/threads/{id}/workspace/restore` | `restoreThreadWorkspace` | 重试 / 立即恢复；202 `OrbSwap` | `opWrite`，`guardThread` |
  | `GET /api/v1/workspace-archives/usage` | `getWorkspaceArchiveUsage` | `{count, totalBytes, limitBytes, reclaimable, lastFailures[]}` | `opRead` |

  `apipolicy_test.go:87` 的计数在落地时的基础上 read +1、write +1。
- `OpsSettings` 新增 `workspace` 段：`reclaimAfterMs`、`reclaimNoticeMs`、`archiveRetentionMs`（`minimum: 0`，0 的含义写进描述）、`archiveMaxTotalGb`（`minimum: 0`）；`OpsSettingsPatch` 同形可空。
- 错误码：`workspace_restoring` 409、`workspace_saved` 409、`restore_failed`（线程错误原因前缀），在 `internal/api` 映射表登记。
- `ThreadState`：恢复中的线程报 `provisioning`。

### 10. 配置

`orynd.yaml`（`internal/config` 新增 `Workspace` 段，`ValidateOps` 校验；全部进 `opsconf.Fields` 与 `ref`）：

```yaml
workspace:
  reclaim_after: "168h"        # 无活动多久回收（口径见计划第 2 节）；0 = 永不回收
  reclaim_notice: "72h"        # 到期前多久显示提示条；0 = 不提示；须 < reclaim_after（reclaim_after 为 0 时不校验）
  archive_retention: "0"       # 删盘后备份保留多久；0 = 跟随线程（线程全部删除才删）
  archive_max_total_gb: 200    # 备份总量上限；0 = 不限；超限时不回收、保留原 orb
```

opsconf 键：`workspace.reclaim_after`（`reclaimAfterMs`，`KindDurationMs`）、`workspace.reclaim_notice`（`reclaimNoticeMs`）、`workspace.archive_retention`（`archiveRetentionMs`）、`workspace.archive_max_total_gb`（`archiveMaxTotalGb`，`KindGB`）。`wsarchive.Service` 订阅 `opsconf.Subscribe`，下一轮对账生效；调小保留时长对已有归档按新值重算 `expires_at`。

### 11. 前端

- `lib/env-banner.ts`：`EnvBanner` 增加
  - `reclaim_soon`（`Orb.reclaimNoticeAt ≤ now`，文案「此环境 <日期> 起将被保存并释放，保存后发消息即恢复」，可关闭，按线程 + `reclaimAt` 记关闭）；
  - `workspace_saved`（`Thread.workspace.state = saved`，不可关闭的信息条「已保存工作区，发消息即恢复」）；
  - `restore_failed`（失败类，带原因与「重试」→ `restoreThreadWorkspace`）。
  - `:59` 的「orb 为 deleted / deleting 直接返回空」改为在此之前先检查 `Thread.workspace`。
- `InfoPanel.tsx`：`!orb` 分支（`:461`）在有 `Thread.workspace` 时显示保存时间、大小、到期时间与恢复状态；`OrbSection` 显示 `Orb.reclaimAt`。
- 输入框：`workspace.state ∈ {saved, restoring}` 时发送的消息显示「恢复后发送」的排队态（M37 同一样式）。
- `SwapOrbDialog`（M37）：可选其它 provider 的类型；选中时追加第 8 节的「会丢的东西」清单。
- `ServerSettings.tsx`：新增「工作区回收」一组四项（仿 `:83-88`，单位天 / GB，0 的含义写在说明里），下面一行读 `getWorkspaceArchiveUsage` 显示已用 / 上限与最近失败原因。
- i18n `workspace.*`、`envBanner.*`；`web/src/mock/server.ts` 补两个接口与新字段。

### 12. agent 指引

- `internal/orbdrt/assets/oryn-orb.ts` 的环境说明加一段：「orb 长期不用会被保存并释放：保存内容是 `~/workspace/repo` 的整个 `.git` 与未被忽略的文件、各线程会话、以及 `~/orb-backup/`；被 `.gitignore` 忽略的文件和家目录其它位置不保存。需要跨回收保留的未跟踪产物放进 `~/orb-backup/`。」
- `internal/orbdrt/assets/oryn-setup/SKILL.md`「orb 是什么样的」一节同步一句，并提示依赖应能由 setup 重建。

### 13. CLI

- `oryn orb swap <orb-id> --type <类型> --provider <名>`（M37 命令放开 `--provider`）。
- `oryn thread restore <thread-id>` → `restoreThreadWorkspace`。

### 14. 文档

- `docs/features.md`：「orb 跟随线程」一节加闲置回收、恢复与跨 provider 热换。
- `docs/protocol.md`：orbd 三条 `/workspace/*` 路由与 tar 布局、`WorkspaceInspect`、`workspace_archives` 表、`swap_ops` 新值、新接口与字段、错误码、沙箱 `purpose`。
- `docs/deploy.md`：`workspace` 配置段、`data_dir/workspace-archives/` 的容量规划与备份（文件由 `master.key` 加密，丢主密钥即不可恢复）。
- `internal/coord/userdocs/guide/environments/lifecycle.md`、`internal/coord/userdocs/admin/operations/backup.md`、`internal/coord/userdocs/reference/config/orynd-yaml.md`。

## 步骤（每步单独提交，带测试）

1. **S1 orbd 导出 / 导入 / 比对**：`wsarchive.go` 三条路由、特性位、沙箱放行前缀；`WorkspaceInspect` 等类型进 openapi（`make gen`）。
   **恢复验收测试（真实临时仓库）**：`internal/orbdrt/wsarchive_test.go`，两个 `Runtime` 各用一个 `t.TempDir()` 作 `$HOME`，源端用真实 `git` 构造：
   - `partial_staged`：已提交 `a.txt` → 改两处 → `git add -p` 等价地只暂存第一处（用 `git apply --cached` 一个只含第一处的补丁）→ 再改第三处；另有已暂存的新文件、未跟踪文件 `u.txt`、被忽略的 `node_modules/x`、已删除的已跟踪文件、可执行位文件、符号链接；
   - `branches_stash`：三个本地分支各一个提交、一个轻量 tag 与一个附注 tag、`git stash push` 两次（第二次带 `--include-untracked`）、HEAD 停在分离的提交上；
   - `shallow`：先建上游仓库 5 个提交，`git clone --depth 1 file://<上游>`，再在浅克隆里提交一次并暂存一处改动；
   - `plain`：`~/workspace` 无 `.git`；
   - 每个用例另建两个线程会话目录（含 `<file>/` 子 agent 产物子目录与二进制文件）和 `~/orb-backup/` 下的文件。
   - 断言：`GET /workspace/export` → `PUT /workspace/import`（目标端预先放一个旧仓库和一个被忽略的依赖目录）→ 两端 `GET /workspace/inspect` 全部字段相等；目标端被忽略的依赖目录仍在、`u.txt` 在、`node_modules/x` 不在（未导出）；`git stash list` 两条且内容一致；`.git/shallow` 一致且 `git rev-parse --is-shallow-repository` 为 `true`；`git diff --cached` 与 `git diff` 输出与源端逐字节相同；源端 `.git` 在导出前后的 `find .git -newer` 为空（导出不改仓库）。
   - **字节级负例**：导入后在恢复端把一个已是 `M` 状态的已跟踪文件改成另一份同样有改动的内容、把未跟踪文件 `u.txt` 改成同长度的不同内容，断言两端 `status` 字段仍相等而 `tree` 字段不相等，且报出的首个差异路径正确；再把符号链接改指别处、把可执行位去掉，各自让 `tree` 不相等。
   - 负例：tar 里含 `../x`、绝对路径、穿越的符号链接 → 400；runner 模式 → 404；导出缺失的线程目录 → 400。
   验收命令：`go test ./internal/orbdrt/ -run 'TestWorkspaceArchive' -v` 通过；`make check-gen` 干净。
2. **S2 迁移、查询与验收沙箱入口**：`0096_workspace_archives.sql`、`queries/workspace_archives.sql`、`sandboxes.CreateProbe/DestroyProbe`、回收器对 `restore_check` 的规则。
   验收：`go test ./internal/store/... ./internal/sandboxes/ -run 'TestProbe'`：`restore_check` 沙箱不因线程归档被回收、到硬寿命被回收、计入 `max_total`；`make check-gen` 干净。
3. **S3 归档服务（写盘、读盘、比对）**：`internal/wsarchive` 的 `Export/Import/Inspect/Release/Usage`。
   验收：`go test ./internal/wsarchive/ -run 'TestExportImport'`：用 fake orbs 把 S1 的真实 tar 流过一遍：落盘文件是密文（不含明文仓库内容）、权限 `0600`、sha256 记录正确；篡改一个密文字节导入失败；中断（ctx 取消）后只剩 `failed` 行、无临时文件；`exporting` 行在重启后被置 `failed(export_interrupted)`。
4. **S4 配置与运维参数**：`Workspace` 配置段与校验、`opsconf.Fields` / `ref`、`OpsSettings` 新段（`make gen`）。
   验收：`go test ./internal/config/ ./internal/opsconf/`：四个键可覆盖、0 合法、`reclaim_notice ≥ reclaim_after`（后者非 0）被拒；`make lint-spec` 通过。
5. **S5 回收**：候选查询与口径、维护唤醒（跳过 `scheduleStart` 与 `EvaluateIdle`）、验收、删盘事务、用户活动中止、到期与跟随线程的清理。
   验收：`go test ./internal/wsarchive/ -run TestReclaim ./internal/threads/ -run TestReclaim`（fake clock + `threadstest` harness + fake 沙箱）：
   - 7 天无消息、无 agent 活动、已停机 → 回收；只「打开线程」（`Wake` 写了 `last_user_interaction_at`）不推迟；
   - `reclaim_after = 0` 从不回收；总量已满时不唤醒；导出后超限则删归档、保留 orb；
   - 维护唤醒后没有任何 `agent.start` 发出；
   - 验收沙箱比对出一个字段不同 → 不删盘、orb 回到停机、`error` 记字段名；没有沙箱 provider → `no_sandbox`；
   - 验收沙箱里只改坏文件字节、`git status` 不变 → `tree` 不同 → 不删盘、`error` 为 `inspect_mismatch:tree:<首个差异路径>`；
   - 维护期内发消息 → 回收取消、消息下发、orb 未删除；
   - 删盘提交后线程 `orb_id` 为空、`workspace_archive_id` 指向 `ready` 归档；
   - `archive_retention = 0`：删除一个线程归档仍在，删除最后一个线程后归档文件被删；`= N 天`：到期删文件并清空线程引用；
   - 排除集（runner、box、电脑、协调、沙箱、池 / 预构建 orb、从未 ready、有未结束搬迁）逐个不被回收。
6. **S6 恢复**：`restoreOrNoOrb` 接入全部入口、`kind = restore` 的阶段、`RebindArchivedThreadsCAS`、失败与重试。
   验收：`go test ./internal/threads/ -run TestRestore`：
   - 对已回收的线程发消息 → 返回已受理、消息进 `startup_frames`；恢复完成后消息恰好下发一次；同一 orb 的另一个线程（含已归档）也挂到同一台新 orb；
   - 恢复中重启控制面 → 续作到 `done`，不建第二台 orb，消息不丢不重；
   - 导入失败 / 探测失败 → 目标 orb 被删、归档仍 `ready`、线程 error 且 `Thread.workspace.state = restore_failed`；`POST …/workspace/restore` 重试成功；
   - 归档已过期的线程发消息 → `no_orb`；`Fork` → `workspace_saved`；
   - 恢复期间删除其中一个线程 → CAS 行数与重读的计数一致、恢复成功。
   - **桌面状态不重新继承**：项目设了默认 Profile `P`。(a) 来源线程显式无 Profile → 恢复后新 orb 无 Profile，`ResolveForNewOrb` 的项目默认分支未被调用；(b) 来源绑定 Profile `Q`（只读模式）并有出口覆盖 → 恢复后仍是 `Q`、只读、出口覆盖一致；(c) `Q` 在回收期间被删除 → 以无 Profile 恢复并有 notice，不落到 `P`；(d) `untrusted = 1` 的归档 → 新 orb `untrusted = 1`、`automation` 与 `github_identity` 同来源、无 Profile、未认领预热池、未选用项目快照；人为把其 `desktop_state.profileId` 改成 `Q` → `restore_failed: untrusted_profile`，没有留下 orb；
   - 跨 provider 热换（S7）对 (a)(b)(d) 做同样断言。
7. **S7 跨 provider 热换**：`kind = transfer`、导出 / 导入阶段、来源停机时的维护唤醒、失败回收归档。
   验收：`go test ./internal/threads/ -run TestSwapTransfer`：两 provider 的 harness 上完成转移；每阶段注入失败后线程留在旧 orb、目标 orb 被删、归档被删；超限 → `quota_exceeded`；M37 的 `TestSwap*` 全部原样通过。
8. **S8 API、助手、CLI、agent 指引**：openapi 新字段与两个操作（`make gen`）、处理器与错误码、`apipolicy.go` 与计数、CLI、`oryn-orb.ts` 与 `oryn-setup/SKILL.md`。
   验收：`make lint-spec`、`make check-gen` 通过；`go test ./internal/api/ -run 'TestWorkspace|TestRestore' ./internal/coord/ -run TestAPIPolicy ./cmd/oryn/ -run 'TestThreadRestore|TestOrbSwap'` 通过。
9. **S9 前端与文档**：提示条三种、信息面板、排队态、热换对话框的跨 provider 分支、服务器设置四项与用量行、i18n、mock；第 14 节文档。
   验收：`web` 下 `bun run check`、`bun run test` 通过；新增 vitest：`envBannerCandidates` 对 `reclaim_soon`（`reclaim_notice = 0` 时不出）、`workspace_saved`（orb 已删除时仍出）、`restore_failed` 的选择与优先级；服务器设置四项读写与 0 值说明；对话框选中其它 provider 时出现丢失清单。

全部完成后跑一次 `go test ./internal/orbdrt/ ./internal/wsarchive/ ./internal/sandboxes/ ./internal/threads/ ./internal/orbs/ ./internal/api/ ./internal/coord/ ./internal/opsconf/` 与 `go vet ./...`。

## 风险

- **控制面磁盘**：归档与 `repos/`、`blobs/`、`browser-profiles/` 共用 `data_dir`，没有全局配额；总量上限是唯一闸门（默认 200 GB），`deploy.md` 写明容量规划。
- **维护唤醒仍会跑 resume**：项目 resume 脚本若有副作用（如推送、通知），每次回收会触发一次。文档写明 resume 须幂等无副作用（现有约定）。
- **验收的覆盖面**：比对的是 git 状态、会话与备份目录；被忽略的文件不在归档里，恢复后依赖要重建（D2）。plain 模式只比对文件树。
- **主密钥**：归档用 `master.key` 加密，主密钥丢失则全部归档不可恢复；与 Profile 归档同一风险。
- **大仓库**：导出 / 导入流经控制面，耗时与仓库体积成正比；回收全局串行，积压时按 `reclaimAt` 先后处理。
- **验收沙箱的磁盘**：Firecracker 沙箱盘是 provider 级 `disk_gb`，大工作区会验收失败而不回收（D3），表现为「从不回收」而不是丢数据。
- **转移期间的暂持**：跨 provider 导出比快照慢，暂持时间更长；与 M37 的 R1 同样处理。
- **旧二进制回滚**：降级到 M37 二进制后，`transfer / restore` 行被跳过不推进；线程上的 `workspace_archive_id` 被忽略，表现为只读线程。再升级后续作。

## 非目标

- provider 离线导出（不唤醒直接从磁盘读）。
- 被忽略文件、系统软件包、运行中进程的保存与恢复。
- 增量 / 去重备份、跨归档共享对象。
- 归档的列表管理页、手动下载归档。
- runner、box、助手的电脑、协调 orb、沙箱、池 / 预构建 orb 的回收或转移。
- 恢复时重跑 setup（D2 建议不做）。

## 实施记录

### S1 orbd 导出 / 导入 / 比对

- 新文件 `internal/orbdrt/wsarchive.go`：本机路由 `GET /workspace/export`、`PUT /workspace/import`、`GET /workspace/inspect`；特性位 `workspace-archive` 进普通 orb 与沙箱的列表（`runtime.go`）；`localapi.go` 挂接路由，沙箱放行 `/workspace/import`、`/workspace/inspect`（导出仍 404），runner 对 `/workspace/` 一律 404。openapi 新增 `WorkspaceArchiveMode`、`WorkspaceArchiveRoot`、`WorkspaceRef`、`WorkspaceTreeEntry(Type)`、`WorkspaceInspect`、`WorkspaceArchiveManifest`、`WorkspaceImportResult`（`make gen`）。
- 新包 `internal/wsinspect`（只依赖 apigen，orbd 与控制面共用）：`Diff(want, got) Mismatch` 按 `mode, root, head, refs, indexTree, status, shallow, threads.<id>, backup, tree` 的顺序给出第一处不一致，`tree` 不一致且两边都带逐项清单时附首个差异路径（`FirstEntryDiff`）；`Mismatch.String()` 为 `field` 或 `field:path`，S5 的错误文本写 `inspect_mismatch:` + 它。不在 Target 列出的文件里，但不与其它步骤冲突。
- `internal/orbdrt/wsarchive_test.go`：`partial_staged`（另含 `.oryn/setup`、未跟踪的可执行文件与符号链接）、`branches_stash`（另含未跟踪的嵌套仓库）、`shallow`、`plain` 四个往返用例，字节级负例（同状态不同内容的 `M` 文件、同长度的未跟踪文件、符号链接改指、去掉可执行位），tar 负例（`../x`、绝对路径、经过符号链接写入、布局之外、硬链接、缺 manifest、线程不符、git 归档缺 `.git`），缺失会话目录、runner 404、沙箱路由、409 单飞、截断的导入不动目标。
- **与计划的出入**（S3 / S5 照此使用）：
  - **manifest 走 HTTP trailer，不是响应头**：清单与打包同一遍计算，响应头发出时还没有结果。`Trailer: X-Oryn-Archive-Manifest` 在读完响应体后可得（`resp.Trailer`），是 base64 的 manifest JSON，**不含 `treeEntries`**（50 万条目时逐项清单约百 MB，不适合放头部）；完整的一份是 tar 最后一个条目 `manifest.json`。S3 若要存逐项清单（用于报出首个差异路径），在写盘时把流同时喂给 `tar.Reader` 取最后一个条目即可。
  - **`WorkspaceInspect` 的形状**：`plainTree` 并入 `tree`，另加 `mode`、`root` 两个字段一起比较（plain 模式下 `head / refs / indexTree / status / shallow` 为空）；`refs` 是 `{name, oid}` 数组；`treeEntries` 只在导出 manifest 与 `inspect?entries=1` 里给出。清单项为 `(path, type, mode, size, sha256 | target)`，符号链接的 `mode` 记 0、`size` 记目标长度；摘要格式写在 openapi 的描述里。`threads[id]`、`backup` 用同一摘要（含符号链接，目录不计）；`~/orb-backup` 不存在时 `backup` 为空串，plain 模式下 `~/workspace` 不存在时 `tree` 为空清单的摘要。
  - **git 环境**：全部 git 命令 `GIT_CONFIG_GLOBAL=/dev/null`、`GIT_CONFIG_NOSYSTEM=1`、`-c core.excludesFile=/dev/null -c core.attributesFile=/dev/null`、`GIT_OPTIONAL_LOCKS=0`：两端家目录配置不同（验收沙箱没有 `~/.gitconfig`），比对只能取决于仓库自己。代价：被用户全局忽略规则排除的文件也会导出；依赖全局配置的过滤器（典型是 git-lfs 的 `filter.lfs.*`）在恢复端因 stat 缓存失效而按原始内容比较，`status` 会不同 → 验收失败、不回收（失败在安全一侧，记入风险）。
  - **`indexTree` 不写源仓库**：`write-tree --missing-ok` 在索引副本上运行，同时 `GIT_OBJECT_DIRECTORY` 指向临时目录、源对象库作 `GIT_ALTERNATE_OBJECT_DIRECTORIES`，否则部分暂存时会往 `.git/objects` 写新树对象。测试断言导出与比对前后源 `.git` 的全部条目（路径、大小、mtime、模式）不变。
  - **`.git/index` 在字节级清单里**：`git diff`（不论可选锁）与带锁的 `git status` 都会刷新索引的 stat 缓存。验收沙箱里导入与比对之间除 orbd 外不能有别的 git 命令；测试里用 `git diff` 比较两端后把索引字节放回去。
  - **导入先全部收进暂存目录**（`~/.oryn/tmp/wsimport-*`，经 `os.Root`），流完整、manifest 校验通过后才动目标：清理（git：目标工作区根上 `ls-files --cached --others --exclude-standard` 列出的文件、全部 `.git`（含嵌套仓库）与因此变空的目录，被忽略的文件保留；plain：`~/workspace` 下全部）→ 把 `repo/` 合并进去（目标里没有的目录整棵改名；挡路的文件或符号链接先删，写入不跟随目标里的符号链接）→ 会话目录与 `~/orb-backup` 整体替换（归档里没有备份目录时删掉目标的）→ 最后设目录权限。截断的流回 400，目标不变。落盘中途出错（盘满等）会留下半导入的目标，由调用方删除或重试，重试会重新清理。
  - **符号链接**：目标原样还原（含绝对路径与指向根外的，归档须与源端逐字节一致）；「穿越的符号链接」按「条目经过包里先放进来的符号链接或文件写入」处理 → 400。此外重复条目、布局之外的条目、硬链接与其它类型一律 400（`/fs/tar` 是跳过并计数）。
  - **错误码**：会话目录不存在 → 400 `session_missing`（导出与比对都是）；导出与导入共用一把锁，另一个在途 → 409 `busy`（比对不加锁）；导出条目超过 50 万 → 发流之前 413 `transfer_too_large`；导入不设字节上限（D3），只限 50 万条目与 manifest ≤ 256 MiB。读不了的文件报错而不是跳过（跳过的文件既不在归档里也不在清单里，比对发现不了）；套接字、管道等特殊文件跳过。
  - 文件清单递归：`ls-files` 列出的是含 `.git` 的目录（检出的子模块、未跟踪的嵌套仓库）时，带上它的 `.git`（目录整棵或 gitdir 文件）并在其中递归同一命令；未检出的子模块目录跳过。会话目录是符号链接时导出它指向的目录，导入后是普通目录。
- 留给后续步骤：控制面的特性常量（同 `orbs.FeatureSwapProbe`）由 S3 在 `internal/orbs` 加 `workspace-archive`；`setupInputsChanged` 比较的是导入前后工作区根的 `setupinputs.Files` 摘要（`setupInputsDigest`）。

### S2 迁移、查询与验收沙箱入口

- 迁移 `0096_workspace_archives.sql` 按第 3 节落地，出入：
  - `automation`、`untrusted` 用 `BOOLEAN`（与 `orbs` 同列一致，生成 `bool`）；`github_identity` 为 `TEXT NOT NULL DEFAULT ''`（与 `orbs.github_identity` 一致，空串 = user）。
  - `workspace_archives.purpose`、`state` 与 `sandboxes.purpose` 加了 `CHECK`（取值同计划）。
- 查询 `queries/workspace_archives.sql`：计划里的通用 `SetWorkspaceArchiveState` 拆成按期望状态条件推进的几条：
  - `SetWorkspaceArchiveExported`（`exporting` → `@state`，写大小、sha256、manifest；`@state = ready` 时同时写 `ready_at`，供 `transfer` 导出即就绪）；
  - `MarkWorkspaceArchiveReady`（`verifying` → `ready`，写 `expires_at`）；
  - `FailWorkspaceArchive`（`exporting / verifying` → `failed`）；
  - `SetWorkspaceArchiveDeleted`（软删）。
  另加 `GetActiveArchiveByOrb`（「维护中」标记，S5 的 `Reclaiming` 用）与 `ClearThreadsArchive`（`Release` 同事务清线程引用）。其余按计划：`CreateWorkspaceArchive`、`GetWorkspaceArchive`、`ListArchivesByState`、`SumArchiveBytes`、`CountThreadsByArchive`、`AttachArchiveToOrbThreads`、`ListExpiredArchives`、`ListReclaimCandidates`、`OrbReclaimAt`、`RebindArchivedThreadsCAS`。
- `ListReclaimCandidates(before)` 返回 `(id, last_activity)`，按 `last_activity` 升序；`OrbReclaimAt(orb)` 返回的是 `last_activity`（调用方加 `reclaim_after`），不要求 `stopped`（提示条用），不符合排除集时无行。两者的排除集写在 SQL 里，逐个有测试。
- `swap_ops`：`CreateSwapOp` 接受可选 `archive_id`（`restore` 建行即写），另加 `SetSwapOpArchive`（`transfer` 导出完成后写）。
- `sandboxes`：`CreateSandbox` 的 `purpose` 可空，缺省 `agent`（既有调用方不改）；`CountLiveSandboxesByOwnerOrb` 只计 `agent`，`CountLiveSandboxes` 计全部。
- `sandboxes.CreateProbe / DestroyProbe`：
  - 与 agent 沙箱共用 `start`（改为接 `startSpec`）与 `awaitReady`；`orbs.Create` 只带 provider、类型与 `network = none`（零凭据）；`owner_thread_id = ''`。
  - 硬寿命取 `min(sandbox.max_lifetime, 2h)`。就绪失败或 ctx 结束时就地销毁。
  - 未知 owner orb 回 `invalid_request`。
  - `DestroyProbe` 只认 `restore_check`，原因记 `restore_check_done`（新值；`Sandbox.destroyReason` 的 openapi 描述留给 S8 补上）。
- 计划之外补的隔离：验收沙箱对 owner orb 里的 agent 不可见（`list` 过滤，`own` 一律回 `sandbox_not_found`，碰不到 exec / cp / extend / destroy）；没有归属线程时不调用 `Changed`。
- 回收器（`reconcileOne`）对 `restore_check`：不看线程归档 / 删除；**也不按空闲回收**（导入大归档期间没有 exec / cp 记活动）；硬寿命、TTL、owner orb 离场（事件与对账两条路径）、创建超时与失联照旧。
- 验收：`go test ./internal/store/... ./internal/sandboxes/ -count=1` 通过（`TestWorkspaceArchivesMigration` 做带数据的 up / down / up 往返；`TestProbeCreate`、`TestProbeQuota`、`TestProbeReap`、`TestProbeNotReady`）；`make check-gen` 干净；`go vet ./...` 通过。

### S3 归档服务（写盘、读盘、比对）

- `internal/orbs/wsarchive.go`：特性常量 `FeatureWorkspaceArchive = "workspace-archive"`、`WorkspaceManifestTrailer`；三条路由的薄封装 `WorkspaceExport(ctx, orb, threads) (*http.Response, error)`（200 的流式应答，读完响应体后 `resp.Trailer` 有 manifest）、`WorkspaceImport(ctx, orb, body) (WorkspaceImportResult, error)`（分块上传）、`WorkspaceInspect(ctx, orb, threads, entries) (WorkspaceInspect, error)`。先查 link 与特性（无 link → `ErrOrbNotReady`，未声明 → `ErrOrbdOutdated`，都不发请求），不唤醒；非 2xx 返回新的 `*orbs.OrbdError{Status, Code, Message}`。
- 新包 `internal/wsarchive`，`New(Config{Dir, Box, Now, MaxTotalBytes func() int64}, st, orbs)`（计划里的 `sb`、`th` 依赖与 `Tick` 留给 S5 加）。接口（与计划的出入：导出拆成两步，`Usage` 不返回 apigen 类型）：
  - `Begin(ctx, orb, purpose)`：写 `exporting` 行（即「维护中」标记；同一 orb 已有 `exporting / verifying` → `ErrBusy`，orb 不存在或已删除 → `ErrOrbGone`），同一事务里记下来源 orb 的 `provider_id / type / github_identity / automation / untrusted / project_id` 与 `desktop_state`（`{profileId, profileMode, egressOverride}`，来自 `orb_desktops` 的 `profile_id / profile_mode / proxy_override`；没有桌面行 = `{"profileId":""}`，显式无 Profile）。S5 在维护唤醒**之前**调用它。
  - `Write(ctx, archive, threads)`：导出并落盘，`reclaim` → `verifying`、`transfer` → `ready`。`Export(ctx, orb, threads, purpose)` = `Begin` + `Write`（S7 用）。
  - `Import(ctx, archive, orb)`（只接受 `verifying / ready`）、`Inspect(ctx, orb, threads)`、`Check(ctx, archive, orb) (wsinspect.Mismatch, error)`（S5 验收与 S6 恢复的比对：先不带清单比；`tree` 不同时再取恢复端清单、从归档文件解出源端清单，报出首个差异路径，`Mismatch.String()` 即 `tree:<路径>`）。
  - `Fail(ctx, archive, code, msg) (bool, error)`（进行中的归档置 `failed` 并删文件；S5 的 `verify_failed`、`user_activity` 用）、`Release(ctx, archive) error`、`Recover(ctx) error`、`UnderQuota(ctx) (bool, error)`、`Usage(ctx) (Usage, error)`；`Manifest(row)`、`Desktop(row)` 解出行里的 JSON（S6 恢复用）。
- 写盘：`<id>.tmp` 以 `O_EXCL`、`0600` 创建 → `SealStream(tmp, "workspace-archive/"+id)` → 明文同时进 sha256 与一个并行的 `tar.Reader`（校验流是完整的 tar、`manifest.json` 是最后一个条目并取出它）→ 校验 tar 里的 manifest 去掉 `treeEntries` 后与 trailer 的那份逐字节相同、线程集合与请求相同 → `Close` → `fsync` → `rename` 到 `<id>.oss` → `fsync` 目录 → 事务里推进行。**行里的 `manifest` 存 trailer 那份**（含源端 `WorkspaceInspect`，不含逐项清单；50 万条目的清单约百 MB，不进库），逐项清单只在归档文件里，`Check` 在 `tree` 不一致时才解密读取。`size_bytes` 是密文字节数，`content_sha256` 是明文 tar 的 sha256。
- 总量上限（`MaxTotalBytes`，服务器装配为 `opsconf.Conf.Current().Workspace.ArchiveMaxTotalBytes()`，每次判定时读取）：`Write` 开始前已用 ≥ 上限 → 不联系 orb，`failed(quota_exceeded)`；写盘时密文超出剩余额度即中止（不先写满磁盘）；提交事务里再算一次「其它归档 + 本次 > 上限」→ `failed(quota_exceeded)`、删文件。三处都返回 `ErrQuotaExceeded`，`transfer` 同样适用。`UnderQuota` 给 S5 的预检（超限不唤醒）。
- 失败与中止：其余错误（含 ctx 取消）→ `failed(export_failed)`，提交用 `context.WithoutCancel`；临时文件与归档文件都不留。写盘期间行被别处结束（`Fail` / `Release`）→ 提交时 0 行，删文件，返回 `ErrAborted`。`Recover`（服务器启动时、任何导出之前同步调用）：`exporting` 行一律 `failed(export_interrupted)`，删目录里全部 `wsa_*.tmp`，以及不属于 `verifying / ready` 行的 `wsa_*.oss`（改名后来不及提交的、`Release` 删文件失败的）。
- 读盘：`OpenStream` 解密，边读边算 sha256，到结尾不符就以错误代替 EOF；解密失败（篡改、截断）同样在 orbd 读到结尾前中止请求——orbd 先把整包收进暂存目录，目标不变。两者都返回 `ErrCorrupt`；orbd 应答成功却没读到结尾也算失败。
- `Release`：一个事务里 `SetWorkspaceArchiveDeleted` + `ClearThreadsArchive`，再删文件（失败留给下次 `Recover`）；重复释放无操作，任何状态都能释放。
- 查询新增两条（`make gen`）：`WorkspaceArchiveUsage`（`exporting / verifying / ready` 的个数与字节，同 `SumArchiveBytes` 口径）、`ListRecentArchiveFailures(limit)`。`Usage{Count, TotalBytes, LimitBytes, UnderQuota, LastFailures[]{ArchiveID, OrbID, Purpose, Code, Error, At}}`，`At` 取 `started_at`（表里没有失败时刻），至多 5 条、新的在前；S8 的 `WorkspaceArchiveUsage.reclaimable`（候选数）由 S5 的候选查询提供，不在这里。
- 服务器：`Server.WorkspaceArchives`，在沙箱之后构造（目录 `data_dir/workspace-archives/`，`0700`），构造后同步 `Recover`；没有启动任何循环。
- 发现的行为（S5–S7 注意）：控制面中止导出（ctx 取消、超额、tar 不合格）后，link 流的 `Close` 只半关闭写方向，orbd 的导出处理器要等到流控窗口写满、本机 API 的滚动写超时（60s）才失败退出，期间这台 orb 的 `/workspace/export|import` 回 409 `busy`。中止导入则没有这个问题（orbd 读到截断立即 400）。重试同一台 orb 的导出要能容忍这段 409。
- 验收：`go test ./internal/wsarchive/ -run TestExportImport -count=1`：假 orbs 经 net.Pipe 的 link 连两台普通模式的真实 orbdrt（S1 的路由与 tar），`RoundTrip`（密文不含明文标记、`0600`、`size_bytes` = 文件大小、`content_sha256` = 解密后明文的 sha256、manifest 与源端比对项一致、导入后 `Check` 一致、同长度改写未跟踪文件后为 `tree:u.txt`、`ErrBusy`、`transfer` 即 `ready`）、`Tamper`（改一个密文字节、截断末尾、记录的 sha256 不符 → `ErrCorrupt` 且目标不变，复原后导入成功）、`Interrupted`（ctx 取消 → 只剩 `failed(export_failed)` 行、目录为空；写盘期间被 `Fail` → `ErrAborted`、不留文件）、`Restart`（`exporting` → `failed(export_interrupted)`，残留与孤儿文件被清，`ready` 归档保留且可导入）、`Quota`（不限、已满不联系 orb、余量不足中止、`Usage` 的计数 / 字节 / 失败列表、释放后不再计入）、`Release`（删文件、软删、清线程引用、重复释放、释放后 `ErrState`）；`internal/orbs` 的 `TestWorkspaceArchiveCalls`。

### S4 配置与运维参数

- `internal/config` 新增 `Workspace` 段（`orynd.yaml` 的 `workspace:`），默认 `reclaim_after = 168h`、`reclaim_notice = 72h`、`archive_retention = 0`、`archive_max_total_gb = 200`；`Workspace.validate` 进 `opsErrors`（所以 `Validate` 与 `ValidateOps` 都校验）：四项不能为负，`reclaim_after > 0` 时 `reclaim_notice` 须严格小于它。另加 `Workspace.ArchiveMaxTotalBytes()`（0 = 不限），与 `Snapshots.MaxTotalBytes` 对称。
- `opsconf.Fields` / `ref` 加四键：`workspace.reclaim_after`（`reclaimAfterMs`）、`workspace.reclaim_notice`（`reclaimNoticeMs`）、`workspace.archive_retention`（`archiveRetentionMs`）为 `KindDurationMs`，`workspace.archive_max_total_gb`（`archiveMaxTotalGb`）为 `KindGB`。可覆盖键由 12 个变为 16 个。
- openapi：`OpsSettings.workspace`（必填，四字段 `minimum: 0`，0 的含义写在描述里）与 `OpsSettingsPatch.workspace`（可空）；`internal/api/ops_settings.go` 的 `opsSettings` 填这四项。没有新接口，`apipolicy_test.go` 的计数不变。
- 服务器设置页（`ServerSettings.tsx`）加「工作区回收」分组：释放时长（天）、到期前提示（小时）、工作区备份保留期（天）、备份总量上限（GB），说明里写明各自 0 的含义。出入：保留期变短的二次确认原先按单位（`days`）判定，改为 `NumberSpec.shortenBody`（文案键）显式标记；备份保留期也走确认（0 = 跟随线程按无穷大比较，从 0 改成定期视为变短），文案说明超期备份会被删、线程不能再恢复工作区；释放时长不确认（回收可恢复）。
- mock 同步四个键并做 `reclaim_notice < reclaim_after` 的叠加校验；中英文案；用户文档 `reference/config/orynd-yaml.md` 加 `workspace` 一节，`admin/install/control-plane.md` 与 `docs/deploy.md` 的可覆盖键表 / 键数同步。
- 本步只有配置链路，回收、提示条、保留期到期都在 S5 落地。S5 取值：`opsconf.Conf.Current().Workspace`（无锁）；热更新用 `Conf.Subscribe(func(config.Orynd))`（`Apply` 成功后持锁同步回调，回调里不得再 `Apply`），像 `orbs.Service.SetOps` 那样存进 atomic，下一轮对账读取。
- 验收：`go test ./internal/config/ ./internal/opsconf/ ./internal/api/ ./internal/coord/ -count=1`（`TestWorkspaceConfig`、`TestValidateOps`、`TestWorkspaceOverrides`、`TestParsePatch`、`TestOpsSettings`）、`go vet ./...`、`make lint-spec`、`make check-gen`、`web` 下 `bun run check` 与 `bun run test`（`ServerSettings.test.tsx` 新增四项读写与 0 值说明、备份保留期确认、提示不短于释放时长被拒）通过。

### S6 恢复

- 状态机（`internal/threads/swap.go` + 新文件 `workspace.go`）：`SwapKindRestore`，`SwapStageImport`；`restore` 的阶段 `create_orb → import → probe → rebind → done`，行直接以 `create_orb` 写入（没有 `quiesce`：来源 orb 已删除，线程本就静止）。`runSwap` 开始推进 `restore`（含重启续作）时先 `markRestoring`；`swapCreateOrb` 的 `restore` 分支取 `workspaceTarget`，目标与 `swap_ops.to_orb_id` 同事务写入（`CreateParams.SwapOp`，重启不建第二台）；`swapImport` 调 `WorkspaceArchives.Import`，导入结果 `setupInputsChanged` 为真时推 D2 的 notice；探测沿用 M37 的 `swapProbe`；`swapRebind` 对 `restore` 转到 `restoreRebind`；`failSwap` 对 `restore` 转到 `failRestore`。
- 受理：`startRestore(archive, by)`，事务里先查 `GetActiveSwapOpByOrb(归档的 orb)`（`swap_ops_active_from` 保证一台 orb 只有一次未结束的搬迁）：已有同一归档的恢复就加入，否则写行与 `swap_op_threads`（`ListThreadsByArchive`：`orb_id` 为空、仍指向归档的线程，含已归档的）。归档不是 `ready` 或没有线程 → `no_orb`。目标规格 `restoreTarget`：沿用归档的 provider / 类型，provider 停用、不存在、是 runner / 协调宿主或类型已不在类型表里时取空（`orbs.Create` 按项目默认解析）。
- 与计划的出入：计划里的单一入口 `restoreOrNoOrb` 拆成三个函数，按入口语义分别接入：
  - `restoreGateLocked`（`Command`、`commandWithAttachments`）：消息类命令（`heldCommands`，与 M37 暂持同一分类）暂持进 `startup_frames`（复用 `holdLocked` 与逐帧投递凭据），然后 `beginRestoreLocked` 启动或加入恢复；其余命令回 `workspace_restoring` / `workspace_saved`。改绑已提交、内存还没交接时也暂持（`rebound` 放出）。
  - `wakeRestore`（`Wake`）：启动或加入恢复。
  - `noOrbErr`（`call`、`UIResponse`、`waitAgentReady`、`Fork`）：不触发恢复，回 `workspace_saved` / `workspace_restoring` / `no_orb`。
  - 恢复启动失败只记日志：消息已持久化，下一条消息或 `POST …/workspace/restore` 会再启动。
- 线程状态：`thread.restoring` 为真时报 `provisioning`。先标记、再启动，所以很快失败的恢复不会被标记覆盖。`pendingStartup` 对没有 orb 的线程只把暂持帧挂回 `swapHeld`，不放出。
- 改绑 `restoreRebind`：在一个事务里依次执行：
  1. `CountThreadsByArchive`、`ListThreadsByArchive`；
  2. `RebindArchivedThreadsCAS`，行数必须等于计数，否则 `threads_changed`（并发删除线程会让两者一起变小）；
  3. 软删归档行，`FinishSwapOp(rebind → done)`，`MarkFromReleased`（来源 orb 早已删除，不交给 `retainSweep`）。

  事务提交后删除归档文件；`rebound` 把各线程改指到新 orb、清掉 `restoring`、放出暂持帧并启动 agent。恢复不调用 `HandOver`：旧 orb 已经不存在，桌面状态在建 orb 时显式写入。
- 桌面状态（`workspaceTarget`）：从归档的 `desktop_state` 解出 `{profileId, profileMode, egressOverride}`。
  - `profileId` 为空表示显式无 Profile：不调用 `ResolveForNewOrb`，`BrowserProfileID` 留空。
  - `profileId` 非空且 Profile 仍存在：以显式指针调用 `ResolveForNewOrb`，模式原样传入。
  - Profile 已被删除：以无 Profile 恢复，并推 notice。
  - 出口覆盖经新字段 `orbs.CreateParams.EgressOverride` / `threads.OrbCreate.EgressOverride`，在 `insertOrb` 里与 orb 同一事务写入 `orb_desktops.proxy_override`；指向的代理已被删除时去掉覆盖并推 notice。
  - `github_identity`、`automation`、`untrusted` 取归档行（契约 10）。恢复从不认领预热池；`Untrusted` 由 `orbs.Create` 拒绝选用项目快照（契约 11）。
  - 不可信归档记录了 Profile 时，在建 orb 之前以 `untrusted_profile` 失败。
- 失败 `failRestore`：删除已建的目标 orb，归档保留；每个线程以 `restore_failed: <code>: <详情>` 进 error（`markFailed`），暂持帧留在 `startup_frames`，下一次恢复成功后恰好下发一次。错误码新增 `SwapFailImport = import_failed`、`SwapFailUntrustedProfile = untrusted_profile`、`SwapFailThreadsChanged`（沿用 M37）。
- 视图：`Thread.workspace`（`workspaceView`，`threadAPI` 与 `List` 填充）。线程没有 orb 且挂在 `ready` 归档上时给出 `saved`；该归档最近一次恢复（新查询 `GetLatestSwapOpByArchive`）未结束时为 `restoring`，失败时为 `restore_failed` 并带 `errorCode` / `error`。`OrbSwap.ArchiveID` 取 `swap_ops.archive_id`。
- 新查询（`make gen`）：`ListThreadsByArchive`、`GetLatestSwapOpByArchive`。`threads.WorkspaceArchives` 接口只有 `Get`、`Import`、`Release`（由 `wsarchive.Service` 实现）。服务器在 `SetHandOver` 之后、`StartSwaps` 之前调用 `SetWorkspaceArchives`。
- 顺带修掉 S3 记下的问题：控制面中途放弃导出后，同一 orb 会在约 60 秒内一直回 409 `busy`。`orbdrt.rollingConn`（`newRollingConn`）的读方向读到对端关闭（EOF 或其它非超时错误）后，立即把写截止时间设为现在，后续写一律返回 `errPeerClosed`，导出处理器随即退出。`TestExportImportInterrupted` 改为导出一个超过 yamux 流控窗口的文件，并断言放弃后立即重试同一 orb 不再得到 `busy`。
- 测试辅助：`threadstest` 新增 `harness_ws.go`（`wsarchive.Orbs` 的替身：导出把 `$HOME` 下的会话目录与 `~/workspace` 打成 S1 布局的 tar，导入解回去；`FailImport`、`SetupChanged`、`Exports`、`Imports`），`Creates` / `ClaimPools` 记录建 orb 参数与认领池调用；`Create` 的 `Provider` 按 id 或名字解析。
- 验收：`go test ./internal/threads/ -run TestRestore -count=1` 通过，各测试覆盖：
  - `TestRestoreMessage`：消息暂持，恢复后恰好下发一次；已归档的兄弟线程挂到同一台新 orb。
  - `TestRestoreRestartResumes`：恢复中重启后续作，不建第二台 orb，消息不丢不重。
  - `TestRestoreFailures/import|probe`：目标 orb 被删、归档仍 `ready`、线程 error、`workspace.state = restore_failed`；`RestoreWorkspace` 重试成功。
  - `TestRestoreNoOrbCases`：归档过期时 `no_orb`，`Fork` 回 `workspace_saved`。
  - `TestRestoreThreadDeletedDuringRestore`、`TestRestoreRebindCASMismatch`：覆盖 CAS 行数校验。
  - `TestRestoreDesktopState/a|b|c|d`：桌面状态不重新继承。
  - `TestRestoreSetupInputsNotice`。

  M37 的 `TestSwap*` 原样通过（`TestSwapRecoverSkipsUnknown` 仍用 `transfer` / `export` 作为未知值）。

### S8（契约部分）

- openapi（`make gen`）：
  - `OrbSwapKind` 追加 `transfer`、`restore`，`OrbSwapStage` 按阶段顺序插入 `export`（`snapshot` 之后）、`import`（`create_orb` 之后），`x-enum-varnames` 补 `OrbSwapKindTransfer / OrbSwapKindRestore`、`OrbSwapStageExport / OrbSwapStageImport`；描述列出四种 kind 各自的阶段序列。
  - `OrbSwap.archiveId?`（新 `WorkspaceArchiveId`，`^wsa_[0-9A-Z]{26}$`）：`transfer` 在 `export` 完成后给出，`restore` 为被恢复的备份；`errorCode` 追加 `export_failed`、`import_failed`、`quota_exceeded`、`untrusted_profile`；`fromOrbId` / `toOrbId` / `cancellable` 写明 `restore` 的含义（来源 orb 已删除、恒不可取消）。
  - `OrbSwapRequest.provider` 去掉 M37 的限制说明；`swapOrb` 描述写明跨 provider 热换的流程与不随迁的内容，`swap_cross_provider` 改为「控制面尚不支持跨 provider 时」返回（S7 落地前 `SwapOrb` 仍拒绝，契约不用再改）。
  - `Orb.reclaimAt?`、`Orb.reclaimNoticeAt?`（`TimestampMs`）；`Thread.workspace?: ThreadWorkspace{state: ThreadWorkspaceState(saved | restoring | restore_failed), archiveId, savedAt, sizeBytes, expiresAt?, errorCode?, error?}`（`readOnly`，随 index.patch 推送）。
  - 新操作 `POST /api/v1/threads/{id}/workspace/restore`（`restoreThreadWorkspace`，202 `OrbSwap`；已有未结束的恢复时返回那一条；线程有 orb → 409 `conflict`，没有可恢复的备份 → 409 `no_orb`）与 `GET /api/v1/workspace-archives/usage`（`getWorkspaceArchiveUsage`，tag `orbs`）→ `WorkspaceArchiveUsage{count, totalBytes, limitBytes(0 = 不限), reclaimable, lastFailures[]}`，`WorkspaceArchiveFailure{orbId, archiveId?, purpose(WorkspaceArchivePurpose: reclaim | transfer), errorCode, error?, at}`（新的在前，至多 10 条；`quota_exceeded`、`no_sandbox` 在写归档之前跳过，没有 `archiveId`）。
  - `Error.code` 描述加 `workspace_saved`、`workspace_restoring`（均 409）；`ThreadState` 的 `provisioning` 含「工作区正在恢复」；`ThreadError` 写明恢复失败为 `agent_failed`、reason 以 `restore_failed:` 开头（与 `markFailed` 一致；`cause` 未加新值，归类仍为 `unknown`）；`Sandbox.destroyReason` 补 `restore_check_done`（S2 留下的）。
- 两个新操作暂由 `apigen.Unimplemented` 返回 501；新字段暂不填。
- `internal/api/threads.go` 的 `threadErrStatus` 登记 `"workspace_restoring"`、`"workspace_saved"` → 409，**用字符串字面量**：S6 在 `internal/threads` 定义 `CodeWorkspaceRestoring` / `CodeWorkspaceSaved` 后把这两处换成常量。测试 `TestWorkspaceErrorStatus`（`workspace_internal_test.go`）。
- `apipolicy.go`：`restoreThreadWorkspace` → `opWrite` + `guardThread`（与 `wakeThread` 同级：恢复不丢数据，备份保留到成功），`getWorkspaceArchiveUsage` → `opRead`（域 `orbs`）；`swapOrb` 的确认卡正文补跨 provider 不随迁的内容；`threads` / `orbs` 两个域说明补一句。计数：`apipolicy_test.go` read 146→147、write 92→93；`skill_test.go` 可用操作 306→308；`apispec_test.go` 路由 450→452。
- CLI：`oryn orb swap` 的 `--provider`（M37 已支持并原样转发）改写说明，`Use` / `Short` / `Long` 写明跨 provider；`printOrbSwap` 在有 `archiveId` 时多一行 `archive`。新增 `oryn thread restore <id> [--json]`（`newThreadRestoreCmd`，复用 `orbSwapRequest` / `printOrbSwap`；orb 内不可用，访问令牌模式由既有闸门拒绝）。测试 `TestThreadRestore`（请求方法、路径、空请求体、两列输出、`--json` 原样输出、409 错误码带回、缺参数与 orb 内不发请求）、`TestOrbSwapTransfer`。用户文档 `reference/cli/orb.md`、`reference/cli/thread.md` 同步（手改，与 `--help` 输出一致）。
- agent 指引：`oryn-orb.ts` 的环境说明加保存 / 恢复的范围与 `~/orb-backup/` 约定；`oryn-setup/SKILL.md`「orb 是什么样的」加一条：依赖须能由 setup 重建，导入后不重跑 setup（D2）。
- 留给处理器接线（S5 / S6 / S7）：`RestoreThreadWorkspace`（`threadsSvc` → 恢复入口，`OrbSwap` 转换沿用 `orbswap.go`）、`GetWorkspaceArchiveUsage`（`wsarchive.Usage`）、`Orb.reclaimAt / reclaimNoticeAt`（`wsarchive.ReclaimAt` + opsconf 的 `reclaim_notice`）、`Thread.workspace`（线程 `workspace_archive_id` → 归档行 + 恢复状态）、`OrbSwap.archiveId`（`swap_ops.archive_id`）；`threads` 包的两个错误码常量；`coord/filetools.go`、`coord/orbmethods.go` 的 `workspace_saved`；`SwapOrb` 去掉 `swap_cross_provider`。
  - `GetWorkspaceArchiveUsage` 的映射：S3 的 `wsarchive.Usage` 返回包内类型 `Usage{Count, TotalBytes, LimitBytes, UnderQuota, LastFailures []Failure{ArchiveID, OrbID, Purpose, Code, Error, At}}`（口径同 `SumArchiveBytes`），处理器逐字段转成 `apigen.WorkspaceArchiveUsage`（`Code` → `errorCode`，空 `ArchiveID` / `Error` 省略）；`reclaimable` 不由 S3 提供，取 S5 的候选查询（`ListReclaimCandidates(now − reclaim_after)` 的行数，`reclaim_after = 0` 时为 0）。
- 验收：`make lint-spec`、`make check-gen`、`go test ./internal/coord/ ./internal/api/ -count=1`、`env -u ORYN_THREAD_ID go test ./cmd/oryn/ -count=1`、`go test ./internal/orbdrt/ -run 'Prompt|Asset|Skill' -count=1`、`go vet ./...`、`web` 下 `bun run check` 通过。

### S3 遗留：放弃导出后 `busy`

- 根因：yamux v0.1.2 没有 RST 接口，控制面中途放弃（提前关响应体、ctx 取消）时 link 流的 `Close` 只发 FIN；orbd 的处理器照常写，要等流控窗口写满后的 60s 滚动写超时才失败，期间同一 orb 的 `/workspace/export|import` 回 409 `busy`。
- 修法（link 层）：新增 `link.NewHTTPServerConn(st, writeTimeout)`，orbd 把 fs 流交给本机 `http.Server` 前包一层（取代 `orbdrt` 的 `rollingConn`）：滚动写超时照旧；**读到对端 FIN 即视为放弃**——写截止时间拨到过去，阻塞中的写立即失败，之后的写直接返回 `ErrPeerAbandoned`。控制面的 `http.Transport` 等应答时从不半关闭，所以处理器运行期间读到 EOF（`http.Server` 的后台读会读到）只可能是放弃；其它流（沙箱 `cp` 等依赖半关闭的）不受影响。
- 测试：`internal/link` 的 `TestHTTPServerConnAbandon`（真实 `http.Server` / `Transport` 经 link，服务端写 32 MiB，客户端读 64 KiB 后放弃，服务端的写 5s 内失败）；`TestExportImportInterrupted` 改为放弃后 2s 内在**同一台** orb 上重新导出成功（原先换到另一台 orb 规避）。去掉 EOF 分支后两条都失败。

### S5 回收

- `internal/wsarchive/reclaim.go`：
  - `EnableReclaim(ReclaimOrbs, Probes)`（`*orbs.Service`、`*sandboxes.Service`）、`SetWorkspace(config.Workspace)`（opsconf 订阅；从未设置 = 全 0、不回收）、`Run`（先 `interrupted` 收尾，再每 `Tick` 一轮：`applyRetention` → `expire` → `reclaimNext`）。`Config` 新增 `Tick`（60s）、`WakeTimeout`（10m）、`RetryAfter`（24h）。
  - `reclaimNext`：候选（`ListReclaimCandidates(now − reclaim_after)`）里取第一台不在退避期的；预检总量（`UnderQuota`）与沙箱（`ProbeAvailable`，新加在 `internal/sandboxes`：沙箱启用且任一后端有在线、声明沙箱能力的 provider），不满足记一条**内存里**的跳过（`quota_exceeded` / `no_sandbox`，同 orb 同原因只留最新），不唤醒、不写行。
  - `reclaim`：`Begin`（维护标记）与登记任务在同一把锁下 → 复核 orb 仍是 `stopped`（列候选与写标记之间被唤醒 → `Release` 标记，不算失败）→ `orbs.Wake` → 等 `ready` 且 link 声明 `workspace-archive` → `Write` → `verify`（`CreateProbe` → `Import` → `Check` → `DestroyProbe`，不一致 = `verify_failed` + `inspect_mismatch:<字段>[:<路径>]`；建不出沙箱 = `no_sandbox`）→ `orbs.DeleteIf(orb, commitCheck)`。
  - `commitCheck`（orb 进入 `deleting` 的同一事务）：归档仍 `verifying`、线程集合与 manifest 相同、每个线程 `last_message_at ≤ started_at`、`orbs.last_agent_activity_at ≤ started_at`；全部满足才 `MarkWorkspaceArchiveReady`（`expires_at` = 保留期 > 0 时 now + 保留期）+ `AttachArchiveToOrbThreads`，否则不写任何东西、归档 `failed(user_activity)`、orb 照常。`startedAt` 取归档行的 `started_at`（维护唤醒之前），比计划的「唤醒后记」更严。
  - 失败（唤醒、导出、超额、验收、删盘提交出错）：归档 `failed`、`Pause(stop)`、这台 orb `RetryAfter` 内不再试（只在内存；导出后超额同样退避，否则每轮都会重导一遍）。唤醒失败用 `export_failed`（错误文本 `maintenance wake: …`），不另立错误码。
  - `AbortReclaim`：只认本进程在跑的回收任务（内存查找，命令入口每次调用也不读库）；置 `failed(user_activity)` 并取消任务的 ctx，之后回收方不让 orb 停机。`transfer` 行不受影响。计划写的「`failed` 后再 `Release`」未照做：`Fail` 已删文件，`failed` 行留着给 `lastFailures` 看。
  - `Reclaiming`：读库，不分用途（`transfer` 的导出也算维护中，与 S7 约定）。
  - `interrupted`：上次进程留下的 `verifying` 回收归档 → `failed(export_interrupted)` + `Pause(stop)`；`exporting` 的仍由 `Recover` 处理（orb 不主动停机，维护标记撤掉后由空闲链路冻结、停机）。
  - 到期：`ListExpiredArchives` → `Release`；保留期变化（含首次）时 `SetReclaimArchiveExpiry` 按 `ready_at + 新保留期` 重算全部 ready 回收归档（0 = NULL），调大调小都重算。
  - `ReleaseIfUnused(archive)`：ready 回收归档没有线程引用时 `Release`。**出入**：不论保留期是否为 0 都释放（保留期 > 0 时取「到期」与「线程全删」先到者：没有线程的归档无从恢复）。
  - `ReclaimAt` / `ApplyReclaim`（`Orb.reclaimAt` = `OrbReclaimAt` + `reclaim_after`；`reclaimNoticeAt` = 它 − `reclaim_notice`，0 不给）、`Reclaimable`；`Usage` 增 `Reclaimable`，`lastFailures` 合并失败行与内存跳过、按时刻倒序取 10 条（`failureLimit` 5 → 10，对齐 openapi）。
- 新查询 `SetReclaimArchiveExpiry`（`make gen`）。
- `internal/orbs`：`EvaluateIdle` 跳过有 `exporting / verifying` 归档的 orb（直接读库，不加钩子）；新 `DeleteIf(orb, check)`（有专属归属的 orb 不删、在途搬迁回 `ErrSwapping`，其余同 `deleteIf`）。
- `internal/threads`（`reclaim.go` + 最小钩子；接口 `Reclaimer{Reclaiming, AbortReclaim, ReleaseIfUnused, ApplyReclaim}`，`SetReclaimer`）：
  - `handleOrbEvent` 就绪分支在 `Reclaiming` 时直接返回（不 `scheduleStart`）；原循环抽成 `startOrbThreads`。
  - `abortReclaim`：`command`（非只读查询）与 `commandWithAttachments` 在入队之前、`Wake` 在唤醒之前同步调用；`wake()` 的后台任务里再调一次兜住其余入口（`UIResponse`、`Create` 挂已有 orb 等）。取消成功且 orb 已就绪时补 `startOrbThreads`。`Deliver` 经 `command`。
  - `deleteThread` 在删行事务里取 `workspace_archive_id`，提交后 `ReleaseIfUnused`；`orbAPI` 经 `ApplyReclaim` 填回收时刻。
- `internal/api`：`area.WorkspaceArchives *WorkspaceArchivesDeps{Service}`；`GetWorkspaceArchiveUsage`（未配置 501；空 `archiveId` / `error` 省略）；`orbView` 填 `reclaimAt / reclaimNoticeAt`。
- `internal/server`：`Recover` 之后 `SetWorkspace(当前生效值)`、`EnableReclaim(s.Orbs, s.Sandboxes)`、`Threads.SetReclaimer`；opsconf 订阅里 `SetWorkspace`；`go WorkspaceArchives.Run`；API 依赖。
- 已知的窄窗口：命令在 `abortReclaim` 之后、入队之前恰好赶上删盘提交时，内存队列里的消息落在已删的 orb 上（删盘事务只看库）。命令入口先取消再入队已把窗口缩到这一步之内；之后的处理由 S6 的恢复入口接手（线程无 orb 有归档 → 恢复）。
- 验收：`go test ./internal/wsarchive/ -run TestReclaim`（`HappyPath`、`NotDue`、`Quota`、`NoSandbox`、`VerifyMismatch`、`UserActivity`、`Retention`、`FollowThreads`、`Exclusions`、`RestartInterrupted`、`TransferMaintenance`；真实 orbdrt 两台，验收沙箱即第二台）、`go test ./internal/threads/ -run TestReclaim`（`MaintenanceWake`、`WakeAborts`、`DeletedOrbKeepsArchive`、`OrbView`；threadstest harness + fakeomp）、`internal/orbs` 的 `TestReclaimIdleSkipsMaintenance`、`TestReclaimDeleteIf`，`internal/sandboxes` 的 `TestProbeAvailable`，`internal/api` 的 `TestWorkspaceArchiveUsageAPI`、`TestWorkspaceOrbReclaimAtAPI`。
- 变异证据（逐条注入、跑一次、还原）：验收比对不一致仍删盘（`verify` 里忽略 `!m.OK()`）→ `TestReclaimVerifyMismatch` 失败；就绪事件不看 `Reclaiming` → `TestReclaimMaintenanceWake` 失败；删盘复核不看 `last_message_at` → `TestReclaimUserActivity` 失败；`AbortReclaim` 恒为否 → `TestReclaimUserActivity` 失败；命令入口与 `wake()` 两处都不取消 → `TestReclaimMaintenanceWake` 失败（只去掉命令入口那处会被 `wake()` 的兜底掩盖，测试仍过）；候选 SQL 去掉 `o.box = 0` → `TestReclaimExclusions` 失败。

### S9（前端）

- 只依赖 S8 的契约（`schema.d.ts`），后端处理器未接线前全部经 mock 演示；第 14 节文档不在本次提交。
- 提示条（`lib/env-banner.ts`、`EnvBanner.tsx`）：新增 `restore_failed`、`workspace_saved`、`reclaim_soon`。优先级：恢复失败 → 已保存（含恢复中）→ orb 失败 → agent 没能启动 → setup / resume 失败 → 即将释放 → setup 过慢 → 缺少配置。
  - 线程带 `workspace` 时在「orb 为 deleted / deleting 返回空」之前就只给工作区那一条（orb 已删除时仍出）。
  - 恢复失败压过同时出现的 `agent_failed`（reason 以 `restore_failed:` 开头），「重试」走 `restoreThreadWorkspace` 而不是 `wake`。
  - `workspace_saved` 不可关闭（`isPersistentBanner`），恢复中换成转圈与「暂存的消息会自动发送」，否则带「立即恢复」；未知的 `ThreadWorkspace.state` 按已保存显示。
  - `reclaim_soon`：`reclaimAt` 与 `reclaimNoticeAt` 都在且 `reclaimNoticeAt ≤ now` 才出（服务端在 `reclaim_notice = 0` 时省略后者），可关闭，关闭键 `reclaim:<reclaimAt>`（活动推迟到期后再出）；`reclaimNoticeAt` 在未来时组件到点重渲染一次。
- 信息面板（`InfoPanel.tsx`）：`!orb` 且有 `workspace` 时显示工作区备份块（状态、保存时间、大小、保留到 / 跟随线程、恢复失败原因，立即恢复 / 重试）；有 orb 时 `Orb.reclaimAt` 显示为一行「无活动到 … 将保存并释放」。`SwapNotice` 给 `transfer`、`restore` 各自的进度 / 失败文案，`restore` 失败不给「再试一次…」（重试在提示条与备份块）。
- 输入区：线程有 `workspace` 时不再只读（`ThreadPage` 的 `orbGone` 排除它）；发出的消息进排队条标「恢复后发送」，三种状态（含 `restore_failed`，再发一条即重试）都按暂存处理，命令应答时限 `RESTORE_HOLD_TIMEOUT_MS`（3h）；没有在跑的 agent，引导按普通 `prompt` 发。乐观队列的 `held` 由布尔改为原因 `"swap" | "restore"`，排队条的 `data-queue-held` 随之是原因。
- 更换 Orb 对话框：类型按 provider 分组（当前在前，其它在线、未停用、有类型的在后，带「跨 provider」标记）；选中其它 provider 时紧跟目标列表出现「会丢的东西」（第 8 节六项），请求体带 `provider`，同 provider 仍只发 `{type}`。`lib/orb-swap.ts` 补 `export` / `import` 阶段与 `export_failed`、`import_failed`、`quota_exceeded`、`untrusted_profile` 失败码。
- 服务器设置：「工作区回收」分组末尾加只读的「备份用量」行（`useWorkspaceArchiveUsage`）：已用 / 上限（0 = 不限）与量表、份数与待释放环境数、最近至多 3 条失败（原因文案 + 相对时间，详情在悬停）；改运维参数后连带重取用量。
- 新错误码文案 `workspace_saved`、`workspace_restoring`；`swap_cross_provider` 改写为「服务器暂不支持」。i18n 新增 `envBanner.*`、`workspace.*`、`orbSwap.{introCross,crossProvider,lost*,transferProgress,restoreProgress,restoreFailed}`、`serverSettings.usage.*`。
- mock：第二个 provider `fc`；三个线程（即将释放、已保存、恢复失败）；`POST threads/{id}/workspace/restore`（同一归档的线程一起 `restoring` → `create_orb → import → probe → rebind` → 改绑新 orb）、保存态的消息类命令暂存并触发恢复、`wake` 触发恢复、`fork` 回 `workspace_saved`；`GET workspace-archives/usage`；热换跨 provider 走 `transfer`（`export` 后给出 `archiveId`）。
- 对后端的依赖假设：恢复期间推送线程 `workspace.state = restoring` 与 `state = provisioning`，完成后推送 `orbId` 并去掉 `workspace`；消息类命令在恢复完成前不应答（或超时 / 断线时仍持有）；`Orb.reclaimAt` 随推送更新。
- 验收：`web` 下 `bun run check`、`bun run test` 通过；新增 / 改动的测试：`lib/env-banner.test.ts`（三种提示的选择与优先级、`reclaim_notice = 0` 不出、orb 已删除仍出已保存、未知状态）、`components/thread/Workspace.test.tsx`（信息面板保存态 / 恢复失败 / reclaimAt、提示条三种与重试走恢复接口、排队条「恢复后发送」）、`SwapOrb.test.tsx`（分组、跨 provider 丢失清单与请求体、`transfer` / `restore` 文案、未知种类阶段）、`Composer.test.tsx`（保存态发送）、`ServerSettings.test.tsx`（用量行）、`ThreadsPane.test.tsx`（新夹具线程进「需要你」）。

### 合入门槛：回收删盘窗口

- 问题（S5 记下的窄窗口）：删盘事务（`commitCheck`，与 orb 进入 `deleting` 同一事务）提交后，线程已挂上 `ready` 归档，但内存 `t.orbID` 仍是旧 orb，要等 orb 的 `deleted` 事件才清。窗口里到达的消息：`AbortReclaim` 为假（回收已提交），搬迁闸门也不拦，于是排进旧 orb 的队列并唤醒旧 orb（`agent.start` 发到正在删除的 orb），`deleted` 事件到来时随 `resetLiveLocked` 丢失。
- 与任务描述的出入：库里线程的 `orb_id` 在窗口里**并不**是 NULL——它只在 `handleOrbEvent` 处理 `deleted` 时与内存一起置空（`SetThreadOrb` 是唯一写 NULL 的地方），删盘事务只写 `workspace_archive_id`。所以判定用 `reclaimWindow(row, t.orbID)`：`workspace_archive_id` 非空，且库里 `orb_id` 为空或就是 `t.orbID`。`workspace_archive_id` 只由删盘事务写入、由恢复改绑与释放清掉，它非空而线程仍指着内存 orb 只可能是这个窗口。
- 修法（照 M37 的 `rebindPendingLocked`）：
  - `swapGateLocked` 对非只读命令先读一次线程行（原先没有活动搬迁时 `rebindPendingLocked` 本来就要读，`rebindPendingLocked` 改为接收这一行）；处在窗口时按「已保存」处理：消息类命令（`heldCommands`）暂持进 `startup_frames`，其余（含 `steer` / `abort`）回 `workspace_saved`，不下发、不唤醒。`command`、带附件的命令与 `Deliver` 都经这里。
  - `handleOrbEvent` 的 `deleted` 分支照旧解绑，暂持帧（`t.swapHeld`）不动；全部线程解绑之后对窗口里暂持了消息的线程 `restoreHeldAfterDelete` → `beginRestoreLocked`，以 orb 为单位启动恢复，改绑后 `rebound` 放出暂持帧。窗口里还不能启动恢复：`ListThreadsByArchive` 与 `RebindArchivedThreadsCAS` 都要求 `orb_id IS NULL`。
  - 控制面在窗口里重启：`get` 加载时线程行有 `workspace_archive_id` 的暂持帧继续暂持（原先没有活动搬迁就立即放出，会排进旧 orb）。
- 测试 `TestRestoreReclaimDeleteWindow`（`threadstest` harness 新增 `CallsTo(orb)`、`Wakes()`、`SetState`）：按删盘事务写归档 `ready`、挂线程、orb 置 `deleting` 并发出 `deleting` 事件，扣住 `deleted` 事件；窗口内发 prompt → 暂持、`bash` 回 `workspace_saved`、旧 orb 没有任何 ctl（含 `agent.start`）、没被唤醒；随后 `Delete` 发出 `deleted` → 恢复完成，两个线程挂到同一台新 orb，消息只在新 orb 上下发一次。
- 变异证据：去掉 `swapGateLocked` 里的窗口判定 → 测试失败（`bash` 没回 `workspace_saved`、消息未暂持、旧 orb 收到 ctl 且被唤醒两次、消息在旧 orb 上下发、恢复从未启动）；保留闸门、去掉 `deleted` 之后的 `restoreHeldAfterDelete` → 测试失败（恢复从未启动）。
- 验收：`go test ./internal/threads/ -run 'TestSwap|TestRestore|TestReclaim' -count=1` 通过。

### S7 跨 provider 热换

- 取回 S6 作者剥离出去的 WIP（`~/workspace/m39-wip-full`），逐段比对后只并入 S7 部分；WIP 里 S5 之前的旧版文件（`orbs/service.go`、`server.go`、`orbdrt`、`wsarchive_test.go` 等）不用。WIP 的 `releaseArchive`（无条件删除）在 main 上叫 `dropArchive`，S5 的 `releaseArchive` 是线程删除后的按需释放，两者不混用。
- 状态机（`swap.go` + `workspace.go`）：`SwapKindTransfer`、`SwapStageExport`，`transfer` 的阶段 `quiesce → export → create_orb → import → probe → rebind → done`；失败码 `SwapFailExport = export_failed`、`SwapFailQuota = quota_exceeded`。
  - 受理（`SwapOrb`）：`provider` 与来源不同 → `transferProvider` 按 id 或名字解析（不存在、停用、runner / 协调宿主 → `invalid`），类型按目标 provider 的类型表校验，跨 provider 时同名类型合法；不预生成快照 id。只有控制面没装配归档服务（`SetWorkspaceArchives` 未调用）时仍回 `swap_cross_provider`，与 S8 契约「控制面尚不支持时」一致。受理事务里另加 `archiveActiveTx`：有 `exporting / verifying` 归档（闲置回收正在保存）→ `orb_swapping`，对快照热换同样适用。
  - `quiesce`：同 M37，下一阶段是 `export`；来源已冻结 / 停机直接推进。
  - `export`（`swapExport`）：先 `Begin(transfer)` 写归档行（维护标记）并 `SetSwapOpArchive`，再 `waitExportSource`（冻结 / 停机的唤醒一次，等 ready 且 link 在），然后 `Write`（成功即 `ready`）。维护标记先于唤醒，`handleOrbEvent` 的 `Reclaiming`（读库、不分用途）挡住 agent 启动，与 S5 的回收同一机制；`AbortReclaim` 只认本进程的回收任务，`transfer` 行不受影响。`Write` 失败时按归档行的 `error_code` 区分 `quota_exceeded` 与 `export_failed`。重启续作：记下的归档已 `ready` 直接推进；中断的导出（`Recover` 已置 `failed`）重新 `Begin`。
  - `create_orb`（`workspaceTarget` 的 `transfer` 分支）：目标 provider / 类型，`GithubIdentity`、`Automation`、`Untrusted` 沿用来源 orb，不解析 Profile、不认领预热池；项目快照由 `orbs.Create` 决定（`Untrusted` 时不选用，契约 11）。与 `swap_ops.to_orb_id` 同事务写入，重启不建第二台。
  - `import`：同 S6 的 `swapImport`（setup 输入不同的 notice 按 kind 区分措辞）；`probe` 同 M37。
  - `rebind`：同 M37（`HandOver` 在同一事务里移交 Profile 绑定、模式与 `proxy_override`），同事务 `SetWorkspaceArchiveDeleted` 软删中转归档，提交后 `dropArchive` 删文件；旧 orb 冻结保留 `swap.retain_old`，`rollbackOK` 接受 `transfer`。
  - 失败（`failSwap`）：同快照热换 `DeleteUnused` 目标 orb，另 `dropArchive` 中转归档（阶段开始时读到的行可能还没记 `archive_id`，以库里的为准），线程留在来源 orb、暂持的输入放回。
- `threads.WorkspaceArchives` 接口加 `Begin`、`Write`（`wsarchive.Service` 已实现）。`SwapToAPI` 填 `archiveId`（`transfer` 在 `export` 阶段不给）。
- 与计划的出入：计划允许可信且无 Profile 的转移认领预热池，这里一律不认领（目标 provider / 类型上的池 orb 要与搬迁行同事务关联，收益小于复杂度）；项目快照照常由 `orbs.Create` 选用。
- 测试辅助：`threadstest` 加 `FailExport`；`swapEnv` 可装配 `ProfileHandOver` 替身与 `Reclaimer`；`newWSEnv` 另建 provider `other`，装配按库内效果移交桌面状态的 `deskHandOver`，并像服务器一样把 `wsarchive.Service` 设为回收钩子。`TestSwapRecoverSkipsUnknown` 的未知 kind 改为 `future_kind`（`transfer / export` 已是已知值）。
- 验收：`go test ./internal/threads/ -run TestSwapTransfer -count=1` 通过：
  - `HappyPath`：两个线程（含已归档）转到 `other` 上的新 orb，导出 / 导入各一次，改绑经 `HandOver`，沿用身份与全自动、不带快照、不认领池，中转归档释放，`archiveId` 给出，旧 orb 冻结且可回滚，之后在新 orb 上继续会话；
  - `DesktopState/a|b|d`：同 S6——显式无 Profile 不走项目默认；`Q`（只读）与出口覆盖原样移交；不可信 → 新 orb 不可信、身份同来源、无 Profile、`orbs.Create` 收到 `Untrusted`、未认领预热池；
  - `Failures/export|quota|create|import|probe`：线程留在旧 orb、来源未删、目标 orb 被删、中转归档 `deleted` 且文件不在，超限为 `quota_exceeded`，线程不进 error，之后在旧 orb 上照常下发；
  - `StoppedSource`：停机的来源被唤醒导出，期间来源上没有 `agent.start`；`RestartResumes`：目标已建未就绪时重启，续作到 `done`，只导出一次、只建一台，暂持的消息恰好下发一次；`Validation`：未知 / 停用 provider、没有的类型 → `invalid`，回收维护中 → `orb_swapping`。
  - M37 的 `TestSwap*`、S6 的 `TestRestore*`、S5 的 `TestReclaim*` 原样通过。
- 变异证据（逐条注入、跑一次、还原）：`failSwap` 对 `transfer` 不删目标、不删归档 → `TestSwapTransferFailures` 五个子测试全部失败（「目标 orb 被删」「中转归档已释放」）；`workspaceTarget` 不带 `Untrusted` → `TestSwapTransferDesktopState/d_untrusted` 失败；`swapExport` 先唤醒再写维护标记 → `TestSwapTransferStoppedSource` 失败（来源上出现 `agent.start`）。

### S8 处理器接线

- `internal/api/orbswap.go`：`RestoreThreadWorkspace`（`POST /api/v1/threads/{id}/workspace/restore`）→ `threads.RestoreWorkspace`，202 `OrbSwap`（`kind = restore`，`archiveId` = 被恢复的备份）；已有未结束的恢复时返回那一次；线程有 orb → 409 `conflict`；没有可恢复的备份 → 409 `no_orb`；`requestedBy` 同热换（全局助手为 `assistant`）。取代 S8 契约阶段的 501。
- `OrbSwap.archiveId`：`SwapToAPI` 填 `swap_ops.archive_id`（S7 提交里落地；`transfer` 在 `export` 阶段不给）。
- `threadErrStatus` 的 `"workspace_restoring"` / `"workspace_saved"` 字面量换成 `threads.CodeWorkspaceRestoring` / `CodeWorkspaceSaved`（`TestWorkspaceErrorStatus` 仍按线上取值断言）。
- `coord/filetools.go` 的 `fileTarget`（线程文件工具）与 `coord/orbmethods.go` 的 `onThreadPull`：线程没有 orb 但挂着归档 → `workspace_saved`（「工作区已保存，给线程发消息即可恢复」），不在这里触发恢复；没有归档仍是 `no_orb`。
- openapi 的 `Error.code` 描述把 `swap_cross_provider` 改为「控制面尚不支持跨 provider 热换时」（与 `swapOrb` 的描述一致；`make gen`）。
- 与 S9 前端假设的核对（`Thread.workspace` 推送）：
  - 发现的缺口：消息 / `Wake` 触发恢复时，`markRestoringLocked` 在恢复行写入之前推送，那次推送是 `provisioning` + `saved`（重试时是上次的 `restore_failed`）；之后 `runSwap` 的 `markRestoring` 因线程已标记而不再推送，前端要等别的事件才看到 `restoring`。修法：`beginRestoreLocked` 与 `wakeRestore` 在 `startRestore` 成功（恢复行已写）后再 `publish` 一次。`POST …/workspace/restore` 由 `runSwap` 的 `markRestoring` 标记，那时行已在，原本就对。
  - 其余与假设一致：完成时 `rebound` 推送新 `orbId`，`workspaceView` 因 `orb_id` 非空不再给出 `workspace`；失败时 `markFailed` 在 `FinishSwapOp` 之后推送，`state = error`、`workspace.state = restore_failed` 带 `errorCode`；暂持的消息类命令在恢复完成前不应答。
- 测试：`internal/threads` 的 `TestRestorePushes`（消息触发后推送 `provisioning + restoring`；导入失败推送 `restore_failed` 带 `import_failed`、线程 `error`；`RestoreWorkspace` 重试先推 `restoring`，完成推新 `orbId` 且无 `workspace`；消息恰好下发一次；修复前第一步失败）；`internal/api` 的 `TestRestoreThreadWorkspaceAPI`（`conflict`、`no_orb`、202 带 `archiveId`、重复请求返回同一次、视图 `provisioning + restoring`、完成后新 `orbId` 无 `workspace`）；`internal/coord` 的 `TestThreadFileTools`、`TestOnThreadPull` 各加 `workspace_saved` 用例。
- 验收：`go test ./internal/api/ -run 'TestWorkspace|TestRestore|TestSwap' -count=1`、`go test ./internal/coord/ -count=1` 通过。

### S9（文档）

以 S1–S8 的实施记录与 main（fc43ed72）上的代码、`schema/openapi.yaml`、`internal/store/migrations/0096_workspace_archives.sql` 为准，计划原文与实现不符处一律按实现写。

- `docs/features.md`「orb 跟随线程」：归档线程一条补「长期无活动按闲置回收保存后释放」；热换段落去掉「跨 provider 不在这一期」，新增「跨 provider 热换」（对话框分组、阶段、带过去的与会丢的、新 orb 不认领预热池、失败与回滚、回收保存中回 `orb_swapping`）、「闲置回收」（口径与停机前提、`stop_after_frozen` 推迟回收、排除集、到期提示与关闭规则、保存与不保存、维护唤醒与 resume 约定、删盘前验收、用户活动中止、保留期与跟随线程、总量上限、沙箱前提、备份用量行）、「恢复」（触发方式、暂持与恰好一次、以 orb 为单位、新 orb 规格与桌面状态原样还原、不重跑 setup、失败与重试、不触发恢复的入口与 `workspace_saved` / `workspace_restoring`、备份过期后只读）。
- `docs/protocol.md`：M37 状态机表补 `transfer`、`restore` 两行；新增「M39：工作区导出导入、闲置回收与恢复」：orbd 三条 `/workspace/*` 路由与错误、tar 布局、工作区根与文件清单规则、git 环境、导入顺序；manifest（trailer + tar 末条目）与 `WorkspaceInspect` 字段表、清单摘要格式、`wsinspect.Diff` 顺序；归档服务（orbd 封装、`Begin` / `Write` / 总量上限三处判定 / 失败与中止 / 读盘 / `Check` / `Release` / `Recover`）；闲置回收（候选 SQL 口径与排除集、预检、五步流程与 `commitCheck`、`AbortReclaim` 接入点、删盘窗口、到期与跟随线程、`reclaimAt` 数据源）；验收沙箱；恢复（入口表、受理、各阶段、CAS 改绑、失败）；模型（`Thread.workspace`、`Orb.reclaimAt / reclaimNoticeAt`、`OrbSwap.archiveId`、`OpsSettings.workspace`、`WorkspaceArchiveUsage`）；两个新接口与助手策略、CLI；错误码；`0096` 存储与查询；配置。M30 数据模型补 `sandboxes.purpose`。
- `docs/deploy.md`：第 2 节补 `workspace-archives/` 不是缓存；M37 热换一节注明跨 provider 改走导出 / 导入；新增「工作区回收（M39）」（`workspace` 段、默认值与 0 的含义、校验、回收流程与退避、resume 会被执行、删盘前验收需要沙箱后端与配额 / 寿命、Firecracker 沙箱盘、镜像须含 `workspace-archive`、容量规划、主密钥与一致性备份、启动时清理孤儿文件）；「备份与撤销边界」补丢主密钥的影响。
- `README.md`：环境特性补「闲置回收与恢复」，「更换规格」补跨 provider。
- `internal/coord/userdocs/`：`guide/environments/lifecycle.md`（状态图加「已保存」；新增「闲置回收」「恢复已保存的工作区」两节与相关参数表；更换规格补跨 provider 的入口、失败原因与「换到另一个 Provider」小节）、`admin/operations/backup.md`（`workspace-archives/` 一行与专节）、`reference/config/orynd-yaml.md`（`swap`、`workspace` 段说明，`sandbox.max_total` 计入验收沙箱）、`admin/install/control-plane.md`（备份用量行）、`reference/glossary.md`（工作区备份、热换、闲置回收，前缀 `swp_`、`wsa_`）。`reference/cli/orb.md`、`reference/cli/thread.md` 已由 S8 按 `--help` 写好，核对 `cmd/oryn` 的 flag 后未改。
- 计划之外：`internal/coord/skilldocs/orbs.md`、`threads.md`（全局助手的 `oryn` 技能）原文仍写「`swapOrb` 只能换同一 provider」，补上跨 provider、`reclaimAt`、`getWorkspaceArchiveUsage`、`Thread.workspace` 与 `restoreThreadWorkspace`。
- 计划与实现的出入（文档按实现写）：
  - manifest 走 HTTP trailer，不是响应头；`WorkspaceInspect` 没有 `plainTree`（并入 `tree`，另有 `mode`、`root`），`refs` 是 `{name, oid}` 数组。
  - 跟随线程之外：保留期 > 0 时，线程全部删除同样立即释放备份（`ReleaseIfUnused` 不看保留期）。
  - `AbortReclaim` 只置 `failed(user_activity)` 并删文件，行留着给用量行看，不再 `Release`。
  - `quota_exceeded` / `no_sandbox` 的预检跳过只记在内存，不写归档行；`lastFailures` 的 `at` 对失败行取 `started_at`。
  - 恢复与跨 provider 热换都从不认领预热池（计划允许可信且无 Profile 时认领）。
  - 恢复失败的线程错误是 `ThreadError.code = agent_failed`、`reason` 以 `restore_failed:` 开头；`restore_failed` 不是独立的错误码。
- 核对时发现的 3 处代码 / 契约不一致（`threads_changed` 未入恢复失败码契约、验收沙箱出现在对外沙箱列表、旧 orbd 被反复维护唤醒）已修复，见下文「契约修正」两节与「旧 orbd 不再反复维护唤醒」。
- 验收：`go test ./internal/coord/ -count=1`（userdocs 嵌入与 `skill://` 链接检查）通过；`make check-gen` 干净。

### 启动对账：重启时丢失的 deleted 事件

- 问题：`orbs.transitionTx` 已提交 `deleted`、事件还没送到线程服务时控制面重启。线程行的 `orb_id` 只由 `handleOrbEvent` 的 `deleted` 分支置空，`orbs.recover` 只扫 `ListLiveOrbs`，线程服务也没有启动对账，于是这些线程永远指着已删的 orb：挂着归档的 `POST …/workspace/restore` 回 409 `conflict`（`RestoreWorkspace` 见 `orb_id` 非空）、续作的恢复在 `RebindArchivedThreadsCAS`（要求 `orb_id IS NULL`）以 `threads_changed` 失败；删盘窗口里暂持的消息永远暂持（`restoreHeldAfterDelete` 只在 `deleted` 事件之后调用）；没有归档的普通删除同样留下指着已删 orb 的线程。
- 查询 `ListDeletedOrbsWithThreads`（`threads.sql`）：`threads JOIN orbs`，`state = 'deleted'`，去重。orb 只软删（没有 `DELETE FROM orbs`），且 `threads.orb_id` 是 `ON DELETE SET NULL`（`foreign_keys(1)`），orb 行不在的情况不会留下这种线程，不另做覆盖。
- 修法（`swap.go` 的 `unbindDeletedOrbs`）：`StartSwaps` 起的后台任务里先对账、再 `recoverSwaps`。对每台 orb 往线程服务的事件队列排一个 `orbEventResync`（线程服务自己的事件种类，走 `handleOrbEvent` 里 link 事件那一支：状态按库里的当前行），与 `deleted` 事件同一条路径：解绑（内存与库）、推送、全部线程解绑后对有暂持帧的线程 `restoreHeldAfterDelete`。`get` 从库加载时挂着归档的线程暂持帧继续暂持（合入门槛的修法），所以这里能正常启动恢复。事件队列加屏障项（`barrier()`），对账等排入的事件处理完才续作搬迁。
- 顺序理由：对账先于续作。恢复的改绑要求归档上的全部线程都已解绑，仍指着已删 orb 的线程会让续作的恢复失败；已删的 orb 是终态，没有搬迁需要线程继续指着它。对账启动的恢复与续作的同一次恢复由 `claimSwap` 去重。
- 幂等：经事件队列处理，与之后到达的真实事件串行；解绑后 `ListThreadsByOrb` 查不到这些线程，迟到的 `deleted` 事件（或下次启动的对账）不再动它们（包括已恢复到新 orb 的线程）。
- 装配：`server.go` 里 `SetReclaimer`、`SetWorkspaceArchives` 都在 `StartSwaps` 之前，对账需要的归档服务已就绪；`SetSink` 在其后，对账时的推送落到空接收方，客户端连上后照常拉取。不需要在 orbs 或 server 加钩子。
- 测试（`restore_test.go`，抽出 `deleteWindow` 供 `TestRestoreReclaimDeleteWindow` 共用；`crashDeleted` = 关服务、退订、`Delete`（事件无人接收）、起新服务）：
  - `TestRestoreStartupUnbindsHeld`：删盘窗口里暂持一条消息后重启 → 两个线程 `orb_id` 为 NULL，恢复启动并完成，消息只在新 orb 下发一次，旧 orb 没有任何 ctl；之后迟到的 `deleted` 事件不动已恢复的线程。
  - `TestRestoreStartupUnbindsSaved`：同样的窗口、没有暂持消息 → 解绑、不自动恢复，`RestoreWorkspace` 不再回 `conflict`，恢复成功。
  - `TestRestoreStartupUnbindsPlain`：普通线程（无归档）→ 解绑，`prompt` 与 `Wake` 回 `no_orb`，已删的 orb 没被唤醒。
- 变异证据：去掉 `StartSwaps` 里的 `unbindDeletedOrbs` → 三个测试都失败（线程一直指着已删的 orb）。
- 验收：`go test ./internal/threads/... ./internal/orbs/ ./internal/wsarchive/ ./internal/api/ ./internal/store/... -count=1`、`go test ./internal/server/ -count=1`、`go vet ./...`、`make check-gen` 通过。

### 契约修正：恢复失败码 `threads_changed`

- 问题（S9 文档核对发现）：`restoreRebind` 的 CAS 行数与挂在归档上的线程数不符时以 `threads_changed` 失败，但 `ThreadWorkspace.errorCode` 的 openapi 描述没有列它，前端 `workspace.restoreFail` 也没有文案，提示条与信息面板显示「未知原因」。
- 核对全部失败码：`runSwap` 只把 `swapFailure` 写进 `error_code`（其它错误要么 `errSwapStop`、要么重启续作），`swapFail(...)` 的调用点只用 `threads.SwapFail*` 十个常量。`restore` 只走 `create_orb`（`restoreCreate` / 共用的建 orb：`create_failed`、`untrusted_profile`）、`import`（`import_failed`）、`probe`（`probe_failed`）、`rebind`（`threads_changed`、`rebind_failed`）。`OrbSwap.errorCode` 的描述与前端 `SWAP_FAIL_CODES` / `orbSwap.fail` 已是全部十个，只有恢复一侧缺 `threads_changed`。
- 修法：openapi `ThreadWorkspace.errorCode` 补 `threads_changed`（并注明取值是 `OrbSwap.errorCode` 的子集）；前端 `RESTORE_FAIL_CODES` 与 `workspace.restoreFail` 补 `threads_changed`（「恢复期间备份关联的线程有了变化」）；`restoreFailKey` 换成 `restoreFailLabel`，返回完整的文案键：恢复的码取 `workspace.restoreFail`，其它热换认识的码退到 `orbSwap.fail`，都不认识才是「未知原因」。用户文档「恢复失败」表补一行。
- 保障测试 `web/src/lib/swap-fail-codes.test.ts`：读 `../internal/threads/swap.go`，用正则取出全部 `SwapFail* = "…"`（至少十个、含 `threads_changed`，防止读空），断言每个都在 `SWAP_FAIL_CODES` 里、中英文 `orbSwap.fail` 都有文案，`restoreFailLabel` 对每个都不落到 unknown 且文案键在两种语言里存在，`RESTORE_FAIL_CODES` 都是服务端的码。放在前端而不是 Go：要断言的是前端的码表与文案键，vitest 能直接导入它们，Go 侧只能再解析 TS。恢复专有的码集合无法从 Go 静态推出（取决于哪些阶段函数会被 `restore` 走到），所以靠回退兜底：服务端新增一个码，只要补了热换文案，恢复失败也不会显示「未知原因」。
- 测试：`Workspace.test.tsx` 新增 `threads_changed` 显示恢复专用文案、`quota_exceeded` 退到热换文案两例。
- 变异证据：`RESTORE_FAIL_CODES` 去掉 `threads_changed` → 保障测试与 `threads_changed` 一例失败；`SWAP_FAIL_CODES` 去掉 `rebind_failed` → 保障测试失败。
- 验收：`make gen` 后 `make check-gen` 干净、`make lint-spec` 通过；`cd web && bun run check && bun run test` 通过。

### 契约修正：验收沙箱不对外暴露

- 问题（S9 文档核对发现）：`GET /api/v1/sandboxes` 省略 `thread` 时走 `ListLiveSandboxes`，会列出 `purpose = restore_check` 的验收沙箱，它的 `ownerThreadId` 为空串，不符合 `Sandbox.ownerThreadId` 引用的 `ThreadId` 模式；`DELETE /api/v1/sandboxes/{id}`（`Service.Destroy`）也不看 `purpose`，主人（`oryn sandbox rm`）能把正在验收的沙箱销毁掉，回收那一轮以验收失败告终。
- 逐一核对读沙箱的入口：
  - 对外：`Service.List`（REST `listSandboxes`；全局助手的 `listSandboxes` 走同一 REST 处理器，`deleteSandbox` 在 `apipolicy` 里拒绝；`oryn sandbox ls` / `rm` 在 orb 外调这两个接口）与 `Service.Destroy`。orb 内的流（`list` 已用 `DeleteFunc` 过滤，`own` 要求 `purpose = agent`）在 S2 已处理。`internal/coord` 没有直接读沙箱表的入口；沙箱的 orb 在 `api/orbs.go` 的 `rejectManagedOrb` 与 `coord/apitool.go` 里按 `orbs.IsSandbox` 一律拒绝操作，验收沙箱的 orb 同样受保护。
  - 内部（不变）：回收器 / 对账的 `ListLiveSandboxes`、`ListSandboxesByOwnerOrb`（owner orb 离场级联）、`GetSandboxByOrb`（orb 事件）、`GetSandbox`（`DestroyProbe`、空闲探测、`awaitReady`），配额的 `CountLiveSandboxes`（`max_total`）。
- 修法：新查询 `ListLiveAgentSandboxes`（`purpose = 'agent'`），`List` 省略线程时用它；`ListSandboxesByThread` 加 `purpose = 'agent'`（验收沙箱的 `owner_thread_id = ''`，本来就匹配不到真实线程，加上后不再依赖这一点；它的另一个调用方 `ThreadRetired` 本来也只针对 agent 沙箱）；`Destroy` 对非 agent 沙箱回 `sandbox_not_found`（与 orb 内 `own` 同一口径，不暴露是否存在）。openapi 的 `listSandboxes` / `deleteSandbox` 描述、protocol、deploy 与用户文档同步（验收沙箱不列出但计入 `max_total`）。
- 测试 `internal/api/sandboxes_test.go` 的 `TestSandboxesHideRestoreCheck`：真实 `sandboxes.Service` + REST 路由，库里放一台 agent 沙箱与一台验收沙箱（同一 owner orb）。两种列表（省略 / 给出 `thread`）都只返回 agent 沙箱，响应用 kin-openapi 按内嵌规格的 `SandboxList` 校验（新增测试辅助 `validateSchema`，kin-openapi 由间接依赖转为直接依赖）；`DELETE` 验收沙箱回 404 `sandbox_not_found`，行仍是 `ready`；`CountLiveSandboxes` 仍计入它。
- 变异证据：`List` 换回 `ListLiveSandboxes` → 失败于 `Error at "/sandboxes/1/ownerThreadId": string doesn't match the regular expression`；去掉 `Destroy` 的 `purpose` 判断 → 失败于 `expected: 404, actual: 204`。
- 验收：`make gen` 后 `make check-gen` 干净、`make lint-spec` 通过；`go test ./internal/sandboxes/ ./internal/api/ ./internal/coord/ ./internal/store/... -count=1`、`env -u ORYN_THREAD_ID go test ./cmd/oryn/ -count=1`、`go vet ./...` 通过。
### 旧 orbd 不再反复维护唤醒

- 问题（S9 文档核对时发现）：M39 之前镜像建的 orb，orbd 的 hello 不带 `workspace-archive`（特性只在内存 link 上，库里没有）。闲置回收照样选它：维护唤醒（每次都跑 resume）→ `waitUsable` 等满 `WakeTimeout`（10 分钟）→ `export_failed` → 内存退避 24 小时（重启即清）后再来，永不停止；它也一直显示「即将释放」的提示条、计入用量行的 `reclaimable`。
- orbd 能否不重建 orb 而更新：查 `providerrt`：Docker 的 orbd 在镜像里，Firecracker 在根盘（运行中的 VM 以硬链接持有自己的基础盘，`init=/usr/local/bin/orbd`），同 provider 热换从快照建新 orb（orbd 仍是旧的），跨 provider 热换要求来源 orbd 已支持导出；只有 process 驱动（`Process.OrbdBin`，宿主机上的二进制）换掉二进制后下次唤醒就是新 orbd。runner 的 orbd 由用户替换，但 runner 本就不在回收口径里。没有 orbd 自更新机制。所以标记的失效条件定为「之后任何一次 hello 声明了该特性」，不按时间或镜像版本推断。
- 快速失败（`wsarchive/reclaim.go`）：`waitUsable` 在 orb `ready` 且已 hello 时看声明的特性，没有 `workspace-archive` 就立即返回 `orbs.ErrOrbdOutdated`，`reclaim` 记 `failed(orbd_outdated)`（`error = maintenance wake: …`，`lastFailures` 里可见，带归档 id），之后与其它失败一样 `Pause(stop)` + 内存退避。错误码沿用仓库已有的 `orbd_outdated`（「该 orb 的 orbd 版本过旧，不支持此功能」）。`ReclaimOrbs` 的 `HasFeature` 换成 `orbs.Service.HelloFeatures(orbID) ([]string, bool)`（新增）：一次读 link，区分「没有已 hello 的 link」（继续等）与「连上了但没声明」（失败），不会在两次读之间换 link 而误判。
- 持久标记：迁移 0097 给 `orbs` 加 `workspace_archive_unsupported BOOLEAN NOT NULL DEFAULT 0`。`SetOrbVersions` 改为 `SetOrbHello`，每次 hello 同时写版本与 `!contains(features, workspace-archive)`，并挪到 `close(helloCh)` 之前（看得到 hello 的人同时看得到这次记录）。`ListReclaimCandidates` 与 `OrbReclaimAt` 都加 `workspace_archive_unsupported = 0`，于是不支持的 orb 不被唤醒、没有 `reclaimAt` / `reclaimNoticeAt`（前端不显示到期提示条）、不计入 `Usage.reclaimable`（它就是候选数）。升级后连上过的旧 orb 一次都不会被维护唤醒；升级前就已停机的（列 = 0）被维护唤醒一次，那次 hello 写入 1，同时快速失败。只靠 hello 一处写：wsarchive 不另写库。
- 选布尔列而不是存整份 features：候选 SQL 只关心这一项，布尔列不用 `json_each`，语义（「最近一次 hello 没声明」）也直接；缺省 0 =「支持或还不知道」，不让升级前停机的 orb 被永久排除。
- 契约与前端：openapi `WorkspaceArchiveFailure.errorCode` 列 `orbd_outdated`，`WorkspaceArchiveUsage.reclaimable` 与 `Orb.reclaimAt` 的描述补上这条排除（只改描述）；设置页 `ARCHIVE_FAIL_CODES` 与 `workspace.failure.orbd_outdated`（中英）。
- 文档：deploy.md「工作区回收」把「等满 10 分钟、每 24 小时唤醒一次」改为新行为（新增「旧镜像建的 orb 不回收」），protocol.md 候选条件、「旧 orbd」、维护唤醒与失败码，features.md「不回收的 orb」，用户文档 lifecycle（「什么时候回收」「回收过程」）与 upgrade；删掉 S9 小节里这条「已知不一致」。
- 测试：`internal/wsarchive` 的 `TestReclaimOrbdOutdated`（假 orbs 唤醒时模拟 hello 并按 `SetOrbHello` 落库：维护唤醒后远小于 `WakeTimeout`（测试里设 20s）即 `orbd_outdated`、orb 回到停机、没建验收沙箱、`lastFailures` 带归档 id、`reclaimable = 0`；退避过后不再选它、唤醒仍只有一次、`ReclaimAt` / `ApplyReclaim` 无值、没有新归档行；之后一次 hello 声明特性 → 重新有回收时刻、`reclaimable = 1`、照常回收到 `deleting`）、`TestReclaimOrbdOutdatedKnown`（hello 时已记下不支持的 orb 到期后从未被唤醒、不写归档）；`internal/orbs` 的 `TestHelloRecordsWorkspaceArchive`（真实 link：旧 hello 写 1、停机后仍在、换新 orbd 后唤醒的 hello 清为 0；`HelloFeatures` 对无 link 返回 `ok = false`）；`internal/store` 的 `TestOrbWorkspaceArchiveMigration`（0097 up / down / up 带数据往返、已有行默认 0、`SetOrbHello` 置位后候选与 `OrbReclaimAt` 都排除、清零后恢复）。
- 变异证据：`waitUsable` 改回「只在有特性时返回」→ `TestReclaimOrbdOutdated` 失败（等满 20s、`export_failed`）；`ListReclaimCandidates` 去掉 `workspace_archive_unsupported = 0` → `TestReclaimOrbdOutdated`（退避后再次唤醒、多一行归档、`reclaimable = 1`）、`TestReclaimOrbdOutdatedKnown`、`TestOrbWorkspaceArchiveMigration` 失败；`OrbReclaimAt` 去掉该条件 → 两个 wsarchive 测试的 `ReclaimAt` / `reclaimAt` 断言失败。
- 验收：`go test ./internal/wsarchive/ ./internal/orbs/ ./internal/store/... ./internal/api/ ./internal/threads/ -count=1`、`go vet ./...`、`make check-gen`、`make lint-spec`、`cd web && bun run check` 通过。
