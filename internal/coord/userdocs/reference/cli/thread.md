# oryn thread

线程

在线版（带截图）：https://docs.oryn.best/reference/cli/thread/

## 说明

### 运行位置

`oryn thread` 在你的电脑上与执行环境（orb）内都能运行，按当前位置选择实现；判定方式见[命令行总览](skill://oryn-docs/reference/cli/index.md)。在环境内运行时，调用方线程取自环境变量 `ORYN_THREAD_ID`。

| 子命令 | 你的电脑 | 环境内 |
|---|---|---|
| `new` | 可用 | 在本项目开一个子线程；只接受 `--title`、`--type`、`--json` |
| `show` | 可用 | 可用；不支持 `--entries` |
| `send` | 可用 | 可用 |
| `wait` | 不可用，改用 `oryn thread attach --exit-on-idle` | 可用 |
| `list`、`archive`、`rpc`、`abort`、`fork`、`restore`、`attach` | 可用 | 不可用 |

### 访问令牌

凭据是访问令牌（`oat_…`，例如设了 `ORYN_API_URL` 与 `ORYN_API_TOKEN=oat_…`）时，`new`、`show`、`send` 改走[对外线程 API](skill://oryn-docs/reference/api-guide.md#对外线程-api)，各自只接受一部分参数；其余子命令报 `访问令牌只能用于 oryn thread new / show / send` 并以 2 退出，不发请求。在环境内设了访问令牌时同样如此。

| 子命令 | 访问令牌下 |
|---|---|
| `new` | 只接受 `--project`（项目名或 id，原样交给服务端解析）、`--title`、`--label`、`--json`；标准输出打印线程 id，标准错误打印网页地址。线程一律新建环境、不可信，见[令牌、设备与单向信任](skill://oryn-docs/security/tokens-trust.md#访问令牌能做什么不能做什么) |
| `show` | 只接受 `--json`、`--entries`；打印 ID、标题、state、status、settled、项目、标签、URL、更新时间与最后一条回复（令牌有读消息的作用域时）；`--entries` 读完全部消息，逐条打印 `[role] text` |
| `send` | 只接受 `--queue`；服务端受理即返回，不等 Agent 应答 |

不支持的参数（包括 `new --model`、`send --timeout`）是调用错误，退出码 2，不发请求。只能读写这个令牌自己建的线程。

### `oryn thread restore`

线程所在的环境长期不用会被保存并释放（见[环境如何随线程生灭](skill://oryn-docs/guide/environments/lifecycle.md)）。`oryn thread restore <id>` 立即把它恢复到一台新环境，同一环境上的其它线程（含已归档的）一起改绑过去；上一次恢复失败时用它重试。直接向线程发消息同样会触发恢复，消息在恢复完成后送达。命令受理后立即返回，已有未结束的恢复时打印那一次；输出格式同 [`oryn orb swap`](skill://oryn-docs/reference/cli/orb.md)（`kind` 为 `restore`，另有 `archive` 一行），`--json` 输出原始结果。进度看 `oryn thread show <id> --json` 的 `workspace` 字段。线程还有环境时报 `conflict`，备份已过期或被删除时报 `no_orb`，退出码都是 1。

### 退出码

| 命令 | 退出码 |
|---|---|
| `oryn thread wait` | 0 线程静止；2 调用错误（不在环境内、控制口出错、不允许的目标、`--timeout` 不在 (0, 24h] 之内）；3 线程在等你回答；4 线程出错；124 等待超时 |
| `oryn thread attach --exit-on-idle` | 见到一个回合结束后：线程 idle 为 0，awaiting_input 为 3，error 为 4；在环境内调用为 2；尚未登录为 1 |
| 其它子命令 | 0 成功；1 错误；2 调用错误（含在环境内调用不可用的子命令） |

### 相关指南

- [新建线程与选择执行位置](skill://oryn-docs/guide/threads/new-thread.md)
- [回退、分叉与会话树](skill://oryn-docs/guide/threads/rewind-fork.md)
- [浏览器 Profile：复用登录态](skill://oryn-docs/guide/workbench/browser-profiles.md)
- [在自己的机器上跑线程（Runner）](skill://oryn-docs/guide/environments/runner.md)
- [在 box 上开线程](skill://oryn-docs/guide/boxes/threads-on-box.md)
- [命令行 oryn](skill://oryn-docs/guide/clients/cli.md)

## oryn thread

```text
线程

Usage:
  oryn thread [command]

Available Commands:
  abort       中止线程当前的回合
  archive     归档线程（--undo 取消归档）
  attach      挂到线程上：流式打印转录，可输入消息（steer）、作答待答请求或审批计划；挂着即算正在查看该线程
  export      导出线程活动分支的对话，默认写到标准输出
  fork        分叉线程（默认从当前叶子、共用当前 orb；--env copy 连环境快照出副本 orb），打印新线程 id
  list        列出线程（默认未归档）；orb 内列出可以 `oryn thread pull` 的线程
  new         新建线程（默认新建 orb；--orb 挂到已有 orb；--runner --dir 在 runner 的目录里）；orb 内在本项目开一个子线程
  pull        orb 内：把父子线程或同项目 / 同 Space 线程仓库里的改动取进当前仓库的 refs/oryn/threads/<id>/{head,snapshot}（不动工作区）
  reply       （orb 内）给向本线程发过消息的全局助手、Bot 或 Space 对话补发消息：回报未送出时随时可发，送出后 24 小时内可发
  restore     恢复线程已保存的工作区（orb 长期不用被释放后；也用于重试失败的恢复），打印这次恢复
  rpc         向线程的 agent 下发任意 omp RPC 命令并打印应答（如 get_state、set_thinking_level、compact）
  send        向线程发送消息（agent 忙时插入当前回合，即 steer；--queue 改为排在当前回合之后）
  show        显示线程（--entries 按活动分支逐条打印角色与文本）
  wait        orb 内：等线程静止并打印最后的回复（退出码 0 完成 / 3 等主人回答 / 4 出错 / 124 超时）

Flags:
  -h, --help   help for thread

Use "oryn thread [command] --help" for more information about a command.
```

## oryn thread abort

```text
先显示正在运行的是哪一条，确认后只停止那一条；这时它已经结束、换成了下一条的，什么也不停。
不在终端里运行时用 --turn 指定要停的回合（不带 --turn 运行会打印它的标识）。

Usage:
  oryn thread abort <id> [flags]

Flags:
      --force              环境不能核对要停的是哪一条时（agent 重启之前），在终端里当场确认后仍然停止正在运行的
  -h, --help               help for abort
      --timeout duration   等待 agent 应答的时长 (default 1m0s)
      --turn string        只停止这个标识的回合，不再询问
```

## oryn thread archive

```text
归档线程（--undo 取消归档）

Usage:
  oryn thread archive <id>… [flags]

Flags:
  -h, --help   help for archive
      --json   以 JSON 输出线程
      --undo   取消归档
```

## oryn thread attach

```text
退出码（--exit-on-idle）：见到一个回合结束后，线程 idle → 0、awaiting_input → 3、error → 4。
输入：每行一条；有待答请求时作为作答（编号或文字）；有待审批的计划时输入编号或选项名批准，
"save <路径>" 保存计划（相对路径按 agent 工作目录解析），其它文字作为修改意见发回；否则 steer 当前回合。/abort 中断，/quit 退出；
终端上 EOF 或 Ctrl-C 退出（agent 继续），管道输入结束后继续查看。

Usage:
  oryn thread attach <id> [flags]

Flags:
      --all            先打印全部消息
      --exit-on-idle   回合结束后退出（idle 0 / awaiting_input 3 / error 4）
  -h, --help           help for attach
      --json           把该线程的 thread.snapshot / entries / frame / ui.resolved / plan.resolved 原样逐行输出（NDJSON）
      --no-input       不读取输入
      --tail int       先打印活动分支上最近 N 条消息（0 = 不打印） (default 10)
```

## oryn thread export

```text
导出线程活动分支的对话，默认写到标准输出

Usage:
  oryn thread export <id> --format md|json|html [flags]

Flags:
      --format string   导出格式（必填：md、json 或 html）
  -h, --help            help for export
  -o, --output string   保存到文件，下载成功后替换原文件
      --yes             确认即使检测到疑似密钥也导出
```

## oryn thread fork

```text
分叉线程（默认从当前叶子、共用当前 orb；--env copy 连环境快照出副本 orb），打印新线程 id

Usage:
  oryn thread fork <id> [flags]

Flags:
      --entry string   从该条目分叉（缺省取当前叶子）
      --env string     share 共用当前 orb；copy 连环境快照出副本 orb (default "share")
  -h, --help           help for fork
      --json           以 JSON 输出新线程
```

## oryn thread list

```text
列出线程（默认未归档）；orb 内列出可以 `oryn thread pull` 的线程

Usage:
  oryn thread list [flags]

Flags:
      --archived         只列已归档线程
  -h, --help             help for list
      --json             以 JSON 输出
      --project string   按项目过滤（项目名、id 或 none）
  -q, --query string     标题 / 标签关键字
      --state string     按状态过滤（provisioning / working / awaiting_input / idle / error）
```

## oryn thread new

```text
新建线程（默认新建 orb；--orb 挂到已有 orb；--runner --dir 在 runner 的目录里）；orb 内在本项目开一个子线程

Usage:
  oryn thread new <prompt> [flags]

Flags:
      --app string               与 --box 同用：工作目录是该 app 的线上目录（缺省为机器本身）
      --box string               在 box 上开线程（名字或 id；与 --runner / --orb / --provider / --type 互斥）
      --browser-profile string   新 orb 选用的浏览器 Profile（名字或 id；none = 不用；缺省 = 项目默认）
      --dir string               runner 上的工作目录（绝对路径，须在 runner 声明的目录之内）
  -h, --help                     help for new
      --json                     以 JSON 输出线程
      --label stringArray        标签（可重复）
      --link stringArray         新 orb 上挂载的关联仓库（挂载名，可重复；缺省按项目设置）
      --no-link                  新 orb 上不挂载任何关联仓库
      --no-project               不关联项目
      --orb string               挂到已有 orb（orb-…；与 --provider / --type 互斥）
      --project string           项目名
      --provider string          orb provider 名称
      --readonly                 以只读副本使用浏览器 Profile（不取租约、不回写）
      --runner string            在 runner 上执行（名字或 id；需要 --dir）
      --share-dir                允许与其它未归档线程共用 --dir
      --space string             加入 Space（名字或 id；未给 --project 时取 Space 的项目）
      --takeover                 接管正被别的 orb 使用的浏览器 Profile（对方降级为只读）
      --title string             线程标题
      --type string              orb 类型
      --worktree string          先在 --dir（git 仓库）旁新建该名字的 worktree 与分支，线程在其中工作
```

## oryn thread pull

```text
orb 内：把父子线程或同项目 / 同 Space 线程仓库里的改动取进当前仓库的 refs/oryn/threads/<id>/{head,snapshot}（不动工作区）

Usage:
  oryn thread pull <id> [flags]

Flags:
  -h, --help   help for pull
      --json   以 JSON 输出对方仓库的状态
```

## oryn thread reply

```text
（orb 内）给向本线程发过消息的全局助手、Bot 或 Space 对话补发消息：回报未送出时随时可发，送出后 24 小时内可发

Usage:
  oryn thread reply <对话 id> <message> [flags]

Flags:
  -h, --help    help for reply
      --queue   排在对方当前回合之后，不插入当前回合
```

## oryn thread restore

```text
线程所在 orb 长期不用会被保存并释放；本命令新建一台 orb（优先沿用原来的 provider 与类型）、导入保存的工作区，
再把原 orb 上的全部线程一起改绑过去。受理后立即返回；已有未结束的恢复时打印那一次。直接向线程发消息同样会触发恢复。
进度用 `oryn thread show <id> --json` 的 workspace 字段查看（恢复中线程为 provisioning）。

Usage:
  oryn thread restore <id> [flags]

Flags:
  -h, --help   help for restore
      --json   输出原始 JSON
```

## oryn thread rpc

```text
<json> 是带字符串 type 的 omp 命令对象，例如 '{"type":"get_state"}'。应答以缩进 JSON 打印到标准输出；
agent 拒绝（success: false）时错误打到标准错误并以 1 退出。会话绑定、凭据等由 Oryn 管理的命令会被拒绝（managed_by_oryn），
分叉请用 `oryn thread fork`。

Usage:
  oryn thread rpc <id> <json> [flags]

Flags:
  -h, --help               help for rpc
      --timeout duration   等待 agent 应答的时长（含唤醒 orb） (default 5m0s)
```

## oryn thread send

```text
向线程发送消息（agent 忙时插入当前回合，即 steer；--queue 改为排在当前回合之后）

Usage:
  oryn thread send <id> <message> [flags]

Flags:
  -h, --help               help for send
      --queue              排在当前回合之后，不插入当前回合
      --timeout duration   等待 agent 应答的时长（含唤醒 orb） (default 5m0s)
```

## oryn thread show

```text
显示线程（--entries 按活动分支逐条打印角色与文本）

Usage:
  oryn thread show <id> [flags]

Flags:
      --entries   按活动分支打印条目
  -h, --help      help for show
      --json      以 JSON 输出线程
```

## oryn thread wait

```text
orb 内：等线程静止并打印最后的回复（退出码 0 完成 / 3 等主人回答 / 4 出错 / 124 超时）

Usage:
  oryn thread wait <id> [flags]

Flags:
  -h, --help               help for wait
      --json               以 JSON 输出线程信息
      --timeout duration   最长等待时间（上限 24h） (default 30m0s)
```
