# oryn profile

桌面浏览器的 Profile（orb 内）

在线版（带截图）：https://docs.oryn.best/reference/cli/profile/

## 说明

### 运行位置

只在执行环境（orb）内可用：以当前线程（环境变量 `ORYN_THREAD_ID`）的名义，经 orbd 本地控制口 `~/.oryn/orbd.sock` 查看与换用本 orb 桌面浏览器的 Profile，由控制面校验。在其它位置调用时报调用错误，退出码 2：

```text
oryn: `oryn profile` 只能在 orb 内使用
```

### 限制

- `ls` 只列出主人开了「允许 Agent 选用」的 Profile，加上本 orb 当前在用的 Profile（即使它没开）。列表不显示谁在占用。
- `use` 只能选开了「允许 Agent 选用」的 Profile。名字不存在与没开这个开关时，回同样的错误 `profile_not_allowed`。
- Profile 正被另一台 orb 独占时，`use` 回 `profile_in_use`，只能加 `--readonly` 以只读副本使用（改动不保存）。这条命令从不接管别的 orb 的 Profile，需要独占时请主人在界面上接管。
- 全自动入口（GitHub 触发、项目定时、Webhook）建立的 orb 上，`use` 回 `automation_orb`，只能用 `none`。主人仍可在界面上给这类 orb 选 Profile。
- 主人接管了桌面，或有待答的 `desktop_ask_user` 时，`use` 与 `none` 回 `control_user`。
- `use` 与 `none` 会关闭浏览器（独占使用的旧 Profile 先保存）、换好 Profile 后重新启动浏览器，等到 DevTools 就绪才返回，可能需要几分钟。

### 输出

`use` 与 `none` 成功时每项一行：

```text
profile 工作账号 exclusive
browser running
proxy 家里宽带 (via profile)
```

`none` 的第一行是 `profile none`；`readonly` 表示只读副本。`proxy` 一行是换好之后转发器的实际出口，取值同 [`oryn orb desktop status`](skill://oryn-docs/reference/cli/orb.md) 的 `proxy` 行（含出错时追加的 `error …`）；环境的 `orbd` 没有出口转发器时为 `proxy unsupported`。

`ls` 的表格列：`NAME`、`CURRENT`（本 orb 当前在用时为 `exclusive` 或 `readonly`，否则 `-`）、`IN USE`（被另一台 orb 独占时为 `yes (readonly only)`）、`SITES`（已登录站点数，近似值，未知为 `-`）、`PROXY`（Profile 绑定的出口代理，没有为 `-`）。`--json` 输出原始结果。

### 退出码

| 退出码 | 含义 |
|---|---|
| 0 | 成功 |
| 1 | 被控制面拒绝：`profile_not_allowed`、`profile_in_use`、`control_user`、`automation_orb`，或浏览器没能启动（`browser_failed`） |
| 2 | 调用错误：不在环境内、名称为空、调用方线程不属于本 orb、orbd 控制口不可达 |

`profile_in_use` 时的提示：

```text
oryn: profile "工作账号" is in use by another orb; run "oryn profile use 工作账号 --readonly" for a read-only copy (changes are not saved), or ask the owner to take it over in Oryn
```

### 相关指南

- [浏览器 Profile](skill://oryn-docs/guide/workbench/browser-profiles.md)
- [远程桌面与人机接管](skill://oryn-docs/guide/workbench/desktop.md)

## oryn profile

```text
桌面浏览器的 Profile（orb 内）

Usage:
  oryn profile [command]

Available Commands:
  ls          列出可以选用的 Profile（主人允许 Agent 选用的，加上当前的）
  none        不使用 Profile（浏览器不带主人的登录态），浏览器重启、DevTools 就绪后返回
  use         换用一个 Profile，浏览器以它重启、DevTools 就绪后返回

Flags:
  -h, --help   help for profile

Use "oryn profile [command] --help" for more information about a command.
```

## oryn profile ls

```text
列出可以选用的 Profile（主人允许 Agent 选用的，加上当前的）

Usage:
  oryn profile ls [flags]

Flags:
  -h, --help   help for ls
      --json   以 JSON 输出结果
```

## oryn profile none

```text
不使用 Profile（浏览器不带主人的登录态），浏览器重启、DevTools 就绪后返回

Usage:
  oryn profile none [flags]

Flags:
  -h, --help   help for none
```

## oryn profile use

```text
换用一个 Profile，浏览器以它重启、DevTools 就绪后返回

Usage:
  oryn profile use <名称> [flags]

Flags:
  -h, --help       help for use
      --readonly   以只读副本使用（改动不保存）；Profile 被别的 orb 占用时只能这样用
```
