# 命令行总览

oryn 的三个运行位置、凭据查找顺序、退出码约定与全部顶层命令的索引。

在线版（带截图）：https://docs.oryn.best/reference/cli/

`oryn` 是 Oryn 的命令行客户端。每个命令的完整参数见各命令页，页面内容原样收录 `oryn <命令> --help` 的输出。控制面、环境守护进程与推送网关的命令行见 [orynd](skill://oryn-docs/reference/cli/orynd.md)、[orbd](skill://oryn-docs/reference/cli/orbd.md)、[oryn-push-gateway](skill://oryn-docs/reference/cli/oryn-push-gateway.md)。

## 运行位置

| 位置 | 判定 | 与控制面的连接 |
|---|---|---|
| 你的电脑 | 不满足下面两行的条件 | 读取登录凭据（见下一节），调用控制面 REST API |
| 执行环境（orb）内 | 环境变量 `ORYN_ORB` 为 `1`，且 `ORYN_API_TOKEN` 为空 | 经环境内 orbd 的本地控制口 `~/.oryn/orbd.sock`；调用方线程取自环境变量 `ORYN_THREAD_ID` |
| Provider 主机 | 只用于 `oryn provider run` 与 `oryn provider preflight` | 读取 Provider 配置文件（缺省 `/etc/oryn/provider.yaml`），不使用登录凭据；`run` 还读取 `token_file` 指向的 Provider 令牌 |

- 「你的电脑」指任何持有登录凭据的位置。在环境内同时设置了 `ORYN_API_URL` 与 `ORYN_API_TOKEN` 时，`oryn` 也按这一行处理，改走控制面 REST API。
- `oryn orb setup`、`oryn orb service`、`oryn orb desktop` 只检查 `ORYN_ORB` 是否为 `1`，不看 `ORYN_API_TOKEN`。
- Runner 上的线程设置 `ORYN_RUNNER=1`，不设置 `ORYN_ORB`，因此只能在环境内使用的命令在 Runner 上不可用。
- 在环境内调用只能在环境外使用的命令时，报调用错误，退出码 2：

```text
oryn: `oryn thread list` 在 orb 内不可用
```

## 凭据

`oryn` 按以下顺序取得控制面地址与令牌：

1. `ORYN_API_URL` 与 `ORYN_API_TOKEN` 都不为空时，直接使用这两个值。只设其中一个不生效。
2. `ORYN_CREDENTIALS` 指向的凭据文件。
3. 用户配置目录下的 `oryn/credentials.json`。Go 的 `os.UserConfigDir()` 决定该目录：Linux 上为 `$XDG_CONFIG_HOME`，未设置时为 `~/.config`；macOS 上为 `~/Library/Application Support`。

凭据文件不存在时，命令报错并以 1 退出：

```text
oryn: 尚未登录：先运行 `oryn login --url <服务器地址>`
```

凭据文件由 [`oryn login`](skill://oryn-docs/reference/cli/login.md) 写入，是一个 JSON 对象：

| 字段 | 内容 |
|---|---|
| `url` | 控制面地址 |
| `token` | 设备令牌（`odt_` 开头） |
| `deviceId` | 设备 id，可省略 |

文件总以 0600 权限写入：先写同目录的临时文件，再改名替换，已有文件的宽松权限不会沿用。使用缺省位置时，`oryn` 还把 `oryn` 目录的权限收紧为 0700；`ORYN_CREDENTIALS` 指向别处时，不改动其父目录的权限。

请求以 `Authorization: Bearer <令牌>` 发出。

### 访问令牌模式

取到的令牌是访问令牌（`oat_` 开头，通常经 `ORYN_API_URL` 与 `ORYN_API_TOKEN` 提供）时，只有 [`oryn thread new / show / send`](skill://oryn-docs/reference/cli/thread.md#访问令牌) 可用，它们改走对外线程 API。其余命令（含 `oryn git-credential`，免得把访问令牌交给 git）报下面的错误并以 2 退出，不发请求；`oryn login`、`oryn provider run`、`help` 与 `completion` 不用这份凭据，照常可用。

```text
oryn: 访问令牌只能用于 oryn thread new / show / send
```

在环境内设了 `ORYN_API_TOKEN=oat_…` 时同样走控制面 REST API，按这一节处理。访问令牌能做什么见[令牌、设备与单向信任](skill://oryn-docs/security/tokens-trust.md#访问令牌能做什么不能做什么)。

## 全局参数

| 参数 | 说明 |
|---|---|
| `-h`、`--help` | 打印帮助 |
| `-v`、`--version` | 打印版本 |

## 退出码

出错时，`oryn` 在 stderr 打印 `oryn: <错误>`。

| 退出码 | 含义 |
|---|---|
| 0 | 成功 |
| 1 | 错误：未登录、控制面返回错误、参数解析失败，以及未归入下面各行的其它错误 |
| 2 | 调用错误：命令在当前位置不可用、参数组合不被接受、环境内的 orbd 控制口出错、访问令牌模式下不可用的命令或参数。少数参数校验失败返回 1 |

以下命令另有约定：

| 命令 | 退出码 |
|---|---|
| [`oryn thread wait`](skill://oryn-docs/reference/cli/thread.md) | 0 线程静止；2 调用错误；3 线程在等你回答；4 线程出错；124 等待超时 |
| [`oryn thread attach --exit-on-idle`](skill://oryn-docs/reference/cli/thread.md) | 见到一个回合结束后：idle 为 0，awaiting_input 为 3，error 为 4 |
| [`oryn sync`](skill://oryn-docs/reference/cli/sync.md) | 0 成功；1 运行或接口错误；2 前置条件不满足；3 本地改动或被忽略文件冲突 |
| [`oryn orb setup run`](skill://oryn-docs/reference/cli/orb.md) | 0 成功；1 失败；2 调用错误 |
| [`oryn orb service start`、`restart`](skill://oryn-docs/reference/cli/orb.md) | 0 全部服务 running；1 有服务不是 running；2 调用错误 |
| [`oryn orb desktop …`](skill://oryn-docs/reference/cli/orb.md) | 0 成功；1 未就绪、桌面未启用或启动失败；2 调用错误 |
| [`oryn profile …`](skill://oryn-docs/reference/cli/profile.md) | 0 成功；1 被控制面拒绝或浏览器没能启动；2 调用错误 |
| [`oryn boxes exec`](skill://oryn-docs/reference/cli/boxes.md) | 透传 box 上命令的退出码 |
| [`oryn sandbox exec`](skill://oryn-docs/reference/cli/sandbox.md) | 透传沙箱内命令的退出码 |
| [`oryn clone`](skill://oryn-docs/reference/cli/clone.md) | `git clone` 失败时透传其退出码 |
| [`oryn ssh test`](skill://oryn-docs/reference/cli/ssh.md) | 测试未通过时为 1 |

## 命令索引

「说明」一列是该命令 `--help` 的首行。

| 命令 | 说明 | 运行位置 |
|---|---|---|
| [`oryn artifact`](skill://oryn-docs/reference/cli/artifact.md) | Artifacts（orb 内） | 环境内 |
| [`oryn boxes`](skill://oryn-docs/reference/cli/boxes.md) | Boxes：常驻机器与应用部署 | 两处；`deploy` 只在环境内 |
| [`oryn clone`](skill://oryn-docs/reference/cli/clone.md) | 克隆 Oryn 托管的项目仓库（用 oryn login 的设备令牌认证） | 你的电脑 |
| [`oryn completion`](skill://oryn-docs/reference/cli/completion.md) | Generate the autocompletion script for oryn for the specified shell. | 任意位置，不连接控制面 |
| [`oryn config`](skill://oryn-docs/reference/cli/config.md) | omp 文本配置（全局 omp-home 或项目级 Agent 配置） | 你的电脑 |
| [`oryn design`](skill://oryn-docs/reference/cli/design.md) | 设计画布（orb 内） | 环境内 |
| [`oryn follow`](skill://oryn-docs/reference/cli/follow.md) | 全局助手的跟进话题（orb 内） | 环境内 |
| [`oryn git-credential`](skill://oryn-docs/reference/cli/git-credential.md) | git 凭据助手（由 oryn clone 登记） | 由 git 调用，读取登录凭据 |
| [`oryn git-identity`](skill://oryn-docs/reference/cli/git-identity.md) | orb 内 git 提交身份的全局默认值（项目可单独覆盖） | 你的电脑 |
| [`oryn github`](skill://oryn-docs/reference/cli/github.md) | GitHub 集成：分诊、重放投递、状态、清理、审计 | 你的电脑 |
| [`oryn library`](skill://oryn-docs/reference/cli/library.md) | 全局助手文件库（orb 内） | 环境内 |
| [`oryn login`](skill://oryn-docs/reference/cli/login.md) | 发起设备配对：打印网页批准地址与配对码，在已登录的浏览器里批准后自动取得设备令牌。 | 你的电脑 |
| [`oryn orb`](skill://oryn-docs/reference/cli/orb.md) | 管理 orb（列表、详情、冻结 / 停机、唤醒、删除、热换、资源采样） | 你的电脑；`desktop`、`service`、`setup` 只在环境内 |
| [`oryn profile`](skill://oryn-docs/reference/cli/profile.md) | 桌面浏览器的 Profile（orb 内） | 环境内 |
| [`oryn project`](skill://oryn-docs/reference/cli/project.md) | 项目管理 | 你的电脑 |
| [`oryn provider`](skill://oryn-docs/reference/cli/provider.md) | orb provider 管理 | 你的电脑；`run`、`preflight` 在 Provider 主机 |
| [`oryn runner`](skill://oryn-docs/reference/cli/runner.md) | runner 管理（自己的机器以 orbd run --runner 接入） | 你的电脑 |
| [`oryn sandbox`](skill://oryn-docs/reference/cli/sandbox.md) | Agent 沙箱：零凭据、用完即焚的隔离环境 | 两处；`ls`、`rm` 以外的子命令只在环境内 |
| [`oryn schedule`](skill://oryn-docs/reference/cli/schedule.md) | 定时：线程内定时（set）、每次新建线程的项目定时（add）与入站 Webhook（webhook） | 两处；`add`、`update`、`ls`、`run`、`runs`、`webhook` 只在环境外 |
| [`oryn secrets`](skill://oryn-docs/reference/cli/secrets.md) | 密钥库（值只写不读）与项目级环境变量 | 你的电脑 |
| [`oryn space`](skill://oryn-docs/reference/cli/space.md) | Space（目标 + 协调聊天 + 关联项目） | 你的电脑；环境内不可用 |
| [`oryn ssh`](skill://oryn-docs/reference/cli/ssh.md) | SSH 主机与钥匙：登记、测试、重置指纹、审计 | 你的电脑 |
| [`oryn stats`](skill://oryn-docs/reference/cli/stats.md) | 统计分析：用量、工具、orb、产出、预算（不带子命令时同 `stats usage`） | 你的电脑；环境内不可用 |
| [`oryn sync`](skill://oryn-docs/reference/cli/sync.md) | 持续镜像：本地 HEAD 游离在 orb 的提交上，工作区 = orb 的工作区；Ctrl-C / SIGTERM 后还原到原分支原提交。 | 你的电脑 |
| [`oryn thread`](skill://oryn-docs/reference/cli/thread.md) | 线程 | 两处；`wait` 只在环境内，`list`、`archive`、`rpc`、`abort`、`fork`、`attach` 只在环境外 |

「两处」表示在你的电脑上与环境内都能运行，按上面的判定选择实现；各子命令的差别见对应命令页开头的「说明」。
