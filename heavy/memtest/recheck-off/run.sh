#!/usr/bin/env bash
# 全关（0.4.0 强制暂停记忆外发）的独立复核。不需要任何密钥，只连本机；真实 Hindsight 1.3.2 + 真实 omp + 假下游。
#
# 用法：scripts/recheck-off/run.sh off|agent|negative
#   off       造 0.3.4 现场，再用候选版启动，跑第 1–9 格
#   agent     同样的现场，跑第 10–11 格（真实 omp）
#   negative  反例：候选换成没有这道关的提交，第 1 格必须报外发
# 环境变量：RC_REF 候选提交（缺省 HEAD）、RC_OUT 结果目录（缺省 build/recheck-off）、RC_RUN 第几遍（缺省 1）。
# 依赖：go、uv、jq、curl、Postgres 服务端（initdb、postgres、psql、pg_dump 在 PATH 里）与 pgvector。
#   Ubuntu：apt-get install postgresql-16 postgresql-16-pgvector，再把 /usr/lib/postgresql/16/bin 放进 PATH。
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$here/../.." && pwd)"
mode=${1:?off、agent 或 negative}
old=v0.3.4
ref=${RC_REF:-HEAD} test=TestRCOff want=9
case $mode in
off) ;;
agent) test=TestRCAgent want=2 ;;
negative) # 还没有这道关的最后一个提交：#461 的合并提交
	ref="$(git -C "$root" log -1 --format=%H --grep="^Merge pull request #461 " "$ref")"
	[[ -n $ref ]] || { echo "找不到 #461 的合并提交：检出时要带完整历史"; exit 2; } ;;
*) echo "不认识 $mode"; exit 2 ;;
esac
export RC_RUN=${RC_RUN:-1} RC_COMMIT="$(git -C "$root" rev-parse "$ref")"
out="${RC_OUT:-$root/build/recheck-off}/$mode-$RC_RUN"
[[ ! -e $out ]] || { echo "$out 已存在：每遍用新的 RC_RUN，不覆盖旧结果"; exit 2; }
mkdir -p "$out"
work="$(mktemp -d)"
clean() { for d in old new; do git -C "$root" worktree remove --force "$work/$d" 2>/dev/null || true; done; rm -rf "$work"; }
trap clean EXIT

venv="$root/build/hindsight-1.3.2"
if [[ ! -x $venv/bin/hindsight-api ]]; then
	uv venv --quiet --python 3.12 "$venv"
	uv pip install --quiet --python "$venv/bin/python" "hindsight-api-slim==1.3.2"
fi
export ORYN_REAL_HINDSIGHT="$venv/bin/hindsight-api"

git -C "$root" worktree add --quiet --detach "$work/old" "$old"
git -C "$root" worktree add --quiet --detach "$work/new" "$RC_COMMIT"
for d in old new; do
	for f in rig common; do cp "$here/rc_${f}_test.go.txt" "$work/$d/internal/memory/zz_rc_${f}_test.go"; done
done
cp "$here/rc_seed_test.go.txt" "$work/old/internal/memory/zz_rc_seed_test.go"
cp "$here/rc_off_test.go.txt" "$work/new/internal/memory/zz_rc_off_test.go"
for d in old new; do (cd "$work/$d" && go test -c -o "$work/$d.test" ./internal/memory); done
if [[ $mode == agent ]]; then
	case "$(uname -m)" in aarch64 | arm64) arch=arm64 ;; *) arch=x64 ;; esac
	for d in old new; do (cd "$work/$d" && scripts/fetch-core.sh "$arch"); done
	export RC_OMP_OLD="$work/old/build/core/$arch/omp" RC_OMP_NEW="$work/new/build/core/$arch/omp"
fi

export RC_STATE="$out/state"
code=0
(cd "$work/old/internal/memory" && "$work/old.test" -test.run '^TestRCSeed$' -test.v -test.timeout 8m) >"$out/seed.log" 2>&1 || code=$?
if [[ $code != 0 ]]; then
	echo "作废：造 0.3.4 现场失败，见 $out/seed.log" | tee "$out/verdict.txt"
	exit 3
fi
(cd "$work/new/internal/memory" && "$work/new.test" -test.run "^$test\$" -test.v -test.timeout 14m) >"$out/check.log" 2>&1 || true
code=0
"$here/judge.sh" "$RC_STATE/results.jsonl" "$want" "$([[ $mode == negative ]] && echo negative)" | tee "$out/verdict.txt" || code=${PIPESTATUS[0]}
rm -rf "$RC_STATE/pg" # 库已导出成 hindsight.sql
exit "$code"
