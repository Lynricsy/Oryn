# M35 — 项目快照后台预构建：实施计划

> 状态：已实施（2026-12-03）。D1–D5 均按建议确认；与本文的出入见文末「实施记录」。行号只作提示，动手前按符号重读。
> 调研底稿：`agent://SnapPoolScout`（快照与预热池）、`agent://BaselineScout`（基线信号、jobs、项目表）。
> 本文自包含；工作区由多个会话共用，提交时只带本步骤改的行。

## Context

现状（已核对源码）：

- 新线程的 agent 要等 orb 进入 `ready` 才启动（`internal/threads/agent.go:1231`）。`ready` 在 `runPhase`（`internal/orbs/link.go:531`）里依次跑完下面几步之后才到：`setup.run`（clone、`repo.update`、LFS、setup 脚本）→ `afterSetupSnapshot`（`link.go:652`）→ 推迟的 `resume.run` → `BeforeReady`。
- **发布快照的是用户线程自己的 orb。** 从快照启动的 orb 只要发现基线前进（`orbdrt/setup.go:535` `updateRepo` 删掉完成标记），就在用户关键路径上依次付出以下代价：
  1. 增量 setup；
  2. `snapshot.prepare`；
  3. provider 的 commit 或停机；
  4. 令牌轮换，主动断 link 再重连（`projsnap.go:371-393`）；
  5. 重跑本阶段；
  6. 推迟的 resume。
- 退役后的全量重建也压在用户线程上。退役原因有：血统刷新满 `max_depth`（16）、满 `max_age`（72h）、setup 输入变化、配置哈希变化。重建时用户线程要从基础镜像全量 setup，再提交一大层。本仓库全量 setup 实测 32s（不含 P3 的编译缓存预热），产物约 2.6G 加 GOCACHE 1.1G。
- 预热池（`pool.go`）的 orb 不绑定线程，但只在项目设置变化或 12h 换新时补建，不跟着基线走。认领后基线已前进的话，仍要同步跑增量 setup（`link.go:562-568`），而且不发布（`projsnap.go:309,330`）。
- 控制面**没有**「基线前进」事件。现有信号如下：
  - GitHub push webhook：只踢镜像同步，`internal/github/push.go:19`；
  - 托管仓库的 `afterHostedPush`：`internal/repos/hostedpush.go:142`；
  - orb 经 egress 推送：`internal/repos/links.go:28`，同样踢镜像；
  - 镜像同步完成回调：`repos.Config.Changed`，接线在 `internal/server/server.go:466`。
- 镜像是完整 fetch，`sync.go:338` 没有 `--depth`，可以在控制面做祖先判断和 diff。

核心问题：**把发布快照从用户线程搬到无线程的构建 orb 上，让构建跟着基线走，并且受限速约束。** 这样新线程大多会命中「HEAD 未变」，setup 直接跳过（实测 352ms）。没命中时，用户线程只付增量 setup，不再付提交和重连。

## 已定决策

- 不做后台 setup 和执行闸门：快照经常命中之后收益很小，成本却最高。
- 先建后拆**只**用于兼容的退役原因：`depth`、`expired`。旧快照在新快照发布之前继续服务。
- 不兼容的原因（`config_changed`、`setup_changed`、`refresh_failed`、`image_missing`）照旧立即退役（`projsnap.go:323-327` 继承残留；配置哈希含密钥修改时间，`projsnap.go:91-118`）。后台从基础镜像全量重建，这期间新开的线程从干净的基础镜像起。
- egress 依赖缓存另立计划，不在本计划内。不做跨项目共享的可写缓存。

## 待定决策（附建议）

- **D1 预构建哪些类型**：建议只建项目默认目标（`resolveTarget` 给出的 provider + type）。备选：72h 内项目线程用过的所有类型，成本按类型数翻倍。
- **D2 构建 orb 发布之后怎么处理**：建议项目预热台数没满时转为 `idle` 池 orb，否则删除。这样预热 orb 总在最新基线上，认领时不用再增量 setup。
- **D3 项目级开关**：建议沿用项目的「项目快照」开关，再加全局 `snapshots.prebuild.enabled`，不新增项目列。备选：项目新增 `prebuild` 开关（迁移加 API 加 UI）。
- **D4 新项目的第一份快照**：建议用户线程一律不发布，由构建 orb 并行全量构建。规则统一，代价是首次多跑一遍 setup。备选：没有快照、也没有构建在进行时，允许第一个线程自己发布（保留现行路径，规则分叉）。
- **D5 默认值**：见「配置」一节，主要是 `debounce` 60s、`min_interval` 15m、每 provider 并发 1。

## 方案

### 1. 构建 orb（载体）

复用池 orb 的全部机制：无线程、`setting_up` 时满足 pristine、`deferResume` 保证快照里只有 setup 产物。

- `CreateParams` 增加 `Prebuild bool` 和 `FromBase bool`。`Prebuild` 隐含 `Pool` 的约束：必须有项目，与 `SnapshotID`、`BrowserProfileID` 互斥。
  - `insertOrb` 写 `pool_state = 'prebuild'`。该列是自由 TEXT，没有 CHECK，只需更新 `0021` 的注释说明和所有 `pool_state` 的 switch。
  - `FromBase` 为真时跳过 `pickProjectSnapshot` 的选用，只算 hash。
- **不可认领**：`ClaimPool` 的候选（`pool.go:93-102`）只取 `idle` 和 `warming`，`prebuild` 不进候选。要补测试锁住这一点。
- 走现有路径：
  - 从快照起时，`wantRepoUpdate`（`projsnap.go:204`）已对「源自项目快照、从未 ready」的 orb 置 `repo.update`，增量 setup 后发布 `depth+1`；
  - `FromBase` 时全新 clone，发布 `depth 0`；
  - `publishSnapshot` 的 `RetireOtherReadySnapshots` 让旧的 ready 快照变成 `superseded`。这就是先建后拆。
- **结束**：`runPhase` 进入 `ready` 的事务（`link.go:711`）里按 D2 处理，`prebuild → idle` 或交给 `retirePoolOrb`（`pool.go:206`）删除。
- **失败**：setup 失败或快照发布失败时，删除这台 orb，对 `(键, 目标 sha)` 记一次退避（见第 4 节）。setup 失败沿用 `refresh_failed` 退役来源快照（`projsnap.go:316-321`）。
- **卡住**：`prebuild` orb 超过 `SetupTimeout + snapshotPrepareTimeout + 余量` 仍未 ready，就由对账回收。building 行的残留清理（`snapshotBuildStale` 15min）保持不变。
- 计数：`prebuild` 不计入 `pool.max_total`，单独受 `snapshots.prebuild.max_total` 和每 provider 并发约束。

### 2. 发布权收归构建 orb

- `mayPublish` 和 `afterSetupSnapshot` 新增条件：`snapshots.prebuild.enabled` 为真时，只有 `pool_state ∈ {prebuild, warming}` 的 orb 能发布。用户线程 orb（`pool_state` 为 NULL）因此：
  - 不再 `deferResume`、`snapshot.prepare`、提交快照、轮换令牌或重连；
  - 退役规则照旧：刷新失败照样退役 `refresh_failed`，`SetupChanged` 照样退役 `setup_changed`。
- `pickProjectSnapshot`（`projsnap.go:141`）没命中时（没有 ready，或刚因不兼容退役），调用 `PrebuildKick(projectID)`。
- `snapshots.prebuild.enabled = false` 时行为与现在逐字节一致。现有 `projsnap_test.go`、`pool_test.go`、`m11a_fixes_test.go` 不做改动、全部通过，作为回归护栏。

### 3. 基线信号与目标提交

**真源只有一个**：控制面自己读到的 `refs/heads/<base_branch>`。信号只负责「踢一下」，不携带可信的 sha。

- 新增 `repos.BaselineSHA(ctx, projectID) (sha string, readAt int64, ok bool, err error)`：
  - 托管项目读托管裸仓库，它本身就是权威，`readAt = now`；
  - 外部仓库读镜像，用 `rev-parse --verify --end-of-options refs/heads/<base>^{commit}`，`readAt` 取最近一次成功同步的 `synced_at`；
  - 镜像不存在或从没同步成功时返回 `ok = false`。
- **新鲜**：`readAt > ready.ready_at`。构建 orb 的 fetch 发生在快照 `ready_at` 之前，所以晚于它的读数反映的是快照之后远端的状态，可以拿来和 `base_commit` 比较。不新鲜的读数不参与「基线前进」的判断，只用来踢一次同步。
- 新增 `repos.BaselineCompatible(ctx, projectID, old, new) (bool, error)`，在镜像里判断，同时满足以下两条才兼容：
  - `merge-base --is-ancestor old new` 成立。不成立就说明远端回滚到更早的提交，或者 force push 到了分叉的历史；
  - `diff --quiet old new -- .oryn/setup .agents/setup .oryn/services.yaml .amp/services.yaml` 没有差异（git diff 同时比较内容、可执行位和符号链接）。
  - 对象缺失、判断不了时**按不兼容处理**，与 orbd `fastForward` 判断不了时一律当作非快进的规则一致（`orbdrt/setup.go:587-618`）。
  - 文件清单与 `orbdrt/setup.go:432` 的 `setupInputFiles` 共用一份常量，放进 `internal/orbs` 或 `internal/repos`，按依赖方向定。
- 接线：
  - `server.go:466` 的 `Changed` 改为同时调用 `s.Hub.ProjectRepoChanged` 和 `s.Orbs.PrebuildKick`。GitHub push、egress 推送和懒同步都会经镜像同步走到这里，非基线分支的推送在对账时比较 sha 后不做任何事。
  - `afterHostedPush`（`hostedpush.go:142`）：基线 ref 更新后调用 `PrebuildKick`。托管项目的 `Kick` 是空操作，必须单独接线。
- **兜底轮询**：没有 webhook 的项目（`github_hooks.status` 不是 active、非 GitHub 主机），由对账对活跃项目在 `synced_at` 早于 `poll_interval` 时调用 `repos.Kick`。现有的单飞和全局并发 2（`repos.go:122`）兜底。

### 4. 对账与限速

新增 `prebuildReconcile`，挂在 `Service.Run`（`service.go:1556`），与 `poolReconcile` 在同一 tick 里串行运行（缺省 30s）。`PrebuildKick` 复用 cap-1 通道的模式（`pool.go:37-48`），收到后立即对账一次。

**候选键** `(project, provider, type)`（按 D1），全部满足才处理：
- 项目未归档；
- `snapshotsOn`（全局开关、项目开关、provider 有 `base_image_id`）；
- 有仓库（`repo_url` 或托管）；
- 全局开启了 `snapshots.prebuild.enabled`；
- 活跃：`MaxThreadCreatedAtByProject` 在 `pool.active_window` 内；
- provider 租约有效。

**决定要不要建、从哪里建**：

按顺序匹配，取第一条命中的。下面的「续期阈值」指 `now − lineage_at ≥ max_age − renew_before` 或 `depth = max_depth`。

| # | 现状 | 动作 |
|---|---|---|
| 1 | 没有 ready 快照 | `FromBase` |
| 2 | ready 的 `config_hash` ≠ 当前 `configHash` | 立即 `retireSnapshot(config_changed)`，然后 `FromBase` |
| 3 | 读不到基线，或读数不新鲜 | 不按基线判断：只要到了续期阈值就 `FromBase` 续期，**不**退役旧快照；否则踢一次镜像同步，本轮不建 |
| 4 | 目标 = `base_commit`，没到续期阈值 | 无需构建 |
| 5 | 目标 = `base_commit`，到了续期阈值 | `FromBase` 续期，**不**退役旧快照 |
| 6 | 目标 ≠ `base_commit`，且 `BaselineCompatible` 为假（回滚到祖先、分叉、setup 输入变化、判断不了） | 立即 `retireSnapshot(setup_changed)`，然后 `FromBase` |
| 7 | 目标 ≠ `base_commit`，兼容，到了续期阈值或 `depth + 1 > max_depth` | `FromBase`，**不**退役旧快照（先建后拆） |
| 8 | 目标 ≠ `base_commit`，兼容，其它情况 | 从快照增量构建（`depth + 1`） |

第 6 行覆盖了「`base_commit` 是目标的后代」的情形：读数新鲜时，这说明远端回滚了，不是镜像落后，所以按非快进全量重建。

退役后的空窗里，`pickProjectSnapshot` 找不到 ready 快照，新线程就从基础镜像起。这正是「抢跑线程从干净基础镜像起」。

**闸门**（全部通过才建）：
- 同一个键没有 building 行，也没有存活的 `prebuild` orb；
- `now ≥ seen_at + debounce`，`seen_at` 是这次目标 sha 第一次被观察到的时间，用来合并连续推送；
- `now ≥ started_at + min_interval`；
- 目标 sha 不等于 `failed_sha`，或者已过 `backoff_until`；
- provider 上存活的 `prebuild` orb 数 < `max_concurrent`；
- 全局存活的 `prebuild` orb 数 < `max_total`；
- 配额：沿用 `reserveSnapshotQuota`，发布时照常 LRU。
- 防空转：`FromBase` 构建的 setup 短于 `snapshots.min_setup` 时，现有逻辑不发布（`projsnap.go:336`）。这时在状态行记 `fast_hash = 配置哈希 + setup 输入摘要`；摘要不变就不再 `FromBase`，否则没有 ready 快照的键会每隔 `min_interval` 空建一次。

**合并**：开建时总取当时最新的目标，中间的提交永远不单独构建。构建期间基线又前进的话，下一轮对账在 `min_interval` 之后接着处理。

**持久状态**：迁移 `0087_project_prebuilds.sql`，建表

```sql
CREATE TABLE project_prebuilds (
    project_id    TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    provider_id   TEXT    NOT NULL REFERENCES providers (id) ON DELETE CASCADE,
    type          TEXT    NOT NULL,
    target_sha    TEXT    NOT NULL DEFAULT '',  -- 最近一次观察到的基线
    seen_at       INTEGER,                      -- target_sha 首次观察时间（debounce 起点）
    started_at    INTEGER,                      -- 最近一次开建（min_interval 起点）
    orb_id        TEXT,                         -- 进行中的构建 orb
    failed_sha    TEXT,
    backoff_until INTEGER,
    last_error    TEXT,
    fast_hash     TEXT,                         -- setup 短于 min_setup、未发布时的配置哈希 + setup 输入摘要
    PRIMARY KEY (project_id, provider_id, type)
);
```

持久化的原因：重启后 `min_interval` 和退避不能清零，否则会集中补建。池用的是内存里的 `poolBackoff`，那是因为补一台池 orb 比构建便宜。

### 5. 构建期间用户线程的行为

| 情形 | 新线程 |
|---|---|
| ready 快照兼容，但基线已前进、构建进行中 | 从旧快照起，同步增量 setup，不发布 |
| 不兼容，旧快照已退役 | 从基础镜像起，全量 setup，不发布 |
| 新项目，还没有任何快照 | 全量 setup（按 D4 决定是否发布），并 `PrebuildKick` |
| ready 快照就在最新基线上 | 跳过 setup，只跑 resume |

慢的窗口 = `debounce` + 构建时长，每次基线前进只出现一次。

### 6. 配置

`orynd.yaml`，以下为默认值：

```yaml
snapshots:
  prebuild:
    enabled: true
    debounce: "60s"        # 合并连续推送；须为正
    min_interval: "15m"    # 同一个键两次开建的最小间隔；≥ debounce
    max_concurrent: 1      # 每个 provider 同时进行的预构建；1–8
    max_total: 4           # 全局同时进行的预构建；1–32
    renew_before: "12h"    # 血统到期前多久提前全量续期；< max_age
    poll_interval: "10m"   # 没有 webhook 时的兜底同步；≥ 1m
    failure_backoff: "1h"  # 同一目标 sha 失败后的退避
```

校验写进 `config.go` 的 snapshots 段（`:521-531` 附近），同步更新 `reference/config/orynd-yaml.md` 的生成源。

### 7. API、界面与 CLI

- `ProjectSnapshotList`（`/api/v1/projects/{id}/snapshots`，`openapi.yaml:1016`）每个键附带 `prebuild`：
  - `state`：`idle | waiting | building | backoff`；
  - `targetCommit`；
  - `nextAt?`；
  - `lastError?`。

  然后 `make gen`。
- Web 项目设置的快照表显示预构建状态。`oryn project snapshots ls` 多打印一列。
- orb 列表把 `pool_state = prebuild` 标成「预构建」，线程列表里不出现。`noteOrb` 记录开建原因（`advance`、`renew`、`config_changed`、`setup_changed`、`miss`）。

### 8. 文档

需要更新的文档：
- `internal/coord/userdocs/admin/backends/snapshots-pool.md`
- `internal/coord/userdocs/guide/projects/environment.md`
- `internal/coord/userdocs/reference/config/orynd-yaml.md`
- `docs/deploy.md`：快照小节
- `docs/protocol.md`：`ProjectSnapshotList`、`pool_state`、新表
- README「快照与预热池」那一行

## 步骤（每步单独提交，带测试）

1. **S1 配置与迁移**：新增 `snapshots.prebuild` 配置和校验、`0087_project_prebuilds.sql`、sqlc 查询。
   验收：`go test ./internal/config/ ./internal/store/...` 通过，`make check-gen` 干净。
2. **S2 基线读取**：新增 `repos.BaselineSHA` 和 `repos.BaselineCompatible`，共用 setup 输入文件清单。
   验收：针对真实临时仓库的单测覆盖快进、回滚到祖先、分叉、setup 文件内容变化、可执行位变化、对象缺失（按不兼容处理）、托管与镜像两种来源，以及 `readAt` 的取值。
3. **S3 构建 orb**：实现 `CreateParams.Prebuild/FromBase`、`pool_state = prebuild`、不可认领、结束时按 D2 处理、失败删除、卡住回收。
   验收：`pool_test.go` 新增用例：`ClaimPool` 不选 `prebuild`；构建 orb ready 后按 D2 转换；setup 失败后 orb 被删除并记下退避。
4. **S4 发布权收归**：`mayPublish` 和 `afterSetupSnapshot` 加条件，没命中时 `PrebuildKick`。
   验收：开启时，用户线程 orb 在基线前进后不发出 `snapshot.prepare`、不入队 snapshot job、不轮换令牌、不带 `deferResume`；关闭时现有测试原样通过。
5. **S5 对账与限速**：实现 `prebuildReconcile`、`PrebuildKick`，以及 `server.go:466` 和 `afterHostedPush` 的接线、兜底轮询。用 fake clock（`Service.now`）测试：
   - 60s 内 5 次推送只建 1 次，而且建的是最后一个 sha；
   - `min_interval` 内不建，过期后建最新的；
   - 每 provider 并发 1 时，第二个项目排队；
   - 失败的 sha 在退避期内不重建，换了新 sha 后立即可建；
   - 不活跃的项目不建；
   - 非基线分支的推送不建。
6. **S6 兼容与续期**：实现决策表里的每一行。
   验收：
   - setup 文件变化时，对账当轮立即退役，紧接着新建的线程拿不到快照、从基础镜像起；
   - `depth = max_depth` 时 `FromBase` 构建期间旧快照仍然命中，发布后旧快照变成 `superseded`；
   - 基线与快照相同、到 `max_age − renew_before` 时提前续期（第 5 行），没到就不建（第 4 行）；
   - 读数新鲜、远端回滚到 `base_commit` 的祖先时，立即退役 `setup_changed` 并 `FromBase`（第 6 行）；
   - 镜像读数早于 `ready_at` 时，不按基线判断，只踢一次同步（第 3 行）；
   - 密钥修改时间变化时，对账时立即退役 `config_changed`。
7. **S7 API、界面与文档**：openapi 加 `make gen`、Web 快照表、CLI、第 8 节列出的文档。
   验收：`bun run check`、`bun run test`、`make check-gen` 都通过；`oryn project snapshots ls` 实际输出带预构建状态。

全部完成后跑一次 `go test ./internal/orbs/ ./internal/repos/ ./internal/github/ ./internal/server/`，以及 `go vet ./...`。

## 风险

- **资源**：每次基线前进多跑一台 orb。约束有：活跃窗口、`min_interval`、每 provider 并发、全局上限、只建默认类型（D1）。Firecracker 容量不足时创建失败，按失败退避处理，不会打满。
- **docker 层叠**：每次增量发布叠一层，由 `max_depth` 兜底（现有）；S6 的提前 `FromBase` 续期顺带压平。
- **信号丢失**：webhook 漏投递有 `pollHooks` 补投（`internal/github/poll.go:34`），镜像同步有兜底轮询，对账只认控制面读到的 sha。
- **镜像落后**：只用新鲜读数（`readAt > ready_at`）比较，所以镜像还没同步到快照之后的状态时，不会被误判为远端回滚；这种情况走决策表第 3 行，先同步再判断。
- **私有仓库镜像同步失败**：`BaselineSHA` 返回 `ok = false` 时只处理「没有快照」和续期两行，不按基线前进构建；同步错误已经在项目页显示。
- **与用户线程争资源**：构建 orb 和用户线程在同一个 provider 上，由 `max_concurrent` 限制。暂不做优先级。

## 实施记录

- 实现：`internal/orbs/prebuild.go`（对账、闸门、构建 orb 生命周期、`PrebuildStatus`）、`internal/orbs/projsnap.go`（`publisher`、未命中触发对账、`markPrebuildFast`）、`internal/orbs/link.go`（构建 orb 的失败与结束）、`internal/repos/baseline.go`、`internal/setupinputs`。
- 状态表比第 4 节多两列：`started_sha`（失败退避记在开建时的目标提交上）、`fast_sha`（与 `fast_hash` 配对，判断 setup 输入是否变过）。
- 兼容判断的函数名是 `BaselineCompatible`，返回 `bool`；判断不了一律按不兼容，不再有 `unknown`。比较 setup 输入用 `diff-tree`（不受 external diff / textconv 配置影响）。
- API 的预构建状态：`idle`、`waiting`、`building`、`backoff`；快照列表 `prebuilds[]` 带目标提交、下次可开建时间与最近错误。
- 改 `base_branch` 与托管仓库 HEAD 不经过 `repos.Changed`，由 30 秒的周期对账发现。
