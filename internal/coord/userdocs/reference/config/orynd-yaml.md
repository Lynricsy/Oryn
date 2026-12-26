# orynd.yaml

控制面配置文件的全部键、类型、默认值与约束。

在线版（带截图）：https://docs.oryn.best/reference/config/orynd-yaml/

## 文件位置与加载

控制面 `orynd` 启动时读取一个 YAML 配置文件，默认路径是 `/etc/oryn/orynd.yaml`，用 `--config` 指定其它路径：

```bash
orynd --config /etc/oryn/orynd.yaml
```

本机管理子命令同样读这个文件，`--config` 要写在子命令之前，例如 `orynd --config /etc/oryn/orynd.yaml setup-token`。

- **严格解析。** 文件里出现未知键时 orynd 拒绝启动；升级后若某个键已被删除，要先从文件里删掉它。
- **未写的键取默认值。** 下表「默认值」一列就是不写该键时的取值；标「（必填）」的键没有默认值。
- **启动时校验。** 取值不合法时 orynd 拒绝启动，并一次列出全部错误，错误信息里带出对应的键（如 `sandbox.idle`）。
- **时长**写成 Go 时长字符串，如 `10s`、`5m`、`720h`；`0s` 表示零。
- **相对路径**（`data_dir`、`coordinator.dir`、`artifacts.render.dir` 等）按 orynd 启动时的工作目录转成绝对路径。`artifacts.render.chromium` 与 `repos.git` 写不带斜杠的名字时按 `PATH` 查找。
- **运行时覆盖。** 说明里注明「可在 设置 → 回收与存储 覆盖」的 16 个键，覆盖值存在 `oryn.db` 里，优先于本文件，改完不用重启；在那里点「恢复」删除覆盖后回落到本文件的值。其余键改动后要重启 orynd。

## 最小示例

```yaml
listen: ["127.0.0.1:7600", "172.17.0.1:7600"]   # 第二项 = docker0 网桥地址，供本机的环境直连
public_url: "https://oryn.example.com"          # WebAuthn RP ID 取其主机名，必须与浏览器访问地址一致
portal_domain: "orb.example.com"               # Portal 泛域名；留空则不启用 Portal
data_dir: "/var/lib/oryn"
log_level: "info"
idle: { agent_idle: "5m", user_idle: "20m", stop_after_frozen: "24h", wake_on_focus: true }
orb_defaults: { provider: "", type: "" }
push: { gateway: { url: "https://push.oryn.best" } }   # 官方推送网关；空串 = 关闭
repos: { git: "", max_mirror_gb: 5, max_lfs_cache_gb: 2, min_free_gb: 2 }   # 项目仓库镜像（此行为默认值）
```

## 顶层键

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `listen` | 字符串列表 | `["127.0.0.1:7600"]` | 控制面的监听地址列表（`host:port`）。环境（orb）不经反代、直连这里；与 Docker Provider 同机部署时通常再加一项 docker0 网桥地址（如 `172.17.0.1:7600`，用 `ip -4 addr show docker0` 查看）。 约束：不能为空；每项须是 `host:port`。 |
| `public_url` | 字符串 | （必填） | 浏览器访问 Oryn 的地址，如 `https://oryn.example.com`。WebAuthn 的 RP ID 取它的主机名，必须与浏览器访问地址一致；Portal 地址沿用它的协议与端口。 约束：须是绝对 URL。 |
| `portal_domain` | 字符串 | 空 | Portal 泛域名，如 `orb.example.com`。受管服务的 Portal 地址、Boxes 应用地址、Artifact 隔离帧与发布页都在 `*.<portal_domain>` 之下。空 = 不启用 Portal。 约束：须是小写主机名，不带协议、端口与尾点；`public_url` 的主机名不得是 `<单标签>.<portal_domain>`，等于 `portal_domain` 本身是允许的。 |
| `data_dir` | 字符串 | `/var/lib/oryn` | 控制面数据目录：`oryn.db`、密钥库的 `master.key`、项目仓库镜像与托管仓库所在的 `repos/` 都在这里，备份时必须包含 `repos/`。相对路径按启动时的工作目录转成绝对路径。 约束：不能为空。 |
| `log_level` | 字符串 | `info` | 控制面的日志级别。 约束：取 `debug`、`info`、`warn`、`error` 之一。 |

## idle

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `idle.agent_idle` | 时长 | `5m` | Agent 空闲多久后冻结环境。运行中的环境在 Agent 空闲达到本值、且用户空闲达到 `user_idle` 时自动冻结。 约束：须为正。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `idle.user_idle` | 时长 | `20m` | 用户空闲多久后冻结环境，与 `agent_idle` 同时满足才冻结。已授权的 Portal 请求（含公开访客）也计为用户交互。 约束：须为正。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `idle.stop_after_frozen` | 时长 | `24h` | 环境冻结超过本值后转为停机。停机保留磁盘状态，唤醒要冷启动。 约束：须为正。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `idle.wake_on_focus` | 布尔 | `true` | 打开线程页时是否唤醒冻结的环境。已停机的环境不会因此唤醒：文件面板只读浏览，发消息或点「唤醒」后才冷启动。 可在 设置 → 回收与存储 覆盖，无需重启。 |

## orb_defaults

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `orb_defaults.provider` | 字符串 | 空 | 新建环境时省略 Provider 所用的 Provider 名称。确定顺序：显式指定 → 项目默认 → 本键 → 源环境的 Provider → 唯一可用的 Provider。空 = 不设。 约束：不能是保留名 `@host`。 |
| `orb_defaults.type` | 字符串 | 空 | 新建环境时省略类型所用的类型名称。确定顺序：显式指定 → 项目默认 → 本键 → Provider 的 `default_type`。空 = 不设。 |

## push

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `push.gateway.url` | 字符串 | `https://push.oryn.best` | `url` 是网关的 origin（不带路径）：https，或回环主机的 http（本机验收）；空串 = 关闭网关。 约束：空串，或不带路径、查询串、用户信息与结尾斜杠的 origin：`https://…`，或回环主机（`localhost` 或回环 IP）的 `http://…`。 |

## coordinator

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `coordinator.omp_path` | 字符串 | `/usr/local/lib/oryn/omp` | `omp_path` 是宿主上的 omp 二进制（与 orb 镜像同一份发布产物）。 约束：不能为空。 |
| `coordinator.dir` | 字符串 | 空 | `dir` 是协调宿主的工作目录（omp 副本、HOME、host.log）；空 = `<data_dir>`/coordinator。 |
| `coordinator.user` | 字符串 | 空 | `user` 是 orynd 以 root 运行时协调宿主降权到的账号。空（缺省）、nobody、nfsnobody 或 uid 65534 的账号 = 自动：使用（必要时用 useradd 创建）本实例专用的系统账号 oryn-coord-<协调目录路径的 fnv32a>。写别的名字则用该账号（须不是 root，且不被本实例以外的进程使用）。 |
| `coordinator.egress_port` | 整数 | `7811` | `egress_port` 是协调宿主内模型代理监听的回环端口。 约束：1–65535。 |
| `coordinator.verify_omp` | 布尔 | `true` | 为 `true`（或不写）时，orynd 核对 omp 的 sha256 与编进 orynd 的 `core/source.json` 是否一致，不一致时协调功能不可用。本地改过 Core、确实要用自己的构建时设为 `false`。 |
| `coordinator.model` | 字符串 | 空 | `model` 是协调对话的默认模型（"provider/id"）；空 = omp 配置的默认模型。 约束：非空时须是 `provider/id` 形式。 |
| `coordinator.web_allow_hosts` | 字符串列表 | `[]` | `web_allow_hosts` 是全局助手联网时允许连接的非公网目标：小写的 host 或 host:port，只对域名有意义；不在表里的目标若解析到回环、私网、链路本地等地址，正向代理一律拒绝。 |

## schedule

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `schedule.deliver_timeout` | 时长 | `10m` | 线程内定时任务一次投递的超时时间，超时的运行记为失败（`deliver_timeout`）。 约束：至少 `1m`。 |
| `schedule.max_failures` | 整数 | `3` | 定时任务连续失败多少次后自动暂停并发出通知。 约束：至少为 1。 |

## stats

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `stats.retention.samples` | 时长 | `720h` | `samples` 是 orb 资源采样（orb_samples）的保留期。 约束：为 `0`（永久）或至少 `24h`。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `stats.retention.events` | 时长 | `8760h` | `events` 是已删除 orb 的事件与 setup 记录、预算告警账本的保留期（活 orb 的事件永不删）。 约束：为 `0`（永久）或至少 `24h`。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `stats.retention.usage` | 时长 | `0s`（永久） | `usage` 是用量 / 工具调用 / 回合事实行的保留期。 约束：为 `0`（永久）或至少 `24h`。 可在 设置 → 回收与存储 覆盖，无需重启。 |

## snapshots

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `snapshots.enabled` | 布尔 | `true` | `enabled` 是全局开关；关闭后既不建立也不使用项目快照（项目自己的开关之上）。 |
| `snapshots.max_age` | 时长 | `72h` | `max_age` 是一条快照血统（从基础镜像全新 setup 起算，刷新不重置）的最长复用时间。 约束：须为正。 |
| `snapshots.max_depth` | 整数 | `16` | `max_depth` 是同一血统内的刷新次数上限，超过即退役、下次从基础镜像重建。 约束：1–64。 |
| `snapshots.min_setup` | 时长 | `10s` | `min_setup` 是值得建立新血统的最短 setup 耗时；更快的 setup 不建快照。 约束：须为正。 |
| `snapshots.max_total_gb` | 整数 | `40` | `max_total_gb` 是每个 provider 上项目快照（相对基础镜像）合计占用的上限。 约束：至少为 1。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `snapshots.max_snapshot_gb` | 整数 | `0`（自动） | 单个快照（相对基础镜像）的大小上限，单位 GB；超出即作废删除，不挤占其它快照。`0` = 未设置，取 10 与 `max_total_gb` 中较小的一个。 约束：`0` 或 1 至 `max_total_gb`。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `snapshots.prebuild.enabled` | 布尔 | `true` | `enabled` 是后台预构建的全局开关：开启时由不绑定线程的构建 orb 跟着基线制作项目快照，用户线程的 orb 不再发布快照；关闭后用户线程的 orb 照旧自己发布快照。 |
| `snapshots.prebuild.debounce` | 时长 | `60s` | `debounce` 是基线新提交首次被观察到之后等多久才开建：合并连续推送，只建最新的提交。 约束：须为正。 |
| `snapshots.prebuild.min_interval` | 时长 | `15m` | `min_interval` 是同一个键（项目、provider、类型）两次开建之间的最小间隔。 约束：不小于 `debounce`。 |
| `snapshots.prebuild.max_concurrent` | 整数 | `1` | `max_concurrent` 是每个 provider 上同时进行的预构建上限。 约束：1–8。 |
| `snapshots.prebuild.max_total` | 整数 | `4` | `max_total` 是全局同时进行的预构建上限。 约束：1–32。 |
| `snapshots.prebuild.renew_before` | 时长 | `12h` | `renew_before` 是血统到 `snapshots.max_age` 之前多久从基础镜像提前重建（旧快照在新快照发布之前照常使用）。 约束：须为正且小于 `snapshots.max_age`。 |
| `snapshots.prebuild.poll_interval` | 时长 | `10m` | `poll_interval` 是兜底同步项目镜像的周期（没有 webhook 的项目靠它发现基线前进）。 约束：至少 `1m`。 |
| `snapshots.prebuild.failure_backoff` | 时长 | `1h` | `failure_backoff` 是同一个目标提交构建失败后的退避时长。 约束：须为正。 |

## pool

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `pool.max_total` | 整数 | `2` | `max_total` 是全局预热 orb（warming + idle）上限；0 = 关闭预热池。 约束：0–16（`0` = 关闭预热池）。 |
| `pool.max_age` | 时长 | `12h` | `max_age` 是 idle 池 orb 的最长存活时间，到期回收换新。 约束：须为正。 |
| `pool.active_window` | 时长 | `72h` | `active_window` 是项目「活跃」的判定窗口：窗口内没有新线程的项目不预热。 约束：须为正。 |

## orb_tls

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `orb_tls.listen` | 字符串列表 | `[]`（不开启） | `listen` 是 TLS 监听地址（host:port，host 必须是 IP，例如 172.18.0.1:7643）；这些 IP 总会写进服务端证书。 约束：每项为 `host:port`，主机部分须是 IP，端口 1–65535。 |
| `orb_tls.hosts` | 字符串列表 | `[]` | `hosts` 是服务端证书里额外的 SAN（主机名或 IP）。 约束：每项须是 IP 或合法主机名。 |

## github

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `github.api_url` | 字符串 | `https://api.github.com` | GitHub API 的上游地址。连接 github.com 时不需要改。 约束：须是带协议与主机的 http(s) 地址，不带查询串与片段；结尾的 `/` 会被去掉。 |
| `github.web_url` | 字符串 | `https://github.com` | GitHub 网页的上游地址，例如注册 OAuth App 的链接 `<web_url>/settings/applications/new`。连接 github.com 时不需要改。 约束：须是带协议与主机的 http(s) 地址，不带查询串与片段；结尾的 `/` 会被去掉。 |

## artifacts

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `artifacts.render.chromium` | 字符串 | 空 | `chromium` 是可执行文件路径；空 = 依次在 PATH 里找 chromium、chromium-browser、google-chrome-stable、google-chrome。 |
| `artifacts.render.user` | 字符串 | 空 | `user` 是 orynd 以 root 运行时跑 `chromium` 的账号（不能是 root）；root 下为空则渲染停用。非 root 时不用。 约束：不能是 `root`。 |
| `artifacts.render.no_sandbox` | 布尔 | `false` | `no_sandbox` 为真时给 `chromium` 传 --no-sandbox：只在 orynd 自己跑在专用容器里、`chromium` 的命名空间沙箱起不来时才打开。 |
| `artifacts.render.concurrency` | 整数 | `2` | `concurrency` 是同时运行的 `chromium` 上限；0（缺省）= 2。 约束：0–16（`0` 按 2 处理）。 |
| `artifacts.render.dir` | 字符串 | 空 | `dir` 是作业目录的上级目录；空 = `<data_dir>`/artifacts/render。渲染账号必须能进入它的每一级上级目录（data_dir 是 root 的 0700 目录时，要设到 /var/tmp/oryn-render 这类位置）。 |
| `artifacts.office.url` | 字符串 | 空 | `url` 是浏览器访问引擎的地址（编辑器 iframe 与表单提交的目标）；空 = 不启用引擎。 约束：须是不带路径与查询的 http(s) 绝对地址；结尾的 `/` 会被去掉。 |
| `artifacts.office.internal_url` | 字符串 | 空 | `internal_url` 是控制面访问引擎的地址（discovery、能力、转换）；空 = 同 `url`。 约束：须是不带路径与查询的 http(s) 绝对地址；需要同时配置 `artifacts.office.url`。 |
| `artifacts.office.wopi_base` | 字符串 | 空 | `wopi_base` 是引擎回调控制面 WOPI 端点的地址；空 = public_url。 约束：须是不带路径与查询的 http(s) 绝对地址；需要同时配置 `artifacts.office.url`。 |

## attachments

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `attachments.max_mb` | 整数 | `1024` | 单个线程附件的上限（MiB），缺省 1 GiB。上传时控制面校验，超出回 413 `too_large`；Web 上传前按同一上限预检。只管线程附件：全局助手文件库与公开的环境文件仍各为 100 MiB。附件超过 600 MiB 时，反代要给 `/api/v1/attachments` 放开请求体上限，见[反向代理与 HTTPS](skill://oryn-docs/admin/install/reverse-proxy.md)；旧版 orbd 的环境只收 100 MiB 以内的附件，升级后新建的环境不受此限。 约束：1–10240。 |

## repos

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `repos.git` | 字符串 | 空 | `git` 是 git 可执行文件；空 = 在 PATH 里找 git（不带斜杠的名字也按 PATH 查找）。 |
| `repos.max_mirror_gb` | 整数 | `5` | `max_mirror_gb` 是单个镜像的大小上限；0（缺省）= 5。拉取后超出即删除镜像并记 too_large。 约束：不能为负（`0` 按缺省值处理）。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `repos.min_free_gb` | 整数 | `2` | `min_free_gb` 是数据盘要保留的可用空间：低于它时不克隆、不拉取、不接受推送；0（缺省）= 2。 约束：不能为负（`0` 按缺省值处理）。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `repos.max_lfs_cache_gb` | 整数 | `2` | `max_lfs_cache_gb` 是镜像项目 `git` LFS 对象缓存的总上限（所有项目合计，按最近使用淘汰）；0（缺省）= 2。 约束：不能为负（`0` 按缺省值处理）。 可在 设置 → 回收与存储 覆盖，无需重启。 |

## sandbox

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `sandbox.enabled` | 布尔 | `true` | 控制面是否提供 Agent 沙箱。关掉后新建沙箱返回 `sandbox_disabled`，Agent 的系统提示里也不再有沙箱指引。Provider 默认不提供沙箱，须在 `provider.yaml` 里另行开启。 |
| `sandbox.max_per_orb` | 整数 | `2` | `max_per_orb` 是每台 owner orb 同时在用的沙箱上限；`max_total` 是全局上限。 约束：至少为 1。 |
| `sandbox.max_total` | 整数 | `8` | 全局同时在用（创建中与就绪）的沙箱上限；工作区回收的删盘前验收沙箱也计入（不计入 `max_per_orb`）。 约束：不小于 `max_per_orb`。 |
| `sandbox.idle` | 时长 | `30m` | `idle` 是缺省空闲超时（创建时可设 5–240 分钟覆盖）；`max_lifetime` 是最长寿命硬上限。 约束：`5m`–`4h`。 |
| `sandbox.max_lifetime` | 时长 | `12h` | 沙箱最长寿命的硬上限，绝对 TTL 与续期都不能越过它。 约束：不小于 `idle`，不超过 `72h`。 |
| `sandbox.default_backend` | 字符串 | `kvm` | `default_backend` 是 backend 省略时优先选的后端：kvm 或 docker。 约束：`kvm` 或 `docker`。 |

## antigravity

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `antigravity.dir` | 字符串 | 空（`<data_dir>/antigravity`） | `agy` 的凭据、会话库、网关账本与由 Oryn 安装的程序所在目录。相对路径按启动时的工作目录转成绝对路径。 |
| `antigravity.agy_path` | 字符串 | 空 | 自备 `agy` 程序的路径；空表示用设置页安装的版本。 约束：空或绝对路径。 |
| `antigravity.user` | 字符串 | 空 | `orynd` 以 root 运行时，`agy` 改用哪个系统账号运行；空表示用本实例的专用账号 `oryn-agy-<后缀>`，不存在时自动创建。 约束：不能是 `root`。 |
| `antigravity.max_sessions` | 整数 | `6` | 同时运行的 `agy` 会话上限。 约束：1–64。 |
| `antigravity.idle_timeout` | 时长 | `5m` | 会话空闲多久后结束它的进程；会话记录留在磁盘上。 约束：`1m`–`24h`。 |
| `antigravity.hold_limit` | 时长 | `150s` | 一次工具调用最多等多久，超时取消这一轮。 约束：`30s`–`170s`。 |
| `antigravity.session_ttl` | 时长 | `336h` | 会话记录空闲多久后清掉。 约束：`1h`–`8760h`。 |
| `antigravity.allow_hosts` | 字符串列表 | `["*.googleapis.com", "*.google.com", "antigravity.google", "*.antigravity.google"]` | `agy` 能连接的主机。`*.<域名>` 只匹配子域名。 约束：不能为空；每项是小写主机名或 `*.<域名>`，不带端口。 |

## browser_proxy

orb 桌面浏览器的出口代理（「设置 → 网站登录」页的「出口代理」分组）。上游代理由控制面拨号，必须能从控制面主机访问到。

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `browser_proxy.ip_echo_url` | 字符串 | `https://www.cloudflare.com/cdn-cgi/trace` | 「测试」代理时经代理访问的回显地址，用来得到出口 IP：正文里有 `ip=` 行就取它，否则把整段正文当 IP。 约束：须是 https 地址，不带 userinfo 与 fragment。 |
| `browser_proxy.dial_timeout` | 时长 | `15s` | 拨上游代理并建好隧道的期限（含 TLS 与代理认证）。 约束：`1s`–`60s`。 |
| `browser_proxy.max_tunnels_per_orb` | 整数 | `128` | 每台 orb 同时经代理的隧道上限。 约束：`99`–`512`（不小于浏览器策略的 `MaxConnectionsPerProxy` 99）。 |
| `browser_proxy.max_tunnels` | 整数 | `1024` | 全部 orb 合计同时经代理的隧道上限。 约束：不小于 `max_tunnels_per_orb`，不超过 `8192`。 |
| `browser_proxy.tunnel_idle` | 时长 | `10m` | 隧道两个方向都没有数据多久后回收；还在传数据的长连接不受影响。 约束：至少 `1m`。 |
| `browser_proxy.geoip_db` | 字符串 | 空 | MaxMind DB 格式 GeoIP 城市库（须带 `location.time_zone`，如 GeoLite2 City）的路径。配了以后桌面浏览器的时区按出口 IP 所在地设置，浏览器下次启动时生效；空表示不查，沿用 UTC。 约束：空或绝对路径；文件打不开时 `orynd` 拒绝启动。 |

## swap

更换 Orb（热换：同一 provider 内换一种规格，或换到另一个 provider；线程、会话与工作区一起搬到新 orb）的安全边界，两种热换都适用。不在「设置 → 回收与存储」里覆盖，改了要重启。

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `swap.retain_old` | 时长 | `24h` | 换完之后旧 orb 冻结保留多久，期间可以回滚到它；到期后旧 orb 被回收。`0s` = 换完立即回收旧 orb，此时没有回滚。 约束：不能为负。 |
| `swap.quiesce_timeout` | 时长 | `2h` | 等这台 orb 上全部线程的当前回合结束的上限，超时后放弃更换、线程留在原 orb。`0s` = 不限（随时可以取消）。 约束：不能为负。 |
| `swap.probe_timeout` | 时长 | `5m` | 新 orb 就绪后验证每个线程的会话都能续上的总时限，超时视为验证失败、线程留在原 orb。 约束：须为正。 |

## access_tokens

访问令牌（`oat_…`，「设置 → 访问令牌」）调用对外线程 API（`/api/v1/external/threads`）时的限流。只能在本文件里改，改完要重启 orynd，不能在 设置 → 回收与存储 覆盖。

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `access_tokens.rate.burst` | 整数 | `60` | 每个令牌可连发的请求数（四个对外接口共用一个桶）；超出回 429 `rate_limited` 并带 `Retry-After`。被拒绝的越权请求不占这个桶。 约束：`1`–`1000`。 |
| `access_tokens.rate.per_minute` | 整数 | `60` | 每个令牌每分钟补充的请求数。 约束：`1`–`6000`。 |
| `access_tokens.threads_per_hour` | 整数 | `20` | 每个令牌每小时最多新建的线程数，按最近一小时内该令牌建成的线程计（重启不清零，失败的创建不计）；超出回 429 `thread_quota_exceeded`。 约束：`1`–`500`。 |

## workspace

工作区回收：停机的环境长时间没有活动时，控制面把工作区（仓库的整个 `.git` 与未被 `.gitignore` 忽略的文件、各线程的会话、`~/orb-backup/`）加密存成备份（`<data_dir>/workspace-archives/`），在一台断网、零凭据的沙箱里核对无误后释放环境；在线程里发消息或点「立即恢复」时从备份恢复到新环境。删盘前的核对要用 Agent 沙箱：`sandbox.enabled` 为 `false` 或没有 Provider 开启沙箱时不会回收。跨 provider 热换的中转备份同样计入 `archive_max_total_gb`。四个键取 `0` 都表示不做对应的回收或限制。行为见[环境如何随线程生灭](skill://oryn-docs/guide/environments/lifecycle.md)，备份文件见[备份](skill://oryn-docs/admin/operations/backup.md)。

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `workspace.reclaim_after` | 时长 | `168h` | 环境无活动多久后保存工作区并释放；只回收已停机的环境。`0` = 永不回收。 约束：不能为负。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `workspace.reclaim_notice` | 时长 | `72h` | 到期前多久在线程里显示提示条。`0` = 不提示。 约束：不能为负；`reclaim_after` 不为 `0` 时须小于它（`reclaim_after` 为 `0` 时不校验）。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `workspace.archive_retention` | 时长 | `0s`（跟随线程） | 环境释放后备份保留多久，到期删除，对应线程不能再恢复工作区。`0` = 跟随线程：引用它的线程全部删除后才删。 约束：不能为负。 可在 设置 → 回收与存储 覆盖，无需重启。 |
| `workspace.archive_max_total_gb` | 整数 | `200` | 全部备份合计的大小上限，单位 GB。达到上限后不再回收，保留原环境。`0` = 不限。 约束：不能为负。 可在 设置 → 回收与存储 覆盖，无需重启。 |

## alipay

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `alipay.bot_path` | 字符串 | 空 | 自备 `alipay-bot` 程序的路径；空表示由 Oryn 安装。 约束：空或绝对路径。 |
| `alipay.home` | 字符串 | 空（`<data_dir>/alipay`） | 运行 `alipay-bot` 用的家目录，钱包凭据存在这里。 约束：空或绝对路径。 |

## link

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `link.cli_path` | 字符串 | 空 | 自备 `link-cli` 程序的路径；空表示由 Oryn 安装。 约束：空或绝对路径。 |
| `link.dir` | 字符串 | 空（`<data_dir>/link`） | Link 钱包的安装与凭据目录。 约束：空或绝对路径。 |
| `link.port` | 整数 | `0`（用 `54321`） | `link-cli` 在本机回环地址上监听的端口。 约束：`0` 或 1–65535。 |
