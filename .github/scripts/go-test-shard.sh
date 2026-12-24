#!/usr/bin/env bash
# 把一个包的用例拆成几片，只跑其中一片。
#
# 用法：go-test-shard.sh <包> <第几片，从 1 起> <共几片> [go test 的其它参数…]
#
# 用例名单由 `go test -list` 现取，排序后按序号轮流分到各片，新增的用例自动归入某一片。跑之前核对：各片合起来等于全部、
# 没有重复，本片不为空；对不上就失败，不会悄悄漏测。LIST_ONLY=1 时只核对并打印本片的名单。
set -euo pipefail

pkg=$1 index=$2 total=$3
shift 3
if ! [[ $index =~ ^[1-9][0-9]*$ && $total =~ ^[1-9][0-9]*$ ]] || ((index > total)); then
	echo "片号不对：第 $index 片，共 $total 片" >&2
	exit 2
fi

# 先整段取回再筛：编译失败时 go test 的退出码不能被管道吞掉
listed=$(go test -list '^(Test|Example|Fuzz)' "$pkg")
# 名单末尾是一行 `ok <包> <耗时>`；TestMain 不是用例，-list 不会列出
all=$(grep -E '^(Test|Example|Fuzz)' <<<"$listed" | LC_ALL=C sort)

shard() { awk -v i="$1" -v n="$total" 'NR % n == i % n' <<<"$all"; }

union=$(for ((i = 1; i <= total; i++)); do shard "$i"; done | LC_ALL=C sort)
if [[ $union != "$all" || -n $(uniq -d <<<"$union") ]]; then
	echo "$pkg 的 $total 片合起来与全部用例不一致" >&2
	diff <(echo "$all") <(echo "$union") >&2 || true
	exit 1
fi

mine=$(shard "$index")
if [[ -z $mine ]]; then
	echo "$pkg 第 $index/$total 片没有用例" >&2
	exit 1
fi
echo "$pkg 共 $(wc -l <<<"$all") 个用例，第 $index/$total 片跑 $(wc -l <<<"$mine") 个；各片合计与全部一致、无重复"
if [[ -n ${LIST_ONLY:-} ]]; then
	echo "$mine"
	exit 0
fi
go test "$@" -run "^($(paste -sd '|' <<<"$mine"))\$" "$pkg"
