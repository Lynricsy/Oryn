# oryn todo

项目待办（orb 内）

在线版（带截图）：https://docs.oryn.best/reference/cli/todo/

## oryn todo

```text
项目待办（orb 内）

Usage:
  oryn todo [command]

Available Commands:
  add         给本线程所属项目加一条待办
  done        勾选一条已经做完的待办（任何人登记的都可以，可用 --commit 附上提交）
  edit        更正本线程登记的一条待办（只限未完成、还没派给线程的）
  ls          列出本线程所属项目的待办（缺省只列未完成的）
  rm          撤回本线程登记的一条待办（只限未完成、还没派给线程的）

Flags:
  -h, --help   help for todo

Use "oryn todo [command] --help" for more information about a command.
```

## oryn todo add

```text
给本线程所属项目加一条待办

Usage:
  oryn todo add <text> [flags]

Flags:
  -h, --help   help for add
      --json   以 JSON 输出结果
```

## oryn todo done

```text
勾选一条已经做完的待办（任何人登记的都可以，可用 --commit 附上提交）

Usage:
  oryn todo done <id> [flags]

Flags:
      --commit string   证明它已完成的提交（哈希，或当前仓库里的 HEAD、分支名等）
  -h, --help            help for done
      --json            以 JSON 输出结果
```

## oryn todo edit

```text
更正本线程登记的一条待办（只限未完成、还没派给线程的）

Usage:
  oryn todo edit <id> <text> [flags]

Flags:
  -h, --help   help for edit
      --json   以 JSON 输出结果
```

## oryn todo ls

```text
列出本线程所属项目的待办（缺省只列未完成的）

Usage:
  oryn todo ls [flags]

Flags:
      --all    包括已完成的
  -h, --help   help for ls
      --json   以 JSON 输出结果
```

## oryn todo rm

```text
撤回本线程登记的一条待办（只限未完成、还没派给线程的）

Usage:
  oryn todo rm <id> [flags]

Flags:
  -h, --help   help for rm
```
