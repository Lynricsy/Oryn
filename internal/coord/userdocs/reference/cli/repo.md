# oryn repo

关联仓库（orb 内）

在线版（带截图）：https://docs.oryn.best/reference/cli/repo/

## oryn repo

```text
关联仓库（orb 内）

Usage:
  oryn repo [command]

Available Commands:
  add         把主项目的一个关联仓库挂到 ~/workspace/linked/<name>（等克隆结束，至多 5 分钟）
  ls          列出本线程已挂载与可挂载的关联仓库

Flags:
  -h, --help   help for repo

Use "oryn repo [command] --help" for more information about a command.
```

## oryn repo add

```text
把主项目的一个关联仓库挂到 ~/workspace/linked/<name>（等克隆结束，至多 5 分钟）

Usage:
  oryn repo add <name> [flags]

Flags:
  -h, --help   help for add
      --json   以 JSON 输出结果
```

## oryn repo ls

```text
列出本线程已挂载与可挂载的关联仓库

Usage:
  oryn repo ls [flags]

Flags:
  -h, --help   help for ls
      --json   以 JSON 输出结果
```
