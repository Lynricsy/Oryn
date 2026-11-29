# oryn design

设计画布（orb 内）

在线版（带截图）：https://docs.oryn.best/reference/cli/design/

## 说明

### 运行位置

只在执行环境（orb）内可用：经 orbd 控制口，以当前线程（环境变量 `ORYN_THREAD_ID`）的名义执行。在其它位置调用报调用错误。

### 退出码

0 成功；1 错误；2 调用错误（不在环境内、缺少 artifact id 等）。

### 相关指南

- [设计画布与多版方案](skill://oryn-docs/guide/artifacts/design-canvas.md)
- [部署第一个应用](skill://oryn-docs/guide/boxes/deploy-app.md)

## oryn design

```text
设计画布（orb 内）

Usage:
  oryn design [command]

Available Commands:
  eject       把设计画布导出为可部署到 box 的独立工程

Flags:
  -h, --help   help for design

Use "oryn design [command] --help" for more information about a command.
```

## oryn design eject

```text
把设计画布导出为可部署到 box 的独立工程

Usage:
  oryn design eject <artifact-id> [flags]

Flags:
  -h, --help          help for eject
      --json          以 JSON 输出结果
      --to string     导出目标目录（空目录或尚不存在）
      --version int   导出指定版本（默认最新）
```
