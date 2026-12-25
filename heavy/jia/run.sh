#!/usr/bin/env bash
# 复测「甲」（#476）。当前目录是被测提交的干净检出；JIA_OUT 结果目录。
#   run.sh <格子> [正|反]   格子：forget exit forks marks global split owner；反 = 逐处去掉修复，点名的那格必须报「缺陷」
set -uo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"; O=${JIA_OUT:?} S=internal/server cell=$1 kind=${2:-正} bad=0
venv=$PWD/build/hindsight-1.3.2
[[ -x $venv/bin/hindsight-api ]] || { uv venv --quiet --python 3.12 "$venv" && uv pip install --quiet --python "$venv/bin/python" "hindsight-api-slim==1.3.2"; } || exit 3
export ORYN_REAL_HINDSIGHT=$venv/bin/hindsight-api
[[ -x build/core/x64/omp ]] || scripts/fetch-core.sh x64 >/dev/null || exit 3
mkdir -p /tmp/jcore; cp build/core/x64/omp /tmp/jcore/omp; export ORYN_REAL_OMP=/tmp/jcore/omp ORYN_REQUIRE_SANDBOX=1 ORYN_REQUIRE_GIT=1
mkdir -p internal/webui/dist; [[ -f internal/webui/dist/index.html ]] || touch internal/webui/dist/index.html
cp "$here/zz_jia_hook.go.txt" $S/zz_jia_hook.go; cp "$here/zz_jia_rig_test.go.txt" $S/zz_jia_rig_test.go; cp "$here/zz_jia_test.go.txt" $S/zz_jia_test.go
sed -i 's/Family: memRoutes.Family, Gateway: memGateway,/Family: jiaFamily(memRoutes.Family), Gateway: jiaGateway(memGateway),/' $S/server.go
grep -q jiaGateway $S/server.go || { echo "作废：台子没接上"; exit 3; }
declare -A T=([forget]=TestJiaForget [exit]=TestJiaExit [forks]=TestJiaForks [marks]=TestJiaMarks [global]=TestJiaGlobal [split]=TestJiaSplit [owner]=TestJiaOwnerDelete)
go_run() { # 名字 用例正则
	mkdir -p "$O/$1"; JIA_STATE=$O/$1/state go test -count=1 -v -timeout 40m -run "$2" ./$S >"$O/$1/log" 2>&1
	local c=$?; grep -aE 'JRESULT|没碰到|缺陷|作废|^\s*--- |panic:|Error:' "$O/$1/log" | cut -c1-900; return $c
}
if [[ $cell == ui || $cell == card ]]; then
	cp "$here/zz_jia_${cell}_test.go.txt" $S/zz_jia_${cell}_test.go; cp "$here/jia-$cell.ts" web/scripts/
	declare -A U=([ui]=TestJiaUi [card]=TestJiaCard)
	mkdir -p "$O/ui"; export JIA_UI=$O/ui/manifest.json JIA_STATE=$O/ui/state
	go test -count=1 -v -timeout 40m -run "^${U[$cell]}\$" ./$S >"$O/ui/log" 2>&1 & srv=$!
	for _ in $(seq 900); do [[ -f $JIA_UI ]] && break; kill -0 $srv 2>/dev/null || break; sleep 1; done
	if [[ -f $JIA_UI ]]; then (cd web && timeout 700 bun scripts/jia-$cell.ts "$JIA_UI" "$O/ui") || bad=1; else echo "作废：页面服务没起来"; bad=1; fi
	rm -f "$JIA_UI" # 里面有会话令牌
	wait $srv || { echo "== 页面服务端核对不通过"; bad=1; }; grep -aE 'JRESULT|没碰到|缺陷|作废|^\s*--- |panic:|Error:' "$O/ui/log" | cut -c1-500
	((bad)) && echo "== $cell 不通过" || echo "== $cell 通过"
	exit $bad
fi
if [[ $kind == 正 ]]; then
	go_run "$cell" "^${T[$cell]}\$" && echo "== $cell 通过" || { echo "== $cell 不通过"; bad=1; }
	exit $bad
fi
mutant() { # 名字 文件 perl替换 用例正则
	local n=$1 f=$2 x=$3 re=$4
	cp "$f" /tmp/keep; perl -0pi -e "$x" "$f"
	cmp -s "$f" /tmp/keep && { echo "== 反例 $n 作废：没改到代码"; bad=1; return; }
	go_run "反例-$n" "$re"
	if grep -aqE '缺陷：|写入全局记忆失败' "$O/反例-$n/log"; then echo "== 反例 $n 成立"; else echo "== 反例 $n 不成立"; bad=1; fi
	cp /tmp/keep "$f"
}
M=internal/memory DB=internal/store/db/owner_memory.sql.go
gate='s/\} else if forgotten \{/} else if forgotten \&\& false {/'
case $cell in
forget)
	mutant 网关不拒收 $M/gateway.go "$gate" '^TestJiaForget$/^忘掉后接着聊$'
	mutant 删会话不算忘掉 $M/admin.go 's/if isConversation\(row\) \{/if false \&\& isConversation(row) {/' '^TestJiaForget$/^只删会话那条后接着聊$' ;;
exit) mutant 网关不拒收 $M/gateway.go "$gate" '^TestJiaExit$/^忘掉后不再聊' ;;
forks)
	mutant 复制时不抄标记 internal/threads/threads.go 's/if row\.ForkedFromEntryID != nil && row\.ParentThreadID != nil \{ \/\/ 副本/if false \&\& row.ForkedFromEntryID != nil \&\& row.ParentThreadID != nil { \/\/ 副本/' '^TestJiaForks$/^先忘后复制$'
	mutant 忘掉时不管现有副本 $DB 's/ OR t\.image_scope = CAST\(\?\d AS TEXT\)//; s/ON t\.parent_thread_id = f\.id AND/ON 1 = 0 AND t.parent_thread_id = f.id AND/' '^TestJiaForks$/^(先复制后忘|A到B到C，忘A删A|A到B到C，忘A删B)$' ;;
marks)
	mutant 两种标记混用 $DB 's/(SELECT EXISTS \(SELECT 1 FROM owner_memory_exclusions WHERE kind = .thread. AND target_id) = (.forgotten:. \|\| CAST\(\?1 AS TEXT\))/$1 IN (CAST(?1 AS TEXT), $2)/' '^TestJiaMarks$/^只设不进助手记忆$'
	mutant 取消时两种一起撤 $DB "s/(DELETE FROM owner_memory_exclusions WHERE kind = \\?1 AND )target_id = \\?2/\$1replace(target_id, 'forgotten:', '') = replace(?2, 'forgotten:', '')/" '^TestJiaMarks$/取消$'
	mutant 按来源遗忘不设排除 internal/ownermem/sources.go 's/if src\.Kind == string\(apigen\.OwnerMemorySourceThread\) \{/if false \&\& src.Kind == string(apigen.OwnerMemorySourceThread) {/' '^TestJiaMarks$/^按来源遗忘' ;;
global) mutant 出口认不出全局写入 $M/projects.go 's/s\.fromGlobal\(body\) \|\| //' '^TestJiaGlobal$' ;;
split)
	mutant 剩下那半放行 $M/projects.go 's/case !closed && s\.countBatches/case s.countBatches/' '^TestJiaSplit$/^拆成两半'
	mutant 只比正文不核对来源 $M/batch.go 's/marked\(text, it\.Context, "session_id", it\.Metadata\.Session\) && //' '^TestJiaSplit$/^一字不差，开着的项目正在写$'
	mutant 全局在写时一律放行 $M/batch.go 's/found = marked\(text, about\.\(string\), writeMark, k\.\(string\)\)/found = true/' '^TestJiaSplit$/^纯表情，全局正在写$'
	mutant 出口认不出全局写入 $M/projects.go 's/s\.fromGlobal\(body\) \|\| //' '^TestJiaSplit$/^关着项目时，长的' ;;
owner) echo "对照在正向里：正在写时直接删" ;;
esac
exit $bad
