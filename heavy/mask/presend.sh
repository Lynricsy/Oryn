#!/usr/bin/env bash
# ui.sh <工作树> <标签> <轮数> [桌面|触屏] [类型]；QUI_HOW 过滤情形，QUI_ENV 设 omp 环境（缺省开着转码）
W=$1; L=$2; shift 2; B=~/orb-backup/rv-redact; cd $W || exit 1
rm -rf /tmp/qui; mkdir -p /tmp/qui
cleanup() { touch /tmp/qui/stop; wait; rm -f $W/web/scripts/qui.tmp.ts $W/web/scripts/rv-gate.tmp.ts; }; trap cleanup EXIT
echo "{\"Replace\":{\"$W/internal/server/qui_test.go\":\"$B/presend_test.go.txt\",\"$W/internal/server/rv_compat_test.go\":\"$B/compat.go.txt\"}}" > /tmp/qui/o.json
cp $B/${QUI_TS:-presend}.ts.txt web/scripts/qui.tmp.ts
cp $B/gate.ts.txt web/scripts/rv-gate.tmp.ts; export RV_SHA=$(git rev-parse --short=8 HEAD)
env $(compgen -e | grep -E '^(ORYN|HINDSIGHT|GH)_' | sed 's/^/-u /') NO_PROXY= no_proxy= ORYN_REAL_OMP="$(readlink -f $W/build/core/x64/omp)" ORYN_REQUIRE_SANDBOX=1 PI_NATIVES_DIR=${PI_NATIVES_DIR:-$HOME/rv-natives} \
 go test -overlay /tmp/qui/o.json ./internal/server/ -run '^TestRvUIMainRealOmp$' -count=1 -v -timeout 170m >${RV_REC:-$B}/go-$L.log 2>&1 &
for _ in $(seq 900); do [ -f /tmp/qui/m.json ] && break; kill -0 $! 2>/dev/null || break; sleep 0.2; done
[ -f /tmp/qui/m.json ] || { grep -v 迁移 ${RV_REC:-$B}/go-$L.log | tail -20 | cut -c1-300; exit 1; }
(cd web && timeout 9000 bun scripts/qui.tmp.ts "$@") 2>&1 | tee $B/ui-$L.log
mkdir -p $B/shots-$L && cp /tmp/qui/*.png $B/shots-$L/ 2>/dev/null
cp /tmp/qui/LEAK-* $B/ 2>/dev/null; true
