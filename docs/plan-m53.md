# M53：关联项目（多仓库线程）实施计划

## Context

主人的要求：一个产品常由几个仓库组成（例如 Oryn 与它的 Agent 内核 oryn-core），要能关联开发。现在一个线程的 orb 只克隆一个仓库，agent 看不到另一边的代码。

目标终态：在项目设置里把项目 B 关联到项目 A 之后，A 的线程可以把 B 的仓库挂载到 `~/workspace/linked/<挂载名>`。同一个 agent 能读、改两边，分别提交、推送、开 PR；工作台的改动面板、文件面板、PR 徽标、「还没推送」提示、`#` 与 `@` 菜单、闲置回收与热换都覆盖关联仓库。线程仍只属于主项目：待办、密钥、环境变量、setup、快照、统计都不变。

涉及两个仓库：Oryn（本仓库，`main`，核对于 `277dfac6`）与 `Lynricsy/oryn-core`（分支 `oryn`，核对于 `a5f08367`）。行号是提示，改之前按符号重读。标「scout」的锚点由只读子任务读出，其余由计划作者读到。

## Approach

### 0. 术语与固定取舍

| 词 | 含义 |
|---|---|
| 关联 | 项目设置里的一条配置：项目 A 可以挂载项目 B 的仓库。表 `project_links`，按方向分别存 |
| 挂载 | 把一个关联项目的仓库克隆进一台 orb。表 `orb_repos`，按 orb 存（磁盘、出站策略、setup 都按 orb） |
| 关联仓库 | 挂载后的目录 `$HOME/workspace/linked/<挂载名>` |
| 主仓库 | 线程所属项目的仓库，仍在 `$HOME/workspace/repo` |

实施时不得偏离的取舍（都已由主人确定）：

- 关联仓库**不自动跑 setup**，不注入关联项目的环境变量与密钥。取 git 令牌时用关联项目自己的 `git/<主机>/token`。
- **快照与预热池只带种子，不带挂载**。挂载仍在 resume 脚本之前处理（项目快照只在 `setup.run` 应答之后、resume 之前拍，`internal/orbs/link.go` `afterSetupSnapshot`）；`ORYN_LINKED_*` 环境变量只出现在 `.oryn/resume` 与 agent 的环境里，`.oryn/setup` 里没有。
  - 后续修订（种子）：原先每条新线程都从远端完整克隆关联仓库，线上 oryn-core（约 856 MB、4.9 万个提交）让 orb 就绪多等约 15 秒。现在项目缺省挂载（`auto_mount`）的关联仓库是**种子**：控制面只给还没有线程的池 orb（warming / idle / prebuild）下发 `linkedSeeds`（`internal/orbs/linked.go` `seedsFor`），orbd 在 setup 脚本之前把它们克隆到 `~/workspace/linked/<挂载名>` 并记进 `~/.oryn/linked-seeds.json`（`internal/orbdrt/linkedseeds.go`），于是进入项目快照与预热池；种子不写进 `linked-repos.json`，不进 agent 的工作区根。线程的挂载清单到达时（`applyLinkedRepos`），挂载的种子 fetch 并移到基线最新提交后转为挂载，没挂载、也不在本次 `linkedSeeds` 里的删除；工作区归档导入的同名检出取代种子。种子（挂载名、项目、仓库、分支、浅克隆）进 `projectConfigHash`，缺省挂载一变，旧快照与池 orb 作废；没有种子的项目哈希不变。
- **不做卸载**：没有删除 `orb_repos` 行的接口；在项目设置里删掉关联不影响已挂载的线程。
- 只有「新开 orb 的工作线程」能在创建时选关联仓库。Runner、box、挂到已有 orb 的新线程不能选（后者直接看到那台 orb 已挂的）。
- 不可信线程一律不挂，显式指定则拒绝。可信的自动线程（定时、Webhook、GitHub 触发）照常带上缺省挂载。
- 线程中途挂载：agent 可直接执行，不需主人确认；不可信线程与全自动线程不可用；主人可在信息面板挂。
- 关联不传递；每个项目最多 8 条关联；每台 orb 最多挂 8 个仓库；只有绑定了仓库地址或 Oryn 托管仓库的未归档项目能被关联，已有的关联在对方不可用时于建线程时跳过。
- 门禁按目标仓库所属项目；没挂载的其它仓库沿用主项目门禁。
- 线程「已交付」= 没有打开的关联 PR，且至少有一个已合并的 PR 或有推到主项目托管基线的记录。关闭未合并的 PR 不计。
- 挂载了项目 B 的线程可以提及、读取、互取 B 项目的工作线程，按挂载单向生效；全自动线程不适用（与现有 `project`、`space` 关系的限制一致）。
- Core 改三处（见 S1），提 PR 到 `oryn` 分支，不从 `oryn-v19.4.3-12` 回补。Oryn 现在钉的 Core 已有额外工作区根并在 RPC 模式轮询 `--config` 文件，S2 至 S7 不依赖新 Core。`@git:` 的分支与提交候选不扩展到关联仓库。

### 1. 契约

#### 1.1 迁移 `internal/store/migrations/0122_project_links.sql`

```sql
-- +goose Up
CREATE TABLE project_links (
    project_id        TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    linked_project_id TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    mount_name        TEXT    NOT NULL,
    auto_mount        BOOLEAN NOT NULL DEFAULT 0,
    note              TEXT    NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    PRIMARY KEY (project_id, linked_project_id),
    UNIQUE (project_id, mount_name),
    CHECK (project_id <> linked_project_id)
) WITHOUT ROWID;
CREATE INDEX project_links_linked ON project_links (linked_project_id);

CREATE TABLE orb_repos (
    orb_id     TEXT    NOT NULL REFERENCES orbs (id) ON DELETE CASCADE,
    project_id TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    mount_name TEXT    NOT NULL,
    state      TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'ready', 'failed')),
    error      TEXT,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (orb_id, project_id),
    UNIQUE (orb_id, mount_name)
) WITHOUT ROWID;
CREATE INDEX orb_repos_project ON orb_repos (project_id);
```

同一迁移重建 `thread_work_states`（原表见 `0089`）：新表多一列 `project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE`，主键 `(thread_id, project_id)`，其余列不变；`INSERT … SELECT` 时 `project_id` 取 `threads.project_id`，线程没有项目的行丢弃。Down：只保留 `project_id` 等于线程项目的行，恢复原表，再 `DROP TABLE orb_repos; DROP TABLE project_links;`。

orb 是软删除，`orb_repos` 行因此保留（恢复时要读）。项目被删除时它的 `orb_repos` 行级联删除，目录留在盘上但不再放行、不再保存，不做额外处理。

#### 1.2 挂载名

- 规则 `^[a-z0-9][a-z0-9._-]{0,39}$`。
- 环境变量名 `ORYN_LINKED_` + 挂载名转大写后把非 `[A-Z0-9]` 的字符换成 `_`。同一项目里两个挂载名换算后相同 → `409 mount_name_conflict`。
- 缺省挂载名：仓库地址最后一段去掉 `.git`、转小写、非法字符换成 `-`、去掉开头的非字母数字、截到 40 字符；托管项目用项目名同样处理；结果为空用 `repo`；与已有挂载名或环境变量名冲突时依次试 `-2`、`-3`……

#### 1.3 REST（`schema/openapi.yaml`）

| operationId | 接口 | 说明 |
|---|---|---|
| `listProjectLinks` | `GET /api/v1/projects/{id}/links` | `{links: ProjectLink[], linkedBy: ProjectLinkRef[]}`，`links` 按 `mountName` 排序 |
| `putProjectLink` | `PUT /api/v1/projects/{id}/links/{linkedProjectId}` | 请求体 `PutProjectLinkRequest{mountName?, autoMount?, note?, reverse?}`，返回 `ProjectLink`。新建时 `mountName` 省略取缺省、`autoMount` 省略为 `false`；更新时省略的字段不变。`reverse: true` 且对方还没有关联本项目时，同一事务在对方项目里建一条（`autoMount: false`，缺省挂载名，`note` 为空）；对方已有则不动 |
| `deleteProjectLink` | `DELETE /api/v1/projects/{id}/links/{linkedProjectId}` | `204`；只删这一个方向 |
| `mountThreadLinkedRepo` | `POST /api/v1/threads/{id}/linked-repos` | 请求体 `{projectId}`；写入 `orb_repos`（`pending`）后立即回 `202` 与 `LinkedRepo`，克隆在后台进行；该项目已挂载时回 `200` 与现有行 |

错误码（沿用各包现有的错误类型与 HTTP 映射）：

- `putProjectLink`：`not_found`（任一项目不存在）；`invalid`（自己关联自己、对方没有仓库也不是托管仓库、对方已归档、挂载名不合规、`note` 超过 500 字符）；`409 mount_name_conflict`；`409 link_limit`（本项目已有 8 条且这是新建）。`reverse` 一侧若因对方已满 8 条或缺省名无法生成而建不了，整个请求按同样的错误码失败。
- `mountThreadLinkedRepo`：`not_found`；`invalid`（线程没有项目、项目没有这条关联、对方不可用、线程在 Runner / box / 协调宿主上、线程不可信）；`409 mount_limit`（orb 已挂 8 个）；`409 workspace_saved`（线程的 orb 已回收，`orb_id` 为空）。

```yaml
ProjectLink:
  type: object
  required: [projectId, linkedProjectId, linkedProjectName, mountName, autoMount, note, available]
  properties:
    projectId: { type: string }
    linkedProjectId: { type: string }
    linkedProjectName: { type: string }
    repo: { type: string, description: 'GitHub 仓库写 owner/repo，其它写仓库地址；托管仓库省略' }
    hosted: { type: boolean }
    mountName: { type: string, pattern: '^[a-z0-9][a-z0-9._-]{0,39}$' }
    autoMount: { type: boolean }
    note: { type: string, maxLength: 500 }
    available: { type: boolean, description: '对方未归档且有仓库' }
ProjectLinkRef:
  type: object
  required: [projectId, projectName, mountName]
LinkedRepo:
  type: object
  required: [projectId, projectName, mountName, state]
  properties:
    projectId: { type: string }
    projectName: { type: string }
    mountName: { type: string }
    repo: { type: string }
    baseBranch: { type: string }
    state: { type: string, enum: [pending, ready, failed] }
    error: { type: string }
    workState: { $ref: '#/components/schemas/ThreadWorkState' }
```

其它字段与参数：

- `CreateThreadRequest.linkedProjects`：`string[]`（项目 id，`maxItems: 8`），加在 `todoId` 之后。省略 = 取主项目 `auto_mount` 的关联；`[]` = 不挂。
- `Thread.linkedRepos`：`LinkedRepo[]`，`readOnly`，加在 `workspace` 之后，空时省略。`Thread.workState` 仍只表示主仓库。
- `GET /api/v1/threads` 加查询参数 `linkedProject`（项目 id）：只返回挂载了该项目的线程，可与 `archived` 叠加。
- `FsRoots.linked`：`[{mountName, path}]`，只列克隆成功的。
- orbd 本机 git 接口（`/git/status`、`/git/commits` 等凡是接受 `root` 的）加查询参数 `mount`，与 `root` 同时出现回 `400`；orbd 解析为 `$HOME/workspace/linked/<mount>`，目录不存在回与「不是仓库」相同的结果。控制面代理 `internal/api/orbproxy.go:337` `orbBaseBranch` 在请求带 `mount` 时按 `(orb_id, mount_name)` 查 `orb_repos`，注入该项目的 `base_branch`；查不到回 `404`。
- WS 帧 `{type: "project_links.changed", projectId}`：关联两端的项目各发一条。挂载状态变化经现有的线程更新帧推送。
- `internal/coord/apipolicy.go`：`listProjectLinks` 放进项目读操作一组（`:157`）；`putProjectLink`、`mountThreadLinkedRepo` 放进写操作一组（`:159`）；`deleteProjectLink` 放进需确认一组（`:174`）。`internal/coord/apispec_test.go` 里写死的路由数 `557` 改为 `561`。

#### 1.4 控制面 ↔ orbd（ctl link）

- hello feature 字面量 `linked-repos`；控制面常量 `FeatureLinkedRepos`（`internal/orbs/projsnap.go` 常量块）。
- `LinkCtlSetupRunParams.linkedRepos`：`LinkCtlLinkedRepo[]`，是该 orb 的完整挂载清单（不论状态），`setup.run`、`resume.run`、`linked.apply` 都带。orb 没有该 feature 时控制面清空这个字段。

```yaml
LinkCtlLinkedRepo:
  type: object
  required: [mount, url, shallow, projectId, name]
  properties:
    mount: { type: string }
    url: { type: string }
    branch: { type: string }
    shallow: { type: boolean }
    previousUrls: { type: array, items: { type: string } }
    projectId: { type: string }
    name: { type: string, description: 关联项目的名字 }
    repo: { type: string, description: 'owner/repo 或仓库地址，给提示词用' }
    baseBranch: { type: string }
    note: { type: string }
LinkCtlLinkedRepoResult:
  type: object
  required: [mount, ok]
  properties:
    mount: { type: string }
    ok: { type: boolean }
    error: { type: string, description: 克隆失败原因 }
    lfsError: { type: string, description: 'LFS 对象没取下；ok 仍为 true' }
    head: { type: string }
```

- `LinkCtlSetupRunResult.linkedRepos`：`LinkCtlLinkedRepoResult[]`（`LinkCtlResumeRunResult` 是它的 `$ref`，自动带上）。`deferResume` 的 `setup.run` 不执行关联仓库步骤，该字段省略。
- 新 ctl 方法 `linked.apply`（控制面 → orbd，枚举名 `MethodLinkedApply`）：参数类型 `LinkCtlSetupRunParams`，结果 `LinkCtlLinkedApplyResult{linkedRepos: LinkCtlLinkedRepoResult[]}`。不跑任何脚本，不改记住的 setup 参数。
- orbd 的关联仓库步骤 `applyLinkedRepos`（新文件 `internal/orbdrt/linked.go`），对清单里每一项按顺序：
  1. 校验 `mount` 符合 1.2 的规则，否则该项 `ok: false, error: "invalid mount name"`。
  2. 目录 `dir = $HOME/workspace/linked/<mount>`。`hasCheckout(dir)` 为真：调 `r.followOrigin(ctx, dir, &apigen.LinkCtlSetupRepo{URL, PreviousUrls})`，不 fetch、不改检出，记 `ok: true`。
  3. 否则若 `dir` 存在且非空（上次克隆中断的残留）：`os.RemoveAll(dir)`。
  4. `git clone [--depth 1] [--branch <branch>] -- <url> <dir>`，环境 `skipSmudge(env)`，超时 `setupTimeout`，日志进 `setup.log` 的 `apigen.Clone` 类别。失败：`ok: false, error: "git clone: …"`，继续下一项。
  5. 成功后 `r.lfsPull(ctx, lg, dir, envList(env))`，失败只记 `lfsError`。
  6. `head` 取 `r.gitRev(ctx, dir, envList(env), "HEAD")`。
- 步骤结束后原子写三样东西（`writeFileAtomic`）：
  - `~/.oryn/linked-repos.json`：数组，每项 `{mount, path, projectId, name, repo, baseBranch, note, ok, error}`，含失败的项。
  - `~/.oryn/linked-overlay.yml`：没有成功项时内容为 `{}`；否则

    ```yaml
    workspace:
      additionalDirectories:
        - /home/user/workspace/linked/oryn-core
    ```

  - 在 `r.envMu` 下把 `ORYN_LINKED_<KEY>=<绝对路径>`（只含成功的项）并进 `r.setupEnv`，并写进本次 resume 脚本用的 `env`。先删掉 `r.setupEnv` 里已有的 `ORYN_LINKED_` 前缀键再写。
- 调用位置：`internal/orbdrt/setup.go` `runSetupLocked` 里紧挨在「5. resume 脚本」（`:378`）之前，`full` 与否都执行；`deferResume` 的提前返回（`:358-363`）在它之前，所以不执行。清单为空也要执行（把 json 写成 `[]`、覆盖层写成 `{}`）。
- `linked.apply` 的处理（`runLinkedApply`）：`r.acquireSetup(ctx)`，返回时 `r.releaseSetup()`；写 git 出站配置但**不清旧条目**；再 `applyLinkedRepos`。为此把 `runSetupLocked` 里「2. git」那一段（`:229-275`）提成 `func (r *Runtime) writeGitEgress(ctx context.Context, lg *setupLogger, env map[string]string, gitHosts []string, clear bool) *link.CtlError`，`runSetupLocked` 传 `clear: true`，`runLinkedApply` 传 `false`。
- 工作线程的 agent 启动：`internal/orbdrt/agent.go:973` `orbAgentArgs` 在记忆覆盖层之后追加 `--config ~/.oryn/linked-overlay.yml`；调用前若文件不存在先写成 `{}`（Core 对缺失的 `--config` 文件启动失败）。只对工作线程加：`agent.go:860-865` 那条分支与协调宿主、电脑、设计引擎的启动参数不加。

#### 1.5 orb 内 CLI 与派线程（经 `~/.oryn/orbd.sock` 转控制面）

| 方法 | 参数 → 结果 |
|---|---|
| `repo.list`（新，`MethodRepoList`） | `{threadId}` → `{mounted: [{name, path, project, repo, state, error?}], available: [{name, project, repo, note}]}`。`available` 是主项目里可用但还没挂的关联 |
| `repo.add`（新，`MethodRepoAdd`） | `{threadId, name}` → `{name, path, state, error?}`。`name` 是主项目关联里的挂载名。阻塞到克隆结束，最多 5 分钟，超时返回 `state: "pending"` |
| `thread.create` | 加 `linked?: string[]`（新线程所属项目的挂载名；省略 = 缺省挂载，`[]` = 不挂） |
| `thread.pull` | 加 `mount?: string`（调用方 cwd 所在的关联仓库的挂载名；cwd 在主仓库时省略） |
| `github.prepare` | 加 `mount?: string`（省略 = 主仓库） |

- `repo.add` 的拒绝：不在主项目关联里或对方不可用 → `invalid_params`；不可信线程、全自动线程 → `forbidden`，原因 `linked repositories cannot be added from untrusted or automated threads`；orb 已挂 8 个 → `invalid_params`；限速每线程每小时 6 次（`internal/coord/limit.go` 新增 `repoAddRules`，写法同 `todoFixRules`）。审计动作字面量 `repo_add`，加进 `schema/openapi.yaml` 的 `AutomationAction.action` 枚举。`path` 一律是 `~/workspace/linked/<name>` 这个字面形式。
- Runner 与协调宿主的 sock 不提供这两个方法（加进 `internal/orbdrt/runner_test.go:390` 的拒绝列表与 `coordinator_test.go:499,529` 的过滤与映射表）。
- `thread.pull` 的仓库解析（`internal/coord/orbmethods.go:398` `onThreadPull`）：先定「要取的项目」：`mount` 为空是调用方线程的项目，否则是调用方 orb 上该挂载名对应的项目（查不到 → `invalid_params`）。再在来源线程上找它：来源线程的项目就是它 → 取来源主仓库（`OrbSyncPrepareRequest` 不带 `mount`）；否则来源 orb 的 `orb_repos` 里有它且 `state = 'ready'` → `OrbSyncPrepareRequest.mount` 填来源那边的挂载名；都不是 → `invalid_params`，原因 `thread <id> has no checkout of project <name>`。orbd `internal/orbdrt/syncapi.go:195` 在请求带 `mount` 时把根换成关联仓库目录。ref 命名不变（ref 建在调用方 cwd 的仓库里，两个仓库互不干扰）。
- CLI 怎么得到 `mount`：`cmd/oryn/orb_thread.go` `threadPull` 已经取了 cwd 仓库的顶层目录；顶层目录等于 `$HOME/workspace/linked/<名>` 时 `mount = <名>`，否则省略。
- `LinkCtlThreadListItem.relation` 枚举加 `linked`，`x-enum-varnames` 加 `ThreadRelationLinked`。

#### 1.6 出站策略（`internal/egress`）

- `Policy.GitRepos[host]`：追加每个已挂载的非 GitHub https 仓库的 `NormalizeRepo(path)`。
- `Policy.HostedGit` 类型由 `*HostedGitRoute` 改为 `[]HostedGitRoute`。`resolveGit`（`egress.go:855-882`）：`hosted` = 存在 `Host == host` 的路由；在这些路由里找 `Repo == req.repo` 的一条取它的 `ProjectID`，找不到回 `denyHostedOther`。
- `Resolver.GitToken(host string)` 改为 `GitToken(host, repo string)`；`resolveGit` 与 `internal/egress` 下全部调用点（`rg -n "GitToken\(" internal`）传仓库，拿不到仓库的调用点传 `""`。实现 `internal/orbs/egress.go:193`：github.com 分支不变；其它主机先定项目（`repo` 与主项目仓库相同 → 主项目；与某个已挂载项目的仓库相同 → 该项目；否则主项目），取该项目的 `ProjectGitToken`，读取出错直接拒绝，没有再回落全局 `GitToken(host)`。
- `GitHubAccess` 加 `RepoGates map[string]*GateConfig`：键是小写 `owner/repo`，只放已挂载的 GitHub 仓库（值可以是 `nil`，表示该项目没开门禁）；`Gates` 仍是主项目门禁。新增 `func (a *GitHubAccess) gatesFor(repo string) *GateConfig`：`repo` 小写后在 `RepoGates` 里有键就用它的值，否则 `Gates`。
- `internal/egress/gate.go`：`pushGate()` / `prGate()` 改为 `pushGate(repo string)` / `prGate(repo string)`，内部用 `g.gh.gatesFor(g.repoName(repo))`；`prBodyProblem(op.Body, g.gh.Gates)`（`:256`）改用 base 仓库的门禁。各调用点传入的仓库：`push` 用 `w.Repo`，`branchUpdate` 用它已有的 `repo` 参数，`prCreate` 与 `CatRefUpdate` / `CatRefUnknown` 用 `opRepo(op)`。
- `g.repoName(repo)`：`RepoGates` 为空，或 `repo` 含 `/` → 原样返回；否则（数值 id 或 node id）调新增的 `GateLookup.RepoName(repo string) (string, error)` 换成 `owner/repo`，出错返回 `""`（于是回落主项目门禁）。结果在 `Handler` 里按 `repo` 缓存，做法与 `defaultBranch`（`gate.go:427-445`）相同，TTL 用同一个常量。控制面实现放 `internal/github/gates.go`：`func (s *Service) RepoName(ctx, orbID, repo string) (string, error)`，用 `gateSlot` + `gateRepo` 取 `FullName`；`NoGateLookup` 返回 `"", nil`；`internal/orbs/egress.go` 的 `egressResolver` 转发。
- `active()`：`g.gh.Gates` 或任一 `RepoGates` 的值开了 `Push` 或 `PR` 即为真，其余不变。
- `GateLookup.Prepared(sha, level string)` 改为 `Prepared(repo, sha, level string)`，两个调用点（`gate.go:238` `prCreate`、`:306` `branchUpdate`）传 `g.repoName(…)` 的结果。控制面 `internal/github/tools.go` `Prepared(ctx, orbID, repo, sha, level)`：门禁取 `repo` 对应的项目（已挂载项目的 GitHub 仓库与它相同 → 该项目；否则 orb 的项目），只认 `gates_hash` 等于该项目当前 `orbs.GitHubGatesHash` 的记录。`github_prepare` 表不改。
- `RepoGates` 为空时以上各处行为必须与改动前逐字节相同（现有 gate 测试不改就应通过）。
- 策略缓存：挂载行有增加时，在 `s.mu` 下 `s.policyGen++` 并 `delete(s.policies, orbID)`。`internal/orbs/gates.go:136` `InvalidateProjectPolicies(projectID)` 的匹配条件加「该 orb 在 `orb_repos` 里挂了 `projectID`」。

#### 1.7 工作区归档（`internal/orbdrt/wsarchive.go`、`internal/wsinspect`）

- 新段种类 `wsSecLinked`，tar 前缀 `linked/<挂载名>/`，内容规则与 `repo/` 段相同（整个 `.git` 加 `git ls-files --cached --others --exclude-standard` 的文件，嵌套仓库同样递归）。段的来源是 `~/.oryn/linked-repos.json` 里 `ok: true` 且 `hasCheckout` 的挂载；plain 模式（`~/workspace` 没有 `.git`）遍历 `~/workspace` 时跳过 `linked/` 目录，关联仓库仍走 `linked/` 段。
- `WorkspaceInspect.linked`：`{<挂载名>: {head, refs, indexTree, status, shallow, tree}}`，字段含义与顶层同名字段相同，没有挂载时省略。`wsinspect.Diff` 在 `tree` 之后按挂载名排序逐个比对，差异路径形如 `linked.oryn-core.head`；一边有另一边没有的挂载名报 `linked.<名>`。
- 导入：`wsExtract.classify` 放行 `linked/<名>/`（名须符合 1.2）；应用时对每个出现的挂载名先 `os.RemoveAll($HOME/workspace/linked/<名>)` 再解包。
- 恢复与跨 provider 热换的新 orb 先复制来源 orb 的 `orb_repos`（S4），导入后的 `resume.run` 看到已有检出就跳过克隆。
- 测试替身 `internal/threads/threadstest/harness_ws.go` 同步认识 `linked` 段与 `WorkspaceInspect.linked`。

#### 1.8 提示词（`internal/orbdrt/assets/oryn-orb.ts`）

`readOryn("linked-repos")` 非空时，`before_agent_start`（`:3031-3048`）追加一节，标题 `# 关联仓库`，正文：

```
这个线程除主仓库（~/workspace/repo）外还挂载了下面的关联仓库，它们是独立的 git 仓库：
- <path>：项目「<name>」，<repo>，基线分支 <baseBranch>。<note>
- <path>：挂载失败（<error>），目录不可用。
规则：
- 每个仓库分别提交、推送、开 PR。跨仓库的改动在各自的 PR 正文里写 `Depends on <owner>/<repo>#<N>`，并说明合并顺序。
- 关联仓库的 PR 与 issue 写全名：pr://<owner>/<repo>/<N>。提交用 commit.draft({ repo: "<path>" })。
- 关联仓库里的 git 命令用 `git -C <path> …`；`git://` 地址读的是主仓库。
- 关联仓库没有装依赖，也没有跑过它的 setup；需要时在它的目录里执行它自己的 `.oryn/setup`。
- 推送门禁按仓库所属项目算：对关联仓库运行 github_prepare 时带 repo: "<挂载名>"。
- 主人消息里以挂载名开头的路径（如 <mount>/src/x.ts）指关联仓库里的文件；裸 `#N` 指主仓库的 issue / PR，指向不明时两边核对或先问。
- `oryn repo ls` 列出已挂载与可挂载的关联仓库；需要另一个关联仓库时 `oryn repo add <名字>`。
```

`baseBranch`、`note` 为空时省略对应片段。Oryn 升钉到带 S1 改动的 Core 之后（S8），把「`git://` 地址读的是主仓库」一句换成「读关联仓库用 `git://…?repo=<path>`」，并加一条「`write conflict://*` 用同一份内容时不能跨仓库，逐编号写」。

`github_prepare` 工具（`oryn-orb.ts:1681-1713`）的参数在 `reason` 之后加 `repo: z.string().optional()`，说明文字「关联仓库的挂载名；省略 = 主仓库」，转成 sock 参数 `mount`。

### 2. 步骤

依赖：S0 → S2 → S3 →（S4、S5、S6、S7 互不依赖，可按任意顺序）→ S8。S1 在另一个仓库，与其它步骤无依赖。每步结束时树必须能构建、该步列出的检查通过，然后提交。

#### S0 契约落库与生成

1. 新建 1.1 的迁移。新建 `internal/store/project_links_migration_test.go`，仿 `internal/store/project_todos_migration_test.go`（`downTo(ctx, t, p, 121)`）：断言 Up 后三张表的形状、`thread_work_states` 现有行回填了线程的项目、没有项目的线程的行被丢弃、Down 后恢复原主键。
2. 新建 `internal/store/queries/project_links.sql`，查询名与语义：
   - `ListProjectLinks :many`：按 `project_id`，JOIN `projects` 取对方的 `name, repo_url, hosted, base_branch, archived_at`，`ORDER BY mount_name`。
   - `ListProjectLinkedBy :many`：按 `linked_project_id`，JOIN 取来源项目的 `name`，`ORDER BY name`。
   - `GetProjectLink :one`、`CountProjectLinks :one`、`UpsertProjectLink :exec`（`ON CONFLICT (project_id, linked_project_id) DO UPDATE`）、`DeleteProjectLink :execrows`。
   - `InsertOrbRepo :execrows`（`ON CONFLICT DO NOTHING`）、`CopyOrbRepos :exec`（`INSERT INTO orb_repos (orb_id, project_id, mount_name, state, created_at) SELECT @to_orb, project_id, mount_name, 'pending', @now FROM orb_repos WHERE orb_id = @from_orb ON CONFLICT DO NOTHING`）、`ListOrbRepos :many`（按 `orb_id`，JOIN `projects` 取 `name, repo_url, hosted, base_branch, shallow_clone, github_prev_urls, github_gates, archived_at`，`ORDER BY mount_name`）、`ListAllOrbRepos :many`（同上不带条件）、`GetOrbRepoByMount :one`、`CountOrbRepos :one`、`CountPendingOrbRepos :one`、`SetOrbRepoState :exec`（按 `orb_id, mount_name`）、`ListOrbIDsByRepoProject :many`、`ListArchiveOrbs :many`（`SELECT id, orb_id FROM workspace_archives WHERE deleted_at IS NULL`）。
3. `internal/store/queries/thread_work_states.sql`：`UpsertThreadWorkSample` 加 `project_id`，冲突键 `(thread_id, project_id)`；`SetThreadWorkVerdict`、`GetThreadWorkState`、`DeleteThreadWorkState` 的条件加 `project_id = @project_id`；新增 `DeleteThreadWorkStates :exec`（按线程全删）与 `ListThreadWorkStatesByThread :many`；`ListProjectThreadWorkStates` 改为 `WHERE project_id = @project_id`；`ThreadPullHeadMatches` 不动。
4. `internal/store/queries/threads.sql` `ListThreadPullCandidates`（`:85`）：把 `@siblings` 分支里的 `(project_id = CAST(@project_id AS TEXT) OR space_id = CAST(@space_id AS TEXT))` 改为 `(project_id = CAST(@project_id AS TEXT) OR space_id = CAST(@space_id AS TEXT) OR project_id IN (SELECT r.project_id FROM orb_repos r WHERE r.orb_id = CAST(@orb_id AS TEXT)))`，新增参数 `orb_id`（调用方线程的 orb，没有时传 `''`）；查询上方的注释补一句。「调用方不是全自动、对方 orb 不是全自动」的限制因此自动适用于新关系。
5. `schema/openapi.yaml`：1.3、1.4、1.5、1.7 的全部 schema、字段、参数、方法枚举（`linked.apply`、`repo.list`、`repo.add` 加在 `LinkCtlMethod` 的 `todo.remove` 之后，`x-enum-varnames` 同步）、`AutomationAction.action` 的 `repo_add`、`relation` 的 `linked`。同步改 `ThreadWorkspace` 的描述，写明保存范围包含 `~/workspace/linked/<挂载名>`。
6. `make gen`。让树重新编译：`internal/workstate`、`internal/stats`、`internal/threads/convert.go` 等调用改了签名的查询处，一律传线程自己的项目 id（行为不变）；`onThreadPull` 等处给 `ListThreadPullCandidates` 传调用方的 `orb_id`（挂载表还是空的，行为不变）；`web/src/mock` 与类型引用补到能通过 `bun run check`。

#### S1 Core 的三处改动（仓库 `Lynricsy/oryn-core`，分支 `oryn`）

把仓库克隆到 `~/workspace/oryn-core`，从 `origin/oryn` 开分支 `feat/linked-repos`。遵守该仓库 `ORYN.md`：尽量只新增文件，对现有文件的每处改动登记进「对现有文件的改动（例外清单）」，只用 `bun run fmt:tools` 与 `bun run lint:tools`。路径相对 `packages/coding-agent/`。

1. **`git://…?repo=<路径>`**
   - 新文件 `src/internal-urls/oryn-git-repo.ts`：`export function resolveGitUrlCwd(url: InternalUrl, context: ResolveContext | undefined): string`。`repo` 查询参数为空 → `resolveCwd(context)`；否则把它按「绝对路径原样、`~` 与 `~/…` 展开到家目录、其余相对会话 cwd」解析后返回。
   - `src/internal-urls/git-protocol.ts` `resolve`（`:1117`）：`const cwd = resolveCwd(context)` 换成 `const cwd = resolveGitUrlCwd(url, context)`。不是 git 仓库时沿用下一行现有的报错。`complete` 不改。若 `parseGitUrl` 或某个子处理对未知查询参数报错（unverified — confirm first），在那里放行 `repo`。
   - `src/prompts/internal-urls/git.md` 加一行：`?repo=<path>` 读另一个仓库（绝对路径、`~/…` 或相对 cwd），可与其它查询参数并用。
   - 新测试 `test/oryn-git-repo.test.ts`：两个临时仓库 A（cwd）与 B。`git://log?repo=<B 的绝对路径>` 的内容含 B 的提交标题、不含 A 的；相对路径 `../B` 同样；`?repo=<不是仓库的目录>` 抛出含 `git:// requires a git repository` 的错误；不带 `repo` 的结果与改动前相同。
2. **`conflict://*` 跨仓库拦截**
   - 新文件 `src/tools/oryn-conflict-scope.ts`：`export function assertSingleWorktree(entries: readonly ConflictEntry[]): void`。对每个条目取 `vcs.git(path.dirname(entry.absolutePath))?.info().repoRoot`（`vcs` 来自 `@oh-my-pi/pi-natives/vcs`，用法同 `src/commit/selective/draft.ts:284-286`），不在任何仓库里的条目不计。得到的不同 `repoRoot` 多于一个时抛 `ToolError`，文本：

     ```
     conflict://* with one content for every block would rewrite conflicts in <N> repositories. Resolve them per id:
     <repoRoot 1>: #<id> #<id>
     <repoRoot 2>: #<id>
     Write conflict://* with one `<id>: @ours|@theirs|@base` line per block, or write conflict://<id> one at a time.
     ```

   - `src/tools/conflict-uri.ts` `resolveAllConflicts`：在算出 `directives`（`:363`）之后、`selectedEntries`（`:372`）之前加 `if (!directives) assertSingleWorktree(allEntries);`。
   - 新测试 `test/oryn-conflict-scope.test.ts`：两个仓库各有已登记冲突，统一内容 `@ours` → 抛错，文本含两个仓库根与各自的编号，两边文件未被改动；同样的状态用逐编号内容 → 两边都按指定处理；只有一个仓库的多个冲突用 `@ours` → 全部处理；主仓库与它的子模块各有冲突用 `@ours` → 抛错。
3. **`@` 文件提及搜索额外工作区根**
   - `src/autocomplete/mentions/sources/files.ts`：`FilesMentionHost` 加 `readonly additionalRoots?: () => readonly string[]`。`src/autocomplete/mentions/engine.ts`：`UnifiedMentionEngineOptions` 加同名可选项并在构造 `FilesMentionSource`（`:87`）时传入。`src/modes/rpc/rpc-mode.ts:5665`：加 `additionalRoots: () => session.sessionManager.getAdditionalDirectories()`。
   - 新文件 `src/autocomplete/mentions/sources/oryn-extra-roots.ts`，导出两个函数供 `files.ts` 调用：
     - `matchExtraRoot(head, roots)`：查询的第一段等于某个根的目录名（`path.basename`，多个根同名取第一个）时返回该根。`FilesMentionSource.isKnownDirSync(head)` 在原判断为假时再用它判一次，让 `oryn-core/src/x` 被当成文件查询而不是模型名。
     - `searchExtraRoots({ roots, base, query, limit, signal })`：对每个根跑与主搜索相同参数的 `fuzzyFind`（`hidden`、`gitignore`、`cache`、`timeoutMs` 照抄 `files.ts` 的模糊搜索调用），返回的候选标签是 `<根目录名>/<根内相对路径>`，`insertText` 用 `files.ts` 现有的 `formatFileInsertText(path.relative(base, 绝对路径), …)`。
   - `files.ts` 的模糊搜索分支里：查询第一段命中某个根 → 只在该根里用剩余部分搜索，结果代替主搜索结果；否则主搜索结果之后追加 `searchExtraRoots` 的结果，总数不超过 `MAX_FILE_ITEMS`。路径式查询（`/`、`~/`、`../` 开头）与目录逐级列出的分支不改。`additionalRoots` 未提供或为空时不产生任何额外调用。
   - 新测试 `test/oryn-mention-extra-roots.test.ts`：cwd 仓库 A 与额外根 B（B 里有 `src/only-in-b.ts`）。查询 `only-in-b` 的候选里有标签 `B/src/only-in-b.ts`，其 `insertText` 是 `@../B/src/only-in-b.ts`；查询 `B/only` 只返回 B 里的文件；不传 `additionalRoots` 时查询 `only-in-b` 没有该候选。
4. 在 `ORYN.md` 的例外清单末尾加一条「关联仓库支持」，列出上面改到的现有文件与各自的改动行数级别。
5. 检查：`bun run check:ts`；`bun test packages/coding-agent/test/oryn-git-repo.test.ts packages/coding-agent/test/oryn-conflict-scope.test.ts packages/coding-agent/test/oryn-mention-extra-roots.test.ts packages/coding-agent/test/internal-urls/git-protocol.test.ts packages/coding-agent/test/tools/conflict-integration.test.ts packages/coding-agent/test/tools/conflict-batch-writes.test.ts packages/coding-agent/test/file-mentions.test.ts`。
6. 推送分支并对 `oryn` 开 PR，标题 `feat(coding-agent): ✨ 关联仓库：git://?repo=、conflict://* 跨仓库拦截、@ 搜索额外根`。不合并、不打 tag。

#### S2 关联配置（项目设置）

1. 新包 `internal/links`，结构仿 `internal/todos`（服务持有 `*store.Store` 与发布回调）：
   - `func (s *Service) List(ctx context.Context, projectID string) ([]apigen.ProjectLink, []apigen.ProjectLinkRef, error)`
   - `func (s *Service) Put(ctx context.Context, projectID, linkedID string, in apigen.PutProjectLinkRequest) (apigen.ProjectLink, error)`：一个事务里完成校验、上限、命名、`reverse`。
   - `func (s *Service) Delete(ctx context.Context, projectID, linkedID string) error`
   - `func (s *Service) Resolve(ctx context.Context, projectID string, sel *[]string) ([]orbs.LinkedMount, error)`：`sel == nil` → `auto_mount` 且可用的关联；否则按项目 id 逐个取，不在关联里或不可用 → `invalid`，超过 8 个 → `invalid`。
   - `func (s *Service) ResolveNames(ctx context.Context, projectID string, names *[]string) ([]orbs.LinkedMount, error)`：同上，按挂载名。
   - `func DefaultMountName(p db.Project) string`、`func EnvKey(mount string) string`、`func ValidMountName(s string) bool`（orbd 也用，放在不依赖 store 的文件里）。
   - `repo` 展示值：`orbs.HTTPSRepo(url)` 解析成功且主机是 `github.com` → `owner/repo`；否则原地址；托管项目省略。
   - 类型 `orbs.LinkedMount struct{ ProjectID, MountName string }` 定义在 `internal/orbs`（`links` 引用 `orbs`，反向不引用）。
2. `internal/api/projectlinks.go`（三个处理函数，仿 `internal/api/projecttodos.go`）、`internal/api/area.go`、`internal/server/server.go`（构造并注入，位置在 todos 服务旁，`:332-344`）、`internal/realtime/public.go`（`project_links.changed`，仿 `:589` 的待办帧）、`internal/coord/apipolicy.go` 与 `apispec_test.go`（1.3）。
3. Web 数据层：`web/src/api/project-links-queries.ts`（键 `["projects", id, "links"]`；`useProjectLinks(projectId)`、`usePutProjectLink()`、`useDeleteProjectLink()`、`useRealtimeProjectLinksSync()`，仿 `project-todos-queries.ts`）；`web/src/realtime/socket.ts` 加 `onProjectLinksChanged` 一套（仿 `:457-472`，重连对账处 `:981` 发一次全量失效，`handle` 的 switch 加 `case "project_links.changed"`）；在调用 `useRealtimeProjectTodosSync` 的同一处调用新 hook；`web/src/mock/` 加 `project-links.ts` 与三个路由。
4. 项目设置页：`web/src/pages/projects/settings/ProjectSettingsPage.tsx` 的 `SETTINGS_TABS` 加 `"linked"`（排在待办相关分组之后）、`TAB_ICON` 用 `link`、`TAB_BODY` 加 `linked: LinkedTab`。新文件 `LinkedTab.tsx`：
   - 列表每行：对方项目名（链接到它的主页）、`repo`、挂载名输入框（失焦保存）、开关「新线程缺省挂载」、说明输入框（失焦保存，占位「给 agent 的一句话说明」）、删除按钮（确认后删）。`available: false` 的行置灰并标「对方项目已归档或没有仓库」。
   - 「添加关联」对话框：项目下拉（排除自己、已关联的、已归档的、没有仓库的）、挂载名（选中项目后预填服务端规则算出的缺省名，前端用同一规则预览，以服务端返回为准）、复选框「新线程缺省挂载」（缺省勾选）、说明、复选框「同时在对方项目里关联本项目」（缺省勾选）。服务端错误码逐个映射成文案。已有 8 条时按钮禁用并说明上限。
   - 页底只读一栏「关联了本项目的项目」，数据是 `linkedBy`，为空不显示。
5. 项目主页：新文件 `web/src/pages/projects/home/LinkedProjectsCard.tsx`（外形仿 `TodosCard.tsx`），插在 `ProjectHomePage.tsx:73` 的 `<TodosCard />` 之后；列出 `links`（项目名、挂载名、缺省挂载的徽标）与 `linkedBy`；两者都空时不渲染；标题右侧的入口跳到设置页的 `linked` 分组。
6. 文案键放在两份语言文件的 `projectLinks` 下，两份键集合一致：`title`（关联项目 / Linked projects）、`add`（添加关联 / Link a project）、`mountName`（挂载名 / Mount name）、`autoMount`（新线程缺省挂载 / Mount in new threads by default）、`note`（说明 / Note）、`notePlaceholder`、`reverse`（同时在对方项目里关联本项目 / Also link this project from the other one）、`linkedBy`（关联了本项目的项目 / Projects that link this one）、`unavailable`、`limit`、`deleteConfirm`、`errors.mountNameConflict`、`errors.invalid`、`errors.linkLimit`；`projectSettings.tabs.linked`（关联项目 / Linked projects）。
7. 测试：`internal/links` 单测覆盖缺省名与冲突后缀、环境变量名冲突、上限、`reverse` 的三种情形（对方没有 / 已有 / 对方已满）、`Resolve` 的省略与显式与不可用；`internal/api` 处理函数测试；Web 为 `LinkedTab` 写组件测试（添加带反向、改挂载名冲突时显示错误）。

#### S3 挂载主链路

1. `internal/orbs` 新文件 `linked.go`：
   - `func (s *Service) MountLinked(ctx context.Context, orbID string, mounts []LinkedMount) error`：逐条 `InsertOrbRepo`；挂载总数超过 8 返回错误；有新增行时作废策略缓存（1.6）、发布 `OrbEvent{Kind: "linked_repos"}`，并 `go s.SyncLinked(context.WithoutCancel(ctx), orbID)`。
   - `func (s *Service) CopyLinked(ctx context.Context, fromOrb, toOrb string) error`：`CopyOrbRepos`，不触发同步（新 orb 的 `runPhase` 会带上）。
   - `func (s *Service) SyncLinked(ctx context.Context, orbID string) error`：按 orb 串行（`sync.Map` 存每个 orb 的互斥）。orb 不是 `ready` 或没有活的 link → 直接返回 `nil`（留给下一次 `runPhase`）。没有 `linked-repos` feature → 把 `pending` 行置 `failed`、`error = "orb_too_old"`，发布事件，返回 `nil`。否则 `s.setup.Plan` → `s.setPolicy` → `ctl.Call("linked.apply", plan.Params, &res)`（超时 `s.cfg.SetupTimeout`）→ `applyLinkedResults`。
   - `func (s *Service) applyLinkedResults(ctx context.Context, orbID string, rs []apigen.LinkCtlLinkedRepoResult)`：逐项 `SetOrbRepoState`（`ok` → `ready` 且 `error` 置空，`lfsError` 非空时写进 `error` 但状态仍 `ready`；否则 `failed`）；有变化时发布 `OrbEvent{Kind: "linked_repos"}`。
2. `internal/orbs/setup.go` `plan()`：在主仓库与托管仓库那一段（`:431-457`）之后读 `ListOrbRepos(orb.ID)`，不可信 orb 跳过整段。对每行：
   - 项目已归档或既无 `repo_url` 又非托管 → 跳过（不下发、不放行）。
   - 生成 `LinkCtlLinkedRepo`：`url` 取 `repo_url`，托管项目取 `HostedCloneURL(d.PublicURL, id)`；`branch`、`shallow`、`previousUrls` 取该项目的设置；`repo` 按 S2 的展示规则。
   - 出站：https 仓库解析出 `(host, path)` 后加入参与 `gitInsteadOf` 的仓库列表与 `plan.Egress.GitRepos[host]`；托管项目用 `hostedGitEntry` 追加 `GitHosts` 条目与一条 `HostedGitRoute`。
   - `gitInsteadOf(projectRepo *gitRepo, hosts)`（`:862`）改为接受 `[]gitRepo`：每个仓库在其主机有令牌时出一条 `host/owner/repo`；列表为空时保持现有的整主机行为。令牌主机并集（`:500-511`）加上各已挂载项目的 `ProjectGitHosts`。
   - `RepoGates` 留到 S5。
3. `internal/orbs/link.go` `runPhase`：`s.setup.Plan` 之后，orb 没有 `linked-repos` feature 时清空 `plan.Params.LinkedRepos` 并把 `pending` 行置 `failed`（`orb_too_old`）；`setup.run` / `resume.run`（含推迟的那次，`:701`）应答后调 `applyLinkedResults(res.LinkedRepos)`；在转入 `ready` 之前若 `CountPendingOrbRepos > 0`（线程在阶段进行中才写入挂载行，例如认领了还在预热的池 orb），重新 `Plan`、`setPolicy`，同步调一次 `linked.apply` 并回写。Runner 与沙箱分支（`:579-586`）不动。
4. `internal/egress`：`HostedGit` 改切片与 `GitToken(host, repo)`（1.6），连同 `internal/egress/hosted_test.go`、`internal/orbs/setup_git_test.go:477-507`、`setup_untrusted_test.go:64` 等引用处。
5. `internal/threads`：
   - `Orbs` 接口（`orbs.go:144`）加 `MountLinked`、`CopyLinked`、`SyncLinked`，`internal/server/adapters.go` 的适配器与测试替身同步实现。
   - 新接口 `LinkResolver`（`Resolve`、`ResolveNames` 两个方法），`Service` 加 `SetLinks(LinkResolver)`，在 `server.go` 注入（做法同 `s.Work.SetRepos(s.Repos)`，`:713`）。
   - `CreateParams` 加 `LinkedProjects *[]string` 与 `LinkedNames *[]string`（两者至多一个非空）。`Create`（`threads.go:263-347`）：Runner 分支与已有 orb 分支里，任一字段指向非空列表 → `errf("invalid", "linked repositories need a new orb")`；默认分支里，`p.Untrusted` 时显式非空 → `errf("invalid", "untrusted threads cannot mount linked repositories")`、否则挂载集合为空，其余情况在 `p.ProjectID != ""` 时调 `Resolve` / `ResolveNames`。得到 orb（认领或新建）之后、`insertThread` 之前调 `s.orbs.MountLinked(ctx, orb.ID, mounts)`，出错按 `orb_create_failed` 处理并沿用该处已有的 orb 清理。
   - 订阅的 `OrbEvent` 处理里加 `Kind == "linked_repos"`：对该 orb 上的每个线程调 `s.Publish`。
   - `threadAPI`（`convert.go:189`）与 `list`（`threads.go:601`）挂 `linkedRepos`：线程的 `orb_id` 非空用它，否则用 `workspace_archive_id` 对应归档的 `orb_id`（`list` 里用 `ListArchiveOrbs` 与 `ListAllOrbRepos` 各查一次后在内存里分组）。`linkedProject` 过滤与现有的 `project` 过滤同处在 Go 里做。
   - `internal/api/threads.go` `CreateThread` 把请求体的 `linkedProjects` 传进 `CreateParams`，`ListThreads` 读 `linkedProject`。
6. `internal/orbdrt`：`linked.go`（1.4 的 `applyLinkedRepos`、`runLinkedApply`、三样产物）、`setup.go`（提取 `writeGitEgress`、调用点）、`runtime.go`（`features` 加 `"linked-repos"`，只加在 `:1012` 那一份；请求分派加 `linked.apply`）、`agent.go`（`--config`）、`fsapi.go:98` `handleFsRoots` 回 `linked`、`gitapi.go` `locateRepo`（`:221`）认 `mount`、`assets/oryn-orb.ts`（1.8 的提示词一节，不含 S5 的 `github_prepare` 参数）。同步 `internal/orbdrt/localapi_test.go:127` 的 feature 断言与 `testdata/view_tools.ts`。
7. Web：
   - `web/src/pages/HomePage.tsx`：状态 `linkedSel: string[] | null`（`null` = 没动过）。项目弹层（`:1448-1482`）里，所选项目有可用关联且执行环境是新 orb（`!boxPick && !runnerPick && !assistantTarget`）时，在项目列表下方加一段「关联仓库」，每条可用关联一个复选框（项目名加挂载名），没动过时按 `autoMount` 显示勾选；换项目时重置为 `null`。输入框下方的托盘（「来自待办」托盘之后）在有勾选时显示每个挂载名的标签。请求体（`:786` 之后）在 `linkedSel !== null` 且是新 orb 时带 `linkedProjects`。
   - `web/src/components/thread/InfoPanel.tsx`：新组件 `LinkedReposSection({ threadId })`，放在 `<SshSection />` 之后，用 `InfoRow` 与 `useExpandedKey("linkedRepos:expanded")`（参照 `SshSection.tsx:70-100`）。行标题「关联仓库」，值是个数；展开后每个仓库一行：挂载名、项目名、状态（克隆中 / 就绪 / 失败与原因）。线程没有挂载时不渲染（S7 加上挂载按钮后条件放宽）。
   - 文案键 `linkedRepos.*`：`title`（关联仓库 / Linked repositories）、`state.pending`（克隆中 / Cloning）、`state.ready`（就绪 / Ready）、`state.failed`（失败 / Failed）、`orbTooOld`（这台 orb 的镜像太旧，不支持关联仓库 / This orb's image is too old for linked repositories）、`pick`（关联仓库 / Linked repositories）。
8. 测试：
   - `internal/orbs`：用现有 setup 测试环境（`newM11Env`，见 `m11a_fixes_test.go`）断言：下发的 `LinkedRepos`、`GitRepos`、两条托管路由、`GitHosts`；`deferResume` 的 `setup.run` 之后行仍是 `pending`、随后的 `resume.run` 应答后变 `ready`；`CountPendingOrbRepos > 0` 时在 `ready` 之前多一次 `linked.apply`；没有 feature 时行变 `failed` 且参数里没有 `linkedRepos`；不可信 orb 不下发。
   - `internal/orbdrt`：本地裸仓库。克隆成功后目录、json、覆盖层、`setupEnvSnapshot()` 里的 `ORYN_LINKED_*` 都正确；已有检出不重新克隆（在检出里留一个未跟踪文件，再跑一次仍在）；一个地址错误的仓库 `ok: false` 而另一个照常成功；`deferResume` 的 `setup.run` 不建目录；`linked.apply` 不执行 resume 脚本。
   - `internal/egress`：两条托管路由各自命中、第三个仓库 `denyHostedOther`；按仓库取到关联项目的令牌。
   - `internal/threads`：`Create` 的各拒绝情形；省略时取缺省挂载；`linkedRepos` 在 orb 回收后仍能从归档的来源 orb 读出。

#### S4 生命周期

1. 分叉 `internal/threads/durable.go:391` `runForkCopy`：`s.orbs.Create` 成功后、`SetThreadOrbAndForkOp`（`:453`）之前调 `s.orbs.CopyLinked(ctx, op.SrcOrb, o.ID)`；复用已建 orb 的分支同样调用（幂等）。
2. 同 provider 热换 `internal/threads/swap.go:913` `swapCreateOrb`、跨 provider 热换与恢复 `internal/threads/workspace.go:469` `workspaceTarget` 的调用方：新 orb 建好后调 `CopyLinked`，来源分别是 `op.FromOrbID` 与归档行的 `OrbID`。
3. 1.7 的归档、验收、导入改动；`internal/providerrt/offlinefs.go` 的 `roots` 与 `internal/api/orbfs_offline.go:35-42` 的离线根加上 `workspace/linked` 下的各目录。
4. 面向 agent 与助手的保存范围说明同步：`internal/coord/userdocs/guide/environments/lifecycle.md:96-101`、`internal/coord/apipolicy.go:271` 的描述、orb 环境提示词里「保存的是……」一句，都加上 `~/workspace/linked/` 下已挂载的仓库。
5. 测试：`internal/orbdrt/wsarchive_test.go` 加往返用例（关联仓库里有未提交改动、未推送提交、未跟踪文件、被忽略的文件；导出再导入到空目录，`Diff` 为空，被忽略的文件不在）；plain 模式下 `linked/` 不被当成普通文件重复收进 `repo/` 段；`internal/wsinspect` 报出 `linked.<名>.head` 与缺失挂载；`internal/threads` 的分叉、热换、恢复用例断言新 orb 的 `orb_repos` 与来源一致。

#### S5 交付链路

1. 门禁按目标仓库：1.6 的门禁部分；`internal/orbs/setup.go:528` 在 `gateConfig(projectGates)` 旁给每个已挂载的 GitHub 项目填 `RepoGates[小写 owner/repo] = gateConfig(ParseGitHubGates(该项目的 github_gates))`；`internal/orbs/gates.go` 的作废范围。
2. `github_prepare` 按仓库：`internal/orbsock/orbsock.go:366` `GithubPrepareParams` 加 `Mount string`；`internal/orbdrt/github.go` `githubPrepare` 在 `Mount` 非空时校验它在 `linked-repos.json` 里且 `ok`（否则回 `invalid_params`），运行目录换成关联仓库，`prepareGates(ctx, threadID, mount)` 把 `{"mount": mount}` 作为 `github_gates` 的参数；`internal/github/gatestool.go` `toolGates` 读 `mount`，`orbGates(ctx, orbID, mount string)` 在 `mount` 非空时按 `GetOrbRepoByMount` 取该项目的 `github_gates`（查不到返回错误）。上报的 `LinkCtlGithubPrepareReportParams` 不改（记录按 sha 存，核对时按仓库取门禁哈希）。`oryn-orb.ts` 的 `repo` 参数（1.8）。
3. 推送记录：`internal/orbs/egress.go:471` `GitPushed` 的 `ProjectID` 改为按 `(p.Host, p.Repo)` 定：与主项目仓库相同 → 主项目；与某个已挂载项目的仓库相同 → 该项目；否则保持主项目（`internal/repos/links.go:28` 现有的不匹配丢弃继续生效）。
4. 已交付：`internal/github/pulls.go` 新增 `func (s *Service) shipIfComplete(ctx context.Context, threadID string, at int64) error`：`ListThreadPulls` 里有 `state == "open"` 的 → 返回；否则若有 `state == "merged"` 的，或新增查询 `ThreadPushedBase`（`repo_pushes` 里该线程、线程主项目、`ref = 'refs/heads/' || 主项目 base_branch` 的行存在，且主项目是托管项目）为真 → `s.th.MarkShipped(ctx, threadID, at)`。`onMerged`（`:90`）把直接的 `MarkShipped` 换成它，合并通知与 `finishThreadTask` 照旧；`onPullRequest` 的关闭未合并分支对每个活关联的线程也调一次（`at` 取当前时间）。`internal/repos/hostedpush.go` `afterHostedPush` 末尾的 `MarkShipped`：`Shipper` 接口改为 `ShipIfComplete(ctx, threadID string, at int64) error`，由 `internal/github` 的服务实现并在 `server.go` 注入；只在被推的项目等于线程的主项目时调用。
5. 「还没推送」按仓库：`internal/workstate/workstate.go` 的 `Sample` 加 `ProjectID`，`Record`、`check`、`Clear` 按 `(threadID, projectID)`，线程删除与项目变更处用 `DeleteThreadWorkStates`；`internal/stats/commits.go:140` `SampleCommits` 把「取 `/git/status` 与 `/git/commits` 再 `recordWork`」提成对一个仓库采样的内部函数，主仓库照旧（并继续写 `thread_commits`），之后对线程 orb 上每个 `ready` 的挂载带 `mount=<名>` 再采一次、基线用该项目的 `base_branch`、只调 `recordWork`；`internal/threads/convert.go` 把非主项目的行填进对应 `LinkedRepo.workState`。
6. 测试：
   - `internal/egress/gate_test.go` 的表里加：主项目开推送门禁、关联项目不开 → 推关联仓库不需要记录；反过来 → 推关联仓库需要按关联项目门禁哈希登记的记录，推主仓库不需要；GraphQL `createPullRequest` 的 `repositoryId` 指向关联仓库 → 经 `RepoName` 用关联项目门禁；`RepoName` 出错 → 用主项目门禁；没挂载的第三个仓库 → 主项目门禁；`RepoGates` 为空时 `RepoName` 不被调用。
   - `internal/github`：已交付的序列——两个 PR 先后合并（第二个合并时才交付）；一个合并、另一个随后关闭未合并（关闭时交付）；只有一个 PR；托管主项目推基线时还有打开的 PR（不交付，PR 合并后交付）；推关联的托管项目的基线（不交付）。
   - `internal/orbs`：`GitPushed` 把关联仓库的推送记到关联项目。
   - `internal/stats`、`internal/workstate`：一个线程两个仓库各一行，互不覆盖；主仓库已推送、关联仓库未推送时两行的状态分别正确。

#### S6 工作台面板

1. 改动面板：`web/src/components/changes/git.ts` 的 `GitRepo` 加 `mount?: string`，带 `mount` 时请求用 `mount=` 而不带 `root`；`ChangesPanel.tsx` 在统计行（`:570-580`）加仓库选择（「主仓库」加线程每个 `ready` 的关联仓库，按挂载名），选择按线程记住（与现有的 `root` 记忆同一处存储，另加一个键）；线程没有 `ready` 的关联仓库时不显示选择。`ShipButton.tsx` 接收所选的 `LinkedRepo`：PR 用 `p.repo === linkedRepo.repo` 过滤，项目换成关联项目（决定走 GitHub 还是托管的提示词），基线用 `linkedRepo.baseBranch`。`web/src/lib/ship-prompt.ts` 的 `buildShipPrompt` 与 `buildHostedShipPrompt` 加可选参数 `dir`，非空时在提示词最前面加一句 ``Work in `<dir>` (the linked repository), not the main repository.``，`dir` 传 `~/workspace/linked/<挂载名>`。
2. 文件面板：`web/src/lib/file-source.ts:379-390` `orbFileSource.roots()` 在现有两项之后追加 `FsRoots.linked` 的每一项，显示名是挂载名。
3. PR 徽标：`ThreadHeader.tsx:808` 的 `key` 改为 `` `${p.repo}#${p.number}` ``；`CompactThreadHeader.tsx:262` 的 `key` 改为 `` `pr-${p.repo}-${p.number}` ``；PR 的仓库不是线程主项目的仓库时，徽标文字与 `thread.pr.label`（两份语言文件 `:1032`）带上仓库名，形如 `oryn-core#12`。
4. 「还没推送」：`web/src/lib/work-state.ts` 的 `workAlertOf`、`workStateSummary`、`workStateDetails` 改为同时看 `thread.workState` 与每个 `linkedRepos[].workState`：任一仓库未推送即提示；摘要里的数字是各仓库之和；详情按仓库分行，关联仓库的行以挂载名开头。
5. `#` 菜单：`web/src/components/composer/RefMenu.tsx:93` `useRefMenu` 加参数 `linkedProjectIds?: string[]`，用 `useQueries` 对主项目与每个关联项目各取一次现有的 GitHub 引用接口，合并时主仓库在前；候选按钮的 `key` 带仓库。调用点：`Composer.tsx:273` 传线程 `linkedRepos` 里 `ready` 的项目 id，`HomePage.tsx:397` 传首屏当前会挂载的项目 id。
6. 项目线程页：`web/src/pages/projects/project-threads.ts` `mergeProjectThreads`（`:19-27`）除 `t.projectId === projectId` 外，也收 `t.linkedRepos?.some(r => r.projectId === projectId)` 的线程；`useProjectThreads`（`:30`）对归档线程再发一次带 `linkedProject` 的查询并合并去重。`ProjectThreadRow.tsx:64-66` 在归档徽标之后对 `thread.projectId !== projectId` 的行显示徽标「跨项目」（键 `projectHome.crossProject`，英文 `Cross-project`），悬停文字是线程主项目的名字；`ProjectThreadsPage.tsx` 给行传 `projectId`。
7. 测试（`bun run test`）：`work-state` 的合并；`ship-prompt` 带与不带 `dir`；`project-threads` 的过滤与去重；`ThreadHeader` 两个不同仓库同号 PR 都渲染。

#### S7 agent 与派线程通道

1. `oryn repo ls|add`：`cmd/oryn/repo.go`（仿 `cmd/oryn/todo.go`，注册到根命令；`ls` 打印两张表，`--json` 输出原结果；`add <名字>` 打印路径与状态，`failed` 时退出码 1 并打印原因，`pending` 时提示稍后用 `oryn repo ls` 查看）、`internal/orbsock/orbsock.go`（`MethodRepoList`、`MethodRepoAdd` 与参数结果类型，加在 `MethodTodoRemove` 之后）、`internal/orbdrt/threadsock.go` `sockToCtl`、`internal/coord/orbmethods.go:39` `registerOrbMethods`、新文件 `internal/coord/repos.go`（`onRepoList`、`onRepoAdd`，调用方检查照抄 `internal/coord/todos.go` 的 `todoCaller`，另加不可信与全自动的拒绝）、`limit.go`、白名单测试。`onRepoAdd`：`ResolveNames` → `MountLinked` → 同步等 `SyncLinked`（5 分钟超时）→ 读回该行。
2. 主人中途挂载：`internal/api/threadlinked.go` 实现 `mountThreadLinkedRepo`（校验见 1.3；成功后 `MountLinked`，它自己会在后台同步）。`LinkedReposSection` 在线程主项目有尚未挂载的可用关联、且线程在自己的 orb 上（非 Runner、box）时渲染，行右侧 `action` 放「挂载」按钮，点开列出可挂的关联，选中即请求；文案键 `linkedRepos.mount`（挂载 / Mount）、`linkedRepos.mountHint`。
3. 派线程：`cmd/oryn/thread.go` 的 `threadNewOptions` 加 `Link []string` 与 `NoLink bool`，flag `--link <名字>`（可重复）与 `--no-link`（互斥，同时给报错）；`orbThreadNew` 写进 `LinkCtlThreadCreateParams.linked`（`--no-link` 发空数组）；`orbThreadNewRejected` 的注释改掉。`internal/coord/orbmethods.go:263` `onThreadCreate` 把 `linked` 传成 `CreateParams.LinkedNames`。助手与协调者：`internal/coord/tools.go:448` `createThreadArgs` 加 `Linked *[]string`，`internal/coord/profile.go:402` `createProps` 的公共部分（`files` 旁）加 `linked`（字符串数组，说明「目标项目里要挂载的关联仓库的挂载名；省略用项目的缺省挂载，空数组不挂」），`toolCreateThread`（`tools.go:461`）映射到 `LinkedNames`。
4. `oryn thread pull` 取关联仓库：1.5 的解析规则；`schema/openapi.yaml` 的 `LinkCtlThreadPullParams.mount` 与 `OrbSyncPrepareRequest.mount`；`internal/orbdrt/syncapi.go:195`。
5. 可见关系：`internal/coord/orbmethods.go:124` `pullRelation` 在 `ThreadRelationProject` 分支之后加：目标线程的项目在调用方 orb 的 `orb_repos` 里 → `ThreadRelationLinked`；`:141` 对全自动线程的限制把它与 `project`、`space` 并列。`internal/refs/refs.go:455` 的项目类列举加上调用方 orb 已挂载的项目。
6. 测试：`internal/coord` 里 `repo.add` 的各拒绝情形、限速、审计行；`thread.create` 带 `linked` 的三种取值；`thread.pull` 的解析（主仓库对主仓库、关联仓库对来源主仓库、关联仓库对来源的关联仓库、来源没有该项目）；可见关系单向（A 挂了 B：A 的线程能列出 B 的线程，B 的线程列不出 A 的）；全自动线程得不到 `linked` 关系。

#### S8 升钉后的收尾（前置：Oryn 的 `core/source.json` 已指向含 S1 改动的 Core 版本）

1. 按 1.8 的说明替换与追加两句提示词，同步 `testdata/view_tools.ts`。
2. 在真实 orb 上做「Verification」里标注「升钉后」的三项。

## Critical files & anchors

- `internal/orbs/link.go:565` `runPhase`：`setup.run` → 快照 → `resume.run` 的时序与 `deferResume`（`:645-713`）。挂载必须晚于快照（快照里只有种子），挂载状态的回写与 `ready` 之前的补同步都在这里。
- `internal/orbdrt/setup.go:127` `runSetupLocked`：git 出站配置段（`:229-275`）要提取复用；关联仓库步骤插在 `:378` 之前；`deferResume` 的提前返回在 `:358-363`。
- `internal/orbs/setup.go:394` `plan()`：下发参数与出站策略的唯一汇合点（`:431-457` 仓库、`:500-545` 令牌主机与 `GitRepos`、`:528` 门禁、`:862` `gitInsteadOf`）。
- `internal/egress/gate.go`：`pushGate` / `prGate`（`:133-134`）、`prCreate`（`:224-258`）、`push`（`:263`）、`branchUpdate`（`:293`）、`opRepo`、`defaultBranch` 缓存（`:427-445`）。门禁按仓库选的全部改动点。
- `internal/threads/threads.go:189` `Create`：选 orb 的 switch（`:263-347`）决定哪些线程能挂载；`list`（`:601`）与 `convert.go:189` 决定 `linkedRepos` 怎么读。

## Verification

每步的检查（在仓库根目录）：

- Go：`make check-gen && go vet ./... && go test ./internal/<本步改到的包>/...`；S3、S5 结束时各跑一次 `go test ./internal/...`。
- Web：`cd web && bun run check && bun run test && bun run build`。
- Core（S1，在 `~/workspace/oryn-core`）：S1 第 5 条的命令。

浏览器（mock 数据，`cd web && bun run dev:mock`）：

- S2：在两个 mock 项目之间添加一条勾了反向的关联 → 两个项目的设置页与主页卡片都出现；在一侧删除 → 另一侧还在；第二条关联用了换算后同名的挂载名 → 显示挂载名冲突。
- S3：首屏选有关联的项目 → 弹层出现「关联仓库」且缺省挂载的已勾选；取消勾选后发出的请求体里 `linkedProjects` 为 `[]`；没动过时请求体里没有该字段。
- S6：mock 线程在主仓库与关联仓库各有一个 `#7` → 头部两个徽标都在，关联仓库的显示 `oryn-core#7`；改动面板能切到关联仓库且请求带 `mount=`；文件面板多一个以挂载名命名的根；`#` 菜单里两边的候选都有。

真实 orb（部署本分支的控制面与 orb 镜像；Oryn 项目关联 oryn-core 并缺省挂载）：

1. 新建线程。期望：`~/workspace/linked/oryn-core` 是完整检出；`cat ~/.oryn/linked-repos.json` 有一项 `ok: true`；RPC `get_directories` 含该目录；首轮系统提示里有「# 关联仓库」一节与 oryn-core 的 `AGENTS.md`；`echo $ORYN_LINKED_ORYN_CORE` 输出该路径；该项目此后生成的快照里只有缺省挂载的种子（从快照起一台新 orb、不挂载时，种子目录在关联仓库步骤里删除）。
2. 让 agent 在两边各改一处、各自提交、各自开 PR。期望：线程头部两个 PR 徽标；oryn-core 项目的提交页能链回本线程；oryn-core 的 PR 合并后线程未标已交付，Oryn 的 PR 合并后才标。
3. Oryn 项目开推送门禁、oryn-core 不开：往 oryn-core 推不需要 `github_prepare`；反过来配置时，不带 `repo` 的 `github_prepare` 之后推 oryn-core 被拒，带 `repo: "oryn-core"` 之后放行。
4. 在关联仓库里留一个未推送提交与一个未提交改动，手动触发闲置回收再恢复。期望：两者都在；删盘前验收通过。
5. 另起一条不挂载的线程，运行中执行 `oryn repo add oryn-core`。期望：命令返回 `ready`；不重启 agent，下一轮的系统提示出现该仓库，`get_directories` 含该目录。
6. oryn-core 项目的线程页里出现第 1 步的线程并带「跨项目」徽标；在该线程的关联仓库目录里 `oryn thread list` 能看到 oryn-core 项目的线程，`oryn thread pull <其中一条>` 取到的是那条线程主仓库的提交。
7. 升钉后：`read git://log?repo=~/workspace/linked/oryn-core` 返回 oryn-core 的提交；输入框 `@` 搜一个只在 oryn-core 里有的文件名能得到 `oryn-core/…` 候选；在两个仓库各造一个冲突后 `write conflict://*` 内容 `@ours` 被拒并列出两边的编号。

## Assumptions & contingencies

- **计划文档的落点**：仓库惯例是每个里程碑一份 `docs/plan-mNN.md`（`plan-m52.md` 已被系统分享占用）。执行的第一步把本文件原样存为 `docs/plan-m53.md` 并提交，之后在文末追加「执行记录」。
- **交付方式**：Oryn 侧在分支 `feat/linked-projects` 上逐步提交，不自行推送、不开 PR，等主人指示。Core 侧按 S1 第 6 条开 PR 但不合并。
- **`.oryn/setup` 里没有 `ORYN_LINKED_*`**：种子在 setup 脚本之前已在 `~/workspace/linked/` 下，但它们还不是挂载（线程可能不挂），环境变量仍只给挂载。
- **覆盖层与主人自己的 `workspace.additionalDirectories`**：Core 对 `--config` 覆盖层的数组用 `arrays: "layer"` 合并（`config/settings.ts`），是否会顶掉主人在 omp 配置里自己写的条目没有实测（unverified — confirm first，S3 在真实 orb 上验证）。如果会顶掉：orbd 写覆盖层时读 `~/.omp/agent/config.yml` 里的同名条目并在前面。
- **中途挂载靠 Core 轮询配置文件生效**：已读代码确认（钉住的 Core `main.ts` 在 RPC 模式调用 `settingsInstance.startWatching()`，`session/agent-session.ts` 监听 `workspace.additionalDirectories`），没有在 orb 里实测。如果真实 orb 验证第 5 项不成立：`SyncLinked` 成功后由控制面对该 orb 上每个已打开会话的线程发 RPC `add_directory {path}`（流式中返回 `busy` 时等这一轮结束重发一次）。
- **Core 发版不在本计划内**：S1 的 PR 由主人合并并随 19.5.1 的 tag 发布，Oryn 升钉也由主人安排；S8 等它完成。S2 至 S7 与 S1、S8 无依赖，可以先全部落地。
- **`resolveToCwd` 之类的 Core 内部工具函数**：S1 第 1 条写的是行为；若 `src/tools/path-utils.ts` 已有等价的解析函数就直接用，没有再自己写那三条规则。
- **scout 锚点**：标「scout」的行号与函数体由子任务读出，计划作者没有逐行复读。若某处符号与描述不符，以「该步要达成的行为」为准重新定位，不要照行号硬改。

## 执行记录

### S0（2026-12-12）

- 提交 `1e0148bb`：迁移 0122、`project_links.sql`、`thread_work_states` 按 (thread, project)、OpenAPI 全部契约。
- 偏离计划：`mountThreadLinkedRepo` 归入线程写操作组（`guardThread`），而不是项目写操作组：`apipolicy_test` 要求线程路径的写操作必须带 `guardThread`。
- 后续补正（`6161971f`）：`CreateThreadRequest.linkedProjects` 与 `LinkCtlThreadCreateParams.linked` 加 `x-go-type-skip-optional-pointer: false`，否则 Go 编码时 `[]`（不挂）被 omitempty 吃成省略（缺省挂载）。

### S1（2026-12-12）

- `Lynricsy/oryn-core` PR #1（`feat/linked-repos` → `oryn`），未合并、未打 tag。计划的 7 个测试文件共 101 个用例通过，`fmt:tools`、`lint:tools` 干净。
- `bun run check:ts` 未通过，原因在 `origin/oryn` 基线上（`browser-relay` 13 个类型错误、`coding-agent/test/rpc-pr.test.ts` 缺 vitest），改动的文件没有类型错误。
- 偏离计划：多一个纯格式提交（基线超宽行让 `check:tools` 失败）；`files.ts` 的 `buildFileItem` 加可选参数 `shownPath`；查询第一段同时匹配 cwd 下的真实目录和某个额外根时用 cwd 下的目录。

### S2（2026-12-12）

- 提交 `14b81001`（后端）、`8ae7df7f`（Web）。
- 挂载名规则放在 `internal/links/mountname`（orbd 引用它不会把 store 带进去），不是 `internal/links` 里的单独文件。
- 缺省挂载名按计划逐字实现：环境变量名冲突也加后缀（`oryn_core` 与 `oryn-core` 冲突）；项目名里的非 ASCII 字符各换成一个 `-`，结尾的 `-` 保留（「我的 Hosted 项目」→ `hosted---`）。
- 设置页没有「待办相关分组」，`linked` 排在 `github` 之后。

### S3（2026-12-12）

- 提交 `9df945f2`（Web）、`3cdd6ff8`（threads）、`bc06e8d7`（orbd）、`68e761fe`（orbs / egress）、`b864781a`（orb 代理带 `mount` 时注入关联项目基线，计划 1.3 的这一条没有落在任何切片里，补上；展示值合并为 `orbs.RepoLabel`）。
- 偏离计划：
  - `MountLinked` 多一个哨兵 `ErrMountNameTaken`（orb 上另一项目占用同名挂载）；接口映射成 409 `mount_name_conflict`。
  - 生成参数之前写入、仍 `pending` 却不在本次下发清单里的挂载（关联项目已归档或没有仓库）置 `failed`，原因 `project_unavailable`。
  - orbd 的 `/sync/prepare` 认 `mount` 在 S3 一并做了（改 `requireRepo` 签名时顺带）。
  - 提示词「# 关联仓库」一节在 S3 就写全（含 `github_prepare repo:` 与 `oryn repo ls/add` 两条）。
  - 覆盖层也加在 `swap.probe` 的启动参数上（与工作线程共用 `orbAgentArgs`）。
- 验收：`make check-gen`、`go vet ./...`、`go test ./internal/...`、Web `check && test && build`。已知与本里程碑无关的失败：`internal/orbdrt` `TestRunnerWhoamiRejected`（orb 内 7811 端口被真 orbd 占用）；`internal/providerrt` `TestDockerSpawnPidsLimitAndCA`、`TestProcessDriver`（在 `277dfac6` 上同样失败）。

### S4（2026-12-12）

- 提交 `c97fce24`、`a9d26374`。
- `a9d26374` 修了一个真实缺陷：控制面 `checkManifest` 只清了顶层的逐项清单，带关联仓库的 orb 导出会因「manifest.json 与 trailer 不一致」失败；`Check` 对 `linked.<名>.tree` 也报首个差异路径。
- 偏离计划：
  - 只在恢复端出现的挂载不算不一致（来源当时克隆失败的挂载在新 orb 上可能成功，不丢数据）；来源有、恢复端缺的照报 `linked.<名>`。
  - 导入把导入的挂载写进 `linked-repos.json` 记为成功（验收沙箱上没有这个文件）。
  - 工作区根只跳过 `linked-repos.json` 记录的各挂载目录，不跳过整个 `linked/`。
  - `internal/api/orbfs_offline.go` 不用改：离线根由 provider 的索引算出，API 原样转发。
  - 热换回滚同样走 `CopyLinked`。

### S5（2026-12-12）

- 提交 `c2b82c4a`（门禁与推送归属）、`e0c3e428`（已交付与按仓库的推送状态）。
- 偏离计划：`workstate.Sample` 不加 `ProjectID`（S0 起 `Record` / `Clear` 已带 `projectID` 参数）；没有地方需要 `DeleteThreadWorkStates`（删线程靠外键级联，没有改线程项目的功能）；`ShipIfComplete` 导出（实现 `repos.Shipper`）；关联项目已归档时 `github_gates` 按挂载名改取主项目门禁。
- 已知限制：托管基线的推送记录依赖 `repo_pushes`，过了保留期才合并 PR 的线程用不上「推过基线」这一条。

### S6（2026-12-12）

- 提交 `f13047ac`。
- 偏离计划：仓库选择放在改动面板第一行（统计行只在当前仓库有效时渲染，坏掉的关联仓库会切不回来）；选关联仓库时隐藏「同步 ▾」（`oryn sync` 只镜像主仓库）；切仓库时范围回到「全部改动」。
- 未做：项目页线程行的 PR 摘要仍只显示 `#N`，不在 S6 的范围里。

### S7（2026-12-12）

- 提交 `b03de2b0`（CLI 与控制面）、`fad31e9e`（Web）。
- 偏离计划：
  - `thread pull` 起初在不带 `mount`、来源没有调用方项目的检出时回落取来源主仓库；审查后按契约 1.5 改回 `invalid_params`（会把别的项目的提交取进主仓库），补了拒绝测试。调用方线程没有项目时仍取来源主仓库（没有可比的项目）。
  - `linked` 关系排在同 Space 之后判断（只有前面都不成立时才多查一次库）。
  - 在 orb 外 `oryn thread new --link` 也支持：经 `GET projects/{id}/links` 换算挂载名，需要 `--project`。

### S8（2026-12-12）

- 主人同意先合并发版：oryn-core PR #1 合并（`c78fef59`），`ORYN.md` 条目标注版本后打 tag `oryn-v19.5.1-3`（`95537d1c`），release 工作流四个产物全部成功。
- 分支先合入 `origin/main`（其中已有 Core 19.5.1-2 的升钉，PR #42；没有冲突），再把 `core/source.json` 钉到 `oryn-v19.5.1-3`；`omp-rpc-types.d.ts` 与 -2 相同（这次没有新 RPC），`web/src/omp/rpc-types.d.ts` 不变。
- 提示词按 1.8：`git://` 一句换成「读关联仓库用 `git://…?repo=<path>`」，加「`write conflict://*` 用同一份内容时不能跨仓库，逐编号写」；`testdata/view_tools.ts` 同步断言。
- 验收：合入 main 后 `make check-gen`、`go vet ./...`、`go test ./internal/... ./cmd/... ./core/...`、Web `check && test && build`。下载了真实 omp 后 `internal/coordhost` 的 `TestRealOmpTurnInSandbox*` 三个用例跑起来并失败（`~/.omp/run/session-owners` 不存在）；用 -2 的二进制在 `origin/main` 上同样失败，与本里程碑无关。其余失败同 S3 记录的环境性失败。

### 待办

- 「Verification」里的真实 orb 七项（含升钉后的三项）没有做：需要部署本分支的控制面与 orb 镜像。计划「Assumptions」里两条未实测的假设（覆盖层是否顶掉主人自己的 `additionalDirectories`、中途挂载是否靠 Core 轮询配置生效）也在那一步确认。
