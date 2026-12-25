#!/usr/bin/env bash
# 重评 #467 的实测。真实 Hindsight 1.3.2 + 真实 omp + 假的模型、嵌入、重排，只用合成数据。
#   secret    还原 #467 后的代码：密钥三条路
#   mutants   反例：去掉网关、去掉中转、两道都去掉
#   forget    S3：还原 #467 后的代码与 0.3.4 各跑一遍
# 环境变量：RK_OUT 结果目录。被测提交是当前目录的 HEAD；0.3.4 取标签。
set -uo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"; root=$PWD; mode=${1:?}
out=${RK_OUT:?}; work=$(mktemp -d); bad=0
trap 'for d in "$work"/*/; do git -C "$root" worktree remove --force "$d" 2>/dev/null; done; rm -rf "$work"' EXIT
venv=$root/build/hindsight-1.3.2
[[ -x $venv/bin/hindsight-api ]] || { uv venv --quiet --python 3.12 "$venv" && uv pip install --quiet --python "$venv/bin/python" "hindsight-api-slim==1.3.2"; } || exit 3
export ORYN_REAL_HINDSIGHT=$venv/bin/hindsight-api
tree() { # 名字 提交 用例文件…
	local n=$1 ref=$2 f; shift 2
	git -C "$root" worktree add --quiet --detach "$work/$n" "$ref" || exit 3
	for f in rc_rig rc_common rk_omp "$@"; do cp "$here/${f}_test.go.txt" "$work/$n/internal/memory/zz_${f}_test.go"; done
}
build() { (cd "$work/$1" && go test -c -o "$work/$1.test" ./internal/memory) || { echo "作废：$1 编译失败"; exit 3; }; }
run() { # 名字 树 用例 期望(pass|fail|any)
	local n=$1 t=$2 re=$3 want=$4 c=0
	mkdir -p "$out/$n"
	(cd "$work/$t/internal/memory" && RK_NAME=$n RC_STATE=$out/$n/state "$work/$t.test" -test.run "^$re\$" -test.v -test.timeout 12m) >"$out/$n/log" 2>&1 || c=$?
	rm -rf "$out/$n/state/pg"
	echo "== $n 退出 $c 期望 $want"; grep -aE 'RKRESULT|没碰到|缺陷|反例不|对照不|Error:|^\s*---|panic' "$out/$n/log" | cut -c1-1500
	if grep -aq '没碰到\|panic' "$out/$n/log"; then echo "$n 作废：没碰到"; bad=1
	elif [[ $want == pass && $c != 0 || $want == fail && $c == 0 ]]; then echo "$n 与期望不符"; bad=1; fi
}
core() { (cd "$work/$1" && scripts/fetch-core.sh x64 >/dev/null) || exit 3; echo "$work/$1/build/core/x64/omp"; }
cut_gateway() { sed -i 's/if raw, err = q\.h\.clean(q\.r\.Context(), raw); err != nil {/if raw, err = raw, nil; err != nil {/' "$1/internal/memory/gateway.go"; }
cut_relay() { sed -i 's/out, err := h\.s\.scrubOutbound(ctx, body)/out, err := body, error(nil)/' "$1/internal/memory/hold.go"; }
case $mode in
secret)
	tree new HEAD rk_secret; build new; export ORYN_REAL_OMP=$(core new)
	RK_EXPECT=clean run secret new TestRKSecrets pass ;;
mutants)
	for m in both gateway relay; do
		tree $m HEAD rk_secret
		[[ $m == relay ]] || { cut_gateway "$work/$m"; git -C "$work/$m" diff --quiet internal/memory/gateway.go && { echo "作废：网关那道没有去掉"; exit 3; }; }
		[[ $m == gateway ]] || { cut_relay "$work/$m"; git -C "$work/$m" diff --quiet internal/memory/hold.go && { echo "作废：中转那道没有去掉"; exit 3; }; }
		build $m
	done
	export ORYN_REAL_OMP=$(core both)
	RK_EXPECT=leak run cut-both both TestRKSecrets pass
	RK_EXPECT=clean run cut-both-as-normal both TestRKSecrets fail
	RK_EXPECT=record run cut-gateway gateway TestRKSecrets any
	RK_EXPECT=record run cut-relay relay TestRKSecrets any ;;
forget)
	tree new HEAD rk_forget; tree old v0.3.4 rk_forget; build new; build old
	export ORYN_REAL_OMP=$(core new); run forget-new new TestRKForget any
	export ORYN_REAL_OMP=$(core old); run forget-034 old TestRKForget any ;;
esac
exit $bad
