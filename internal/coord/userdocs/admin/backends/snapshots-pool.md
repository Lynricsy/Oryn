# 快照与预热池

控制面里项目快照与预热池的全局设置、快照的生成与失效条件、磁盘占用的约束与清理。

在线版（带截图）：https://docs.oryn.best/admin/backends/snapshots-pool/

项目快照把项目执行环境（orb）跑完 setup 后的磁盘存起来，之后同一项目的新环境从快照启动；缺省由控制面另开的构建环境在后台跟着基线制作快照（后台预构建）。预热池为项目提前开好已完成 setup、尚未绑定线程的环境，新线程直接认领。两者都由控制面 `orynd.yaml` 的 `snapshots` 与 `pool` 两段控制，缺省即开启。项目成员看到的效果与项目设置里的开关见[环境配置：setup、resume、快照与预热](skill://oryn-docs/guide/projects/environment.md)。

## 调整全局设置

不写这两段时取下面的默认值：

```yaml
# orynd.yaml（以下为默认值）
snapshots: { enabled: true, max_age: "72h", max_depth: 16, min_setup: "10s", max_total_gb: 40, max_snapshot_gb: 10,
             prebuild: { enabled: true, debounce: "60s", min_interval: "15m", max_concurrent: 1, max_total: 4,
                         renew_before: "12h", poll_interval: "10m", failure_backoff: "1h" } }
pool:      { max_total: 2, max_age: "12h", active_window: "72h" }
```

| 键 | 作用 |
|---|---|
| `snapshots.enabled` | 全局开关 |
| `snapshots.max_age` | 同一条快照血统最多复用的时长 |
| `snapshots.max_depth` | 同一条血统最多刷新的次数 |
| `snapshots.min_setup` | setup 用时少于它时不拍快照 |
| `snapshots.max_total_gb` | 每个 Provider 上快照缓存的总量上限 |
| `snapshots.max_snapshot_gb` | 单个快照的大小上限 |
| `snapshots.prebuild.enabled` | 后台预构建开关；关闭后回到由线程环境发布快照 |
| `snapshots.prebuild.debounce` | 基线新提交被看到后等多久再开建，合并连续推送 |
| `snapshots.prebuild.min_interval` | 同一项目、Provider、类型两次开建的最小间隔 |
| `snapshots.prebuild.max_concurrent` | 每个 Provider 上同时进行的预构建数 |
| `snapshots.prebuild.max_total` | 全局同时进行的预构建数 |
| `snapshots.prebuild.renew_before` | 血统到 `max_age` 之前多久提前从基础镜像续期 |
| `snapshots.prebuild.poll_interval` | 兜底同步项目镜像的周期 |
| `snapshots.prebuild.failure_backoff` | 同一目标提交构建失败后的退避时长 |
| `pool.max_total` | 全局预热环境的台数上限，设成 0 即关闭预热池 |
| `pool.max_age` | 预热环境的换新周期 |
| `pool.active_window` | 判定项目是否活跃的时间窗口 |

`snapshots.max_total_gb` 与 `snapshots.max_snapshot_gb` 也可以在「设置 → 回收与存储」里覆盖，覆盖优先于 `orynd.yaml`，存在 `oryn.db` 里，改完不用重启；点「恢复」删除覆盖后回落到文件里的值。每个键的类型、取值范围见 [`orynd.yaml` 配置参考](skill://oryn-docs/reference/config/orynd-yaml.md#snapshots)。

## 判断快照何时生成

缺省开启后台预构建（`snapshots.prebuild.enabled`）：快照由控制面另开的构建环境制作，用户线程的环境不再拍快照。构建环境不绑定线程、不能被认领，也不计入 `pool.max_total`；还没被认领的预热环境仍可以发布快照。

什么时候开建：

- 项目还没有快照。
- 控制面读到的基线前进了：Oryn 托管的仓库直接读，外部仓库读控制面的镜像。GitHub webhook、环境推送和镜像同步完成会立即触发对账；另有 30 秒一次的周期对账，并每 `poll_interval` 兜底同步一次镜像。
- 血统离 `max_age` 不到 `renew_before`，或刷新次数到了 `max_depth`。

从哪里建：

- 兼容的前进（快进，且 `.oryn/setup`、`.agents/setup`、`.oryn/services.yaml`、`.amp/services.yaml` 都没变）在旧快照上增量构建。
- setup 输入变化、不是快进、远端回滚或项目配置哈希变化时，旧快照立即退役（`setup_changed` / `config_changed`），后台从基础镜像重建；这期间新线程从基础镜像起。
- 续期从基础镜像重建，新快照发布之前旧快照照常命中（先建后拆）。
- 镜像读数早于快照就绪时间时，不据此判断基线，只触发一次镜像同步。

限速：

- 基线新提交被看到后等 `debounce` 再开建，连续推送只建最新的提交；同一项目、Provider、类型两次开建至少相隔 `min_interval`。
- 每个 Provider 同时至多 `max_concurrent` 个、全局至多 `max_total` 个预构建。
- 只建活跃项目（`pool.active_window` 内有新线程），只建项目默认的 Provider 与类型。
- 同一目标提交构建失败后退避 `failure_backoff`。
- 从基础镜像构建时 setup 短于 `min_setup` 就不发布；之后配置与 setup 输入不变，就不再空建。
- 这些状态存在 `oryn.db` 的 `project_prebuilds` 表里，重启不清零。

构建结束后，项目的预热台数没满时，构建环境转为空闲的预热环境，所以预热环境总在最新基线上；否则回收。

快照的时机与内容：

- 时机：setup 脚本跑完之后，resume 与受管服务启动之前。
- 内容：只有 setup 的产物，没有会话、附件、浏览器 Profile、Agent 的改动，也没有服务运行时写下的东西。
- Docker 驱动用 `docker commit --pause=false`，拍快照时不冻结容器（环境里正在进行的模型请求不受影响；拍快照那一刻正在写的文件在快照里可能不完整）；sysbox 类型要先停机再拍，见[带 Docker 的环境（Sysbox）](skill://oryn-docs/admin/backends/sysbox.md)。
- 认领来的预热环境已经跑过服务，不发布快照。

之后同一项目、同一 Provider、同一类型的新环境从快照启动。`orbd` 会 `git fetch` 基线：HEAD 没变就跳过 setup、只跑 resume；HEAD 变了就在快照的环境上把 setup 增量重跑一遍，但不发布快照。所以项目的 setup 脚本要能重复执行。

把 `snapshots.prebuild.enabled` 设成 `false` 时回到旧做法：第一个完成 setup（用时不少于 `min_setup`、Agent 尚未运行）的线程环境发布快照，从快照启动、HEAD 变了的环境增量 setup 后发布新快照。

## 判断快照何时失效

出现下列任一情况，旧快照退役，下一个环境从基础镜像全新 setup；开启预构建时，后台同时从基础镜像重建：

- 项目的仓库、分支、setup 脚本、env 模式密钥与降级模型 key 变化（只看名字与修改时间）。
- Provider 的基础镜像变化。重建环境镜像（`make image`）会让该 Provider 上的全部快照失效。
- 新的基线改动了仓库里的 `.oryn/setup`、`.agents/setup`、`.oryn/services.yaml` 或 `.amp/services.yaml`；内容、可执行位、符号链接目标任一变化都算。
- 旧 HEAD 不是新基线的祖先（force push 等情况）。浅克隆的项目会多 fetch 一次历史来判断祖先关系，仍判断不了的按不是快进处理。
- 同一条血统复用满 `max_age`，或刷新满 `max_depth` 次。开启预构建时，后台会在这之前提前续期。

环境是否真的从快照启动，以 Provider 的上报为准；环境里的程序无法让控制面误判、借此续期。

## 控制快照的磁盘占用

快照是 Provider 宿主上名为 `oryn-snap-…` 的镜像。

- 单个快照超过 `max_snapshot_gb` 就直接作废，不会挤掉别的项目。不写时取 10 与 `max_total_gb` 中较小的一个。
- `max_total_gb` 约束每个 Provider 上可用（ready）快照相对基础镜像多占的字节之和。超过上限时按最近使用时间退役其它项目的快照，新发布的那份总是保留。
- 退役的快照如果还有环境在用，它的镜像归那台环境，不计入上限，等环境删掉后由回收器删除。因此宿主上快照镜像的实际占用可能暂时高于 `max_total_gb`，多出的部分正是这些环境引用着的镜像。
- 用 `docker image prune -a` 删掉未被容器引用的快照不影响使用：下一个环境会退回基础镜像，快照随后重新构建。

dispatch 驱动只按引用名识别基础镜像（`ref:<镜像>`）：镜像内容变了而引用名不变时，旧快照要等 72 小时上限才退役。它也不上报快照大小，上面两个配额对它不起作用。见[用脚本接入其它后端（dispatch）](skill://oryn-docs/admin/backends/dispatch.md)。

## 清除可疑的快照

> **警告**
>
> 怀疑某次 setup 把不该留的东西（后门、泄露的凭据）拍进了快照时，立即清除该项目的快照。

```bash
oryn project snapshots ls <项目名或 id>               # 列出快照（含 building / ready / retired）；有预构建记录时另列一张预构建状态表
oryn project snapshots rm <项目名或 id>               # 作废全部类型的快照
oryn project snapshots rm <项目名或 id> --type <类型>  # 只作废该环境类型的快照
```

`rm` 会把可用的和正在构建的快照一起作废，之后的环境从基础镜像全新 setup，开启预构建时后台随后从基础镜像重建。快照镜像的配置里不保留环境令牌等环境变量。在 Web 界面里，项目设置页有「项目快照」开关、快照表与每个 Provider、类型的预构建状态。

## 设置项目的预热台数

在项目设置里把「预热 orb」设成 1–3，控制面就为这个项目保持这么多台已完成 setup、还没绑定线程的环境，新线程直接认领，跳过创建与 setup。

- 全局最多 `pool.max_total` 台。
- 预热环境常驻占用内存（空闲时照常被冻结），每 `max_age`（12 小时）换新一次。
- 以下情况不预热：项目既没有仓库也没有 setup 脚本；`active_window`（72 小时）内没有新线程；Provider 离线；上一台预热环境的 setup 失败后 1 小时内。
- 请求了浏览器 Profile 的线程不认领预热环境。

## 限制

| 项 | 值 |
|---|---|
| 同一血统的最长复用时间 | `max_age`，缺省 72 小时 |
| 同一血统的刷新次数 | `max_depth`，缺省 16 次 |
| 每个 Provider 的快照缓存 | `max_total_gb`，缺省 40 GB |
| 单个快照 | `max_snapshot_gb`，缺省取 10 与 `max_total_gb` 中较小的一个 |
| 同时进行的预构建 | 每个 Provider `snapshots.prebuild.max_concurrent`，缺省 1；全局 `snapshots.prebuild.max_total`，缺省 4 |
| 同一项目、Provider、类型两次开建的间隔 | `snapshots.prebuild.min_interval`，缺省 15 分钟 |
| 每个项目的预热台数 | 1–3 |
| 全局预热台数 | `pool.max_total`，缺省 2 |
| 预热环境换新周期 | `pool.max_age`，缺省 12 小时 |

## 相关

- [环境配置：setup、resume、快照与预热](skill://oryn-docs/guide/projects/environment.md)
- [`oryn project` 命令参考](skill://oryn-docs/reference/cli/project.md)
- [`orynd.yaml` 配置参考](skill://oryn-docs/reference/config/orynd-yaml.md)
- [带 Docker 的环境（Sysbox）](skill://oryn-docs/admin/backends/sysbox.md)
- [`.oryn/setup` 与 `.oryn/resume`](skill://oryn-docs/reference/project-files/setup-resume.md)
