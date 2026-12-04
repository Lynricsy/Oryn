# oryn orb

管理 orb（列表、详情、冻结 / 停机、唤醒、删除、热换、资源采样）

在线版（带截图）：https://docs.oryn.best/reference/cli/orb/

## 说明

### 运行位置

| 子命令 | 运行位置 |
|---|---|
| `ls`、`show`、`metrics`、`pause`、`resume`、`rm`、`swap` | 你的电脑：用 `oryn login` 的凭据调用控制面 API |
| `desktop`、`service`、`setup` | 只在执行环境（orb）内：经 orbd 本地控制口 `~/.oryn/orbd.sock` 执行。环境变量 `ORYN_ORB` 不是 `1` 时报错；orbd 未运行时报找不到控制口 |

Runner 上的线程不设置 `ORYN_ORB`，`desktop`、`service`、`setup` 在 Runner 上不可用。

### 退出码

| 命令 | 退出码 |
|---|---|
| `oryn orb setup run` | 0 成功；1 失败；2 调用错误 |
| `oryn orb service start`、`oryn orb service restart` | 0 全部服务 running；1 有服务不是 running；2 调用错误。不带服务名的 `start` 不把你手动停掉的服务算作失败 |
| `oryn orb desktop …` | 0 成功；1 未就绪、桌面未启用或启动失败；2 调用错误（不在环境内、orbd 不可达等） |
| `oryn orb swap` | 0 已受理；1 错误（含服务端拒绝，例如 `swap_unsupported`、`swap_same_type`、`orb_swapping`）；2 调用错误（缺少 `--type`） |
| 其它子命令 | 0 成功；1 错误 |

`oryn orb service` 的输出约定：每个受影响的服务向 stderr 写一行 `<name>: <status>, port <port>`；服务未停止、未失败且有 Portal 地址时，再向 stdout 写一行 `<Portal 地址>/`。

### `oryn orb desktop status` 的输出

每项一行，依次为：

| 行 | 内容 |
|---|---|
| `display <显示> ready` 或 `display <显示> not ready` | 图形桌面是否就绪 |
| `browser <状态>` | 桌面浏览器的状态 |
| `cdp <地址>` | `browser` 工具附着的 CDP 地址 |
| `profile <名字>` | 当前 Profile；不用 Profile 时为 `profile none` |
| `control <状态>` | 桌面控制状态：`idle`、`agent`、`user`，或 `ask <事项>: <原因>`；`ask` 期间主人同时接管了桌面时追加 `(user holds control)` |
| `proxy …` | 桌面浏览器的出口，见下 |

`proxy` 一行的取值：

- `proxy direct`：直连。
- `proxy <代理名> (via profile)`：经当前 Profile 绑定的出口代理。
- `proxy <代理名> (via override)`：经主人给这台环境临时选的出口代理。
- 所选代理已被删除时，代理名写作 `(deleted proxy)`，浏览器的连接一律被拒。
- `proxy unconfigured`：转发器还没收到控制面的出口配置，浏览器的连接一律被拒。
- `proxy unsupported`：环境里的 `orbd` 没有出口转发器（镜像早于这项功能），浏览器直连。

出口出错时，这一行末尾追加 `error <错误码>: <说明> (<RFC 3339 UTC 时间>)`，错误码为 `proxy_unreachable`（连不上代理；说明里只有代理名，没有地址）、`proxy_auth_failed`（代理拒绝了凭据）、`proxy_refused`（代理拒绝建立连接）、`proxy_missing`（所选代理已被删除）、`tunnel_limit`（连接数用完）、`link_down`（环境与控制面断开）等；单个目标被拒（`target_denied`，例如内网地址）不算出口出错，不出现在这里。下一次连接成功后消失。出口出错时，请主人检查代理，不要尝试绕过。

`--json` 输出原始结果。

### `oryn orb swap` 的输出

`oryn orb swap <orb-id> --type <类型>` 把这台环境连同其上全部线程换成另一种类型；加 `--provider <provider-id>` 且与来源不同时换到另一个 provider（跨 provider 热换：不拍快照，而是导出、导入工作区，被 `.gitignore` 忽略的文件、`~/workspace` 之外的家目录文件、系统软件包与运行中的进程不随迁）。`oryn orb swap cancel <orb-id>` 取消，`oryn orb swap rollback <新 orb-id>` 把线程搬回保留的旧环境。三者都在受理后立即返回，每项一行输出这次搬迁（[`oryn thread restore`](skill://oryn-docs/reference/cli/thread.md) 的输出格式相同）：

| 行 | 内容 |
|---|---|
| `id` | 搬迁 id（`swp_…`） |
| `kind` | `snapshot`（热换）、`rollback`（回滚）、`transfer`（跨 provider 热换）或 `restore`（恢复已保存的工作区） |
| `stage` | `quiesce`（等全部线程当前回合结束）、`snapshot`、`export`（导出工作区）、`create_orb`、`import`（导入工作区）、`probe`、`rebind`；终态 `done`、`failed`、`cancelled` |
| `from` / `to` | 被换下的环境与目标环境；目标还没建出来时为 `-` |
| `type` / `provider` | 目标类型与 provider |
| `threads` | 一起搬迁的线程数（含已归档的） |
| `archive` | `transfer` 的中转归档或 `restore` 恢复的备份（`wsa_…`）；没有时没有这一行 |
| `cancellable` | 现在能否取消（只在 `quiesce` 阶段为 `true`） |
| `retain until` | 完成后旧环境保留到此刻（本地时间），之前可以回滚；不保留时没有这一行 |
| `error` | 失败时为 `<错误码>: <说明>`，错误码为 `quiesce_timeout`、`snapshot_failed`、`create_failed`、`probe_failed`、`threads_changed`、`rebind_failed`，以及跨 provider 热换与恢复的 `export_failed`、`import_failed`、`quota_exceeded`、`untrusted_profile` |

之后的进度用 `oryn orb show <orb-id>` 查看其 `swap` 字段；完成后在新环境上出现 `rollback` 字段（旧环境与保留截止时间）。`--json` 输出原始结果。

### 相关指南

- [环境如何随线程生灭](skill://oryn-docs/guide/environments/lifecycle.md)
- [受管服务与 Portal 预览](skill://oryn-docs/guide/workbench/portal-services.md)
- [远程桌面与人机接管](skill://oryn-docs/guide/workbench/desktop.md)
- [环境配置：setup、resume、快照与预热](skill://oryn-docs/guide/projects/environment.md)
- [`.oryn/services.yaml`](skill://oryn-docs/reference/project-files/services-yaml.md)
- [`.oryn/setup` 与 `.oryn/resume`](skill://oryn-docs/reference/project-files/setup-resume.md)

## oryn orb

```text
管理 orb（列表、详情、冻结 / 停机、唤醒、删除、热换、资源采样）

Usage:
  oryn orb [command]

Available Commands:
  desktop     orb 内：查看桌面状态、启停桌面上的浏览器
  ls          列出 orb
  metrics     显示 orb 资源采样
  pause       冻结（--mode freeze，默认）或停机（--mode stop）
  resume      唤醒 orb
  rm          删除 orb（其线程保留条目）
  service     orb 内：启动 / 停止 / 查看受管服务（.oryn/services.yaml 与临时服务）
  setup       orb 内：重跑与查看环境 setup / resume、读写项目脚本
  show        显示 orb 详情（JSON）
  swap        热换 orb：连同其上全部线程换成另一种类型（可换到另一个 provider）

Flags:
  -h, --help   help for orb

Use "oryn orb [command] --help" for more information about a command.
```

## oryn orb desktop

```text
orb 内：查看桌面状态、启停桌面上的浏览器

Usage:
  oryn orb desktop [command]

Available Commands:
  browser     启停桌面上的浏览器
  status      显示桌面状态（显示、浏览器、CDP 地址、Profile）

Flags:
  -h, --help   help for desktop

Use "oryn orb desktop [command] --help" for more information about a command.
```

## oryn orb ls

```text
列出 orb

Usage:
  oryn orb ls [flags]

Flags:
      --all            包含已删除的 orb
  -h, --help           help for ls
      --json           输出 JSON
      --state string   只列出该状态
```

## oryn orb metrics

```text
显示 orb 资源采样

Usage:
  oryn orb metrics <orb-id> [flags]

Flags:
  -h, --help             help for metrics
      --json             输出 JSON
      --since duration   起始时间（距今） (default 1h0m0s)
      --step int         降采样步长（秒）；0 = 原始采样
```

## oryn orb pause

```text
冻结（--mode freeze，默认）或停机（--mode stop）

Usage:
  oryn orb pause <orb-id> [flags]

Flags:
  -h, --help          help for pause
      --mode string   freeze 或 stop (default "freeze")
```

## oryn orb resume

```text
唤醒 orb

Usage:
  oryn orb resume <orb-id> [flags]

Flags:
  -h, --help   help for resume
```

## oryn orb rm

```text
删除 orb（其线程保留条目）

Usage:
  oryn orb rm <orb-id> [flags]

Flags:
  -h, --help   help for rm
```

## oryn orb service

```text
orb 内：启动 / 停止 / 查看受管服务（.oryn/services.yaml 与临时服务）

Usage:
  oryn orb service [command]

Available Commands:
  logs        显示服务日志末尾（-f：持续输出新内容）
  ls          列出受管服务
  restart     重读 services.yaml 后重启服务
  start       无 name：按 services.yaml 确保全部服务运行；--command：建立 / 替换临时服务；否则启动已声明的服务
  stop        停止服务（--remove：同时删除临时服务的定义）

Flags:
  -h, --help   help for service

Use "oryn orb service [command] --help" for more information about a command.
```

## oryn orb setup

```text
orb 内：重跑与查看环境 setup / resume、读写项目脚本

Usage:
  oryn orb setup [command]

Available Commands:
  logs           显示 setup 日志末尾（--resume：resume 日志）
  project-script 读写本 orb 所属项目的 setup / resume 项目脚本
  run            重跑 setup（--resume：重跑 resume）并实时输出；退出码 0 成功 / 1 失败 / 2 调用错误
  status         显示最近一次 setup / resume 的结果

Flags:
  -h, --help   help for setup

Use "oryn orb setup [command] --help" for more information about a command.
```

## oryn orb show

```text
显示 orb 详情（JSON）

Usage:
  oryn orb show <orb-id> [flags]

Flags:
  -h, --help   help for show
```

## oryn orb swap

```text
热换 orb：等全部线程当前回合结束（期间新消息暂持）→ 拍快照 → 以新类型建 orb → 验证会话 → 改绑线程。
--provider 与来源不同时为跨 provider 热换：快照换成导出、导入工作区（仓库的整个 .git 与未被忽略的文件、线程会话、~/orb-backup/）；
被 .gitignore 忽略的文件（依赖、构建产物）、~/workspace 之外的家目录文件、系统软件包与运行中的进程不随迁。
受理后立即返回；进度用 `oryn orb show <orb-id>` 的 swap 字段查看。旧 orb 保留一段时间，可用 `oryn orb swap rollback <新 orb-id>` 回滚。

Usage:
  oryn orb swap <orb-id> --type <类型> [--provider <provider-id>] [flags]
  oryn orb swap [command]

Available Commands:
  cancel      取消未结束的热换（只在等待回合结束阶段可取消）
  rollback    回滚已完成的热换：线程搬回保留的旧 orb（<orb-id> 为换出来的新 orb；新 orb 上的改动会丢失）

Flags:
  -h, --help              help for swap
      --json              输出原始 JSON
      --provider string   目标 provider id；省略 = 来源的 provider，不同时为跨 provider 热换（导出、导入工作区）
      --type string       目标 orb 类型（必填）

Use "oryn orb swap [command] --help" for more information about a command.
```

## oryn orb desktop browser

```text
启停桌面上的浏览器

Usage:
  oryn orb desktop browser [command]

Available Commands:
  start       启动浏览器并等到 DevTools 就绪（至多 30 秒）
  stop        关闭浏览器

Flags:
  -h, --help   help for browser

Use "oryn orb desktop browser [command] --help" for more information about a command.
```

## oryn orb desktop status

```text
显示桌面状态（显示、浏览器、CDP 地址、Profile）

Usage:
  oryn orb desktop status [flags]

Flags:
  -h, --help   help for status
      --json   输出 JSON
```

## oryn orb service logs

```text
显示服务日志末尾（-f：持续输出新内容）

Usage:
  oryn orb service logs <name> [flags]

Flags:
  -f, --follow      持续输出新内容直到中断
  -h, --help        help for logs
  -n, --lines int   显示末尾 N 行（0 = 全部） (default 200)
```

## oryn orb service ls

```text
列出受管服务

Usage:
  oryn orb service ls [flags]

Flags:
  -h, --help   help for ls
      --json   输出 JSON
```

## oryn orb service restart

```text
重读 services.yaml 后重启服务

Usage:
  oryn orb service restart <name> [flags]

Flags:
  -h, --help   help for restart
```

## oryn orb service start

```text
无 name：按 services.yaml 确保全部服务运行；--command：建立 / 替换临时服务；否则启动已声明的服务

Usage:
  oryn orb service start [name] [flags]

Flags:
      --command string    临时服务的命令（以 bash -lc 运行，须监听 $PORT）
      --cwd string        相对工作区根的工作目录
      --env stringArray   环境变量 KEY=VALUE（可重复）
      --health string     就绪探测的 HTTP 路径（如 /healthz）
  -h, --help              help for start
      --port int          固定端口（省略则自动分配，跨重启不变）
      --portal            为该服务开 portal（打印可从浏览器访问的地址）
```

## oryn orb service stop

```text
停止服务（--remove：同时删除临时服务的定义）

Usage:
  oryn orb service stop <name> [flags]

Flags:
  -h, --help     help for stop
      --remove   同时删除临时服务的定义与端口分配
```

## oryn orb setup logs

```text
显示 setup 日志末尾（--resume：resume 日志）

Usage:
  oryn orb setup logs [flags]

Flags:
  -h, --help        help for logs
  -n, --lines int   显示末尾 N 行（0 = 全部） (default 200)
      --resume      查看 resume 日志
```

## oryn orb setup project-script

```text
读写本 orb 所属项目的 setup / resume 项目脚本

Usage:
  oryn orb setup project-script [command]

Available Commands:
  get         打印项目脚本（给出阶段时只打印该脚本的原文）
  set         从文件（- 为标准输入）设置项目脚本；空内容表示清除

Flags:
  -h, --help   help for project-script

Use "oryn orb setup project-script [command] --help" for more information about a command.
```

## oryn orb setup run

```text
重跑 setup（--resume：重跑 resume）并实时输出；退出码 0 成功 / 1 失败 / 2 调用错误

Usage:
  oryn orb setup run [flags]

Flags:
  -h, --help     help for run
      --resume   重跑 resume 而不是 setup
```

## oryn orb setup status

```text
显示最近一次 setup / resume 的结果

Usage:
  oryn orb setup status [flags]

Flags:
  -h, --help   help for status
      --json   输出 JSON
```

## oryn orb swap cancel

```text
取消未结束的热换（只在等待回合结束阶段可取消）

Usage:
  oryn orb swap cancel <orb-id> [flags]

Flags:
  -h, --help   help for cancel
      --json   输出原始 JSON
```

## oryn orb swap rollback

```text
回滚已完成的热换：线程搬回保留的旧 orb（<orb-id> 为换出来的新 orb；新 orb 上的改动会丢失）

Usage:
  oryn orb swap rollback <orb-id> [flags]

Flags:
  -h, --help   help for rollback
      --json   输出原始 JSON
```

## oryn orb desktop browser start

```text
启动浏览器并等到 DevTools 就绪（至多 30 秒）

Usage:
  oryn orb desktop browser start [flags]

Flags:
  -h, --help   help for start
```

## oryn orb desktop browser stop

```text
关闭浏览器

Usage:
  oryn orb desktop browser stop [flags]

Flags:
  -h, --help   help for stop
```

## oryn orb setup project-script get

```text
打印项目脚本（给出阶段时只打印该脚本的原文）

Usage:
  oryn orb setup project-script get [setup|resume] [flags]

Flags:
  -h, --help   help for get
```

## oryn orb setup project-script set

```text
从文件（- 为标准输入）设置项目脚本；空内容表示清除

Usage:
  oryn orb setup project-script set setup|resume --file <path>|- [flags]

Flags:
      --file string   脚本文件路径，- 表示标准输入
  -h, --help          help for set
```
