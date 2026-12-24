#!/usr/bin/env bash
# 用法：RV_N=10 [RV_KIND=助手] stage2.sh <用例名正则> <标签>；在 ~/rv-wt 上用 overlay 跑，不改工作树，可并行；日志留在本目录
cd ~/rv-wt || exit 1
B=~/orb-backup/rv-redact; T=${2:-x}; O=/tmp/rv-ov-$T; rm -rf $O; mkdir -p $O
python3 $B/overlay.py $O || exit 1
python3 - "$O" <<"P" || exit 1
import json,sys,os
o=sys.argv[1]+"/o.json"; d=json.load(open(o)); d["Replace"][os.path.abspath("internal/server/rv_env_test.go")]=os.path.expanduser("~/orb-backup/rv-redact/env_test.go.txt");  d["Replace"][os.path.abspath("internal/server/rv_env2_test.go")]=os.path.expanduser("~/orb-backup/rv-redact/env2_test.go.txt"); d["Replace"][os.path.abspath("internal/server/rv_fork_src_test.go")]=os.path.expanduser("~/orb-backup/rv-redact/fork_src_test.go.txt"); d["Replace"][os.path.abspath("internal/server/rv_rounds_test.go")]=os.path.expanduser("~/orb-backup/rv-redact/rounds.go.txt"); json.dump(d,open(o,"w"))
P
L=${RV_REC:-$B}/s2-$(git rev-parse --short=8 HEAD)-$T.log
env $(compgen -e | grep -E '^(ORYN|HINDSIGHT|GH)_' | sed 's/^/-u /') ORYN_REAL_OMP="$PWD/build/core/x64/omp" ORYN_REQUIRE_SANDBOX=1 PI_NATIVES_DIR=$HOME/rv-natives RV_REC=${RV_REC:-$B} RV_SHA=$(git rev-parse --short=8 HEAD) RV_OUT=$B RV_TAP=$O/tap.log \
	go test -overlay $O/o.json ./internal/server/ -run "$1" -count=1 -v -timeout 100m 2>&1 | tee "$L" | grep --line-buffered -E "RV-SUM (失败|作废|已让出)|^ *--- FAIL|Error:"
echo "agent 流 $(grep -c ' 开流 ' $O/tap.log 2>/dev/null)；卡住 $(grep -c RV-STUCK $L)；agent 退出 $(grep -c 'agent 退出' $L)；锁冲突 $(grep -c 'database is locked' $L)"
grep -E 'RV-STUCK|RV-SUM|丢失或变了|退回得不完整|原样提交失败|仍不能提交|反证没有生效|原样核对不一致|当场拒绝|换过路径仍不一致|不是恰好一份|顺序乱了|的图不对|附件没有|附件文件|历史不对|草稿变了|对话记录少了|Error:|第 [0-9]+ 遍|收尾：|被拒绝的|没有应答|^ *--- |^(ok|FAIL|panic)|undefined|\.go:[0-9]+:[0-9]+:' "$L" | cut -c1-330 | head -${RV_LINES:-60}
