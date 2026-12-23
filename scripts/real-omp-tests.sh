#!/usr/bin/env bash
# 跑全部要用真实 omp 的 Go 用例。CI 没有真实 omp，这些用例在那里全部跳过，CI 通过不代表它们通过。
# 用例按名字里的 RealOmp 找出来（core/coretest 会让没这样命名的用例失败）；有一项失败、跳过或没跑到，本脚本就以非零退出。
#
# 用法：scripts/real-omp-tests.sh [--list] [omp]
#   --list  只列出用例
#   omp     被测的 omp，缺省是 scripts/fetch-core.sh 取回的 build/core/<arch>/omp；给出时不要求它是 core/source.json 钉住的那个
# 依赖：go、jq、sha256sum。日志写到 build/real-omp-tests.log。
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
list_only=
[[ "${1:-}" == --list ]] && { list_only=1; shift; }

mod="$(go list -m)"
pkgs="$(go list -f '{{.ImportPath}} {{.TestImports}} {{.XTestImports}}' ./... | awk -v dep="$mod/core/coretest" '{ for (i = 2; i <= NF; i++) { gsub(/[][]/, "", $i); if ($i == dep) { print $1; next } } }')"
# shellcheck disable=SC2086
want="$(go test -list RealOmp $pkgs | awk '/^Test/ { names[++n] = $1; next } $1 == "ok" { for (i = 1; i <= n; i++) print $2, names[i]; n = 0 }')"
[[ -n "$want" ]] || { echo "一个用例都没找到" >&2; exit 1; }
if [[ -n "$list_only" ]]; then
	echo "$want"
	exit
fi

case "$(uname -m)" in aarch64 | arm64) arch=arm64 ;; *) arch=x64 ;; esac
omp="$(realpath -e "${1:-build/core/$arch/omp}")"
overlay=()
if [[ -n "${1:-}" ]]; then
	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT
	jq --arg k "linux-$arch" --arg h "$(sha256sum "$omp" | cut -d' ' -f1)" '.sha256[$k] = $h' core/source.json >"$tmp/source.json"
	jq -n --arg from "$PWD/core/source.json" --arg to "$tmp/source.json" '{Replace: {($from): $to}}' >"$tmp/overlay.json"
	overlay=(-overlay "$tmp/overlay.json")
fi

log=build/real-omp-tests.log
mkdir -p build
echo "omp：$omp（$("$omp" --version)）"
status=0
# shellcheck disable=SC2046,SC2086
# 在 orb 里跑时，orb 自己的身份变量会让用例连到真的控制面
env $(compgen -e | grep -E '^(ORYN|HINDSIGHT|GH)_' | sed 's/^/-u /') ORYN_REAL_OMP="$omp" \
	go test "${overlay[@]}" -count=1 -p 1 -timeout 45m -v -run RealOmp $pkgs >"$log" 2>&1 || status=$?

while read -r pkg name; do
	got="$(awk -v pkg="$pkg" -v name="$name" '
		$1 == "---" && $3 == name && match($0, /^--- (PASS|FAIL|SKIP)/) { r = $2 }
		($1 == "ok" || $1 == "FAIL") && $2 == pkg { print r; found = 1; exit }
		($1 == "ok" || $1 == "FAIL") && NF > 1 { r = "" }
	' "$log")"
	echo "${got:-没跑到} $pkg $name"
	[[ "$got" == PASS: ]] || status=1
done <<<"$want"
((status == 0)) || echo "有用例没有通过，日志见 $log" >&2
exit "$status"
