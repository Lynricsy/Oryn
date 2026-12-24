#!/usr/bin/env bash
# ui_entry.sh <轮数> [桌面|触屏] [类型]：网页先构建进 internal/webui/dist；用 overlay，不改 Go 工作树
cd ~/rv-wt || exit 1
B=~/orb-backup/rv-redact; rm -rf /tmp/rv-ui3; mkdir -p /tmp/rv-ui3
cleanup() { touch /tmp/rv-ui3/stop; wait; rm -f web/scripts/rv-entry.tmp.ts web/scripts/rv-gate.tmp.ts; }
trap cleanup EXIT
echo "{\"Replace\":{\"$PWD/internal/server/rv_ui_entry_test.go\":\"$B/ui_entry_test.go.txt\",\"$PWD/internal/server/rv_compat_test.go\":\"$B/compat.go.txt\"}}" > /tmp/rv-ui3/o.json
cp $B/ui_entry.ts.txt web/scripts/rv-entry.tmp.ts
cp $B/gate.ts.txt web/scripts/rv-gate.tmp.ts; export RV_SHA=$(git rev-parse --short=8 HEAD)
env $(compgen -e | grep -E '^(ORYN|HINDSIGHT|GH)_' | sed 's/^/-u /') NO_PROXY= no_proxy= ORYN_REAL_OMP="$PWD/build/core/x64/omp" ORYN_REQUIRE_SANDBOX=1 PI_NATIVES_DIR=$HOME/rv-natives \
	go test -overlay /tmp/rv-ui3/o.json ./internal/server/ -run '^TestRvUIEntryRealOmp$' -count=1 -v -timeout 90m >$B/ui-entry-go.log 2>&1 &
for _ in $(seq 600); do [ -f /tmp/rv-ui3/m.json ] && break; kill -0 $! 2>/dev/null || break; sleep 0.2; done
[ -f /tmp/rv-ui3/m.json ] || { grep -vE '数据库迁移' $B/ui-entry-go.log | tail -20 | cut -c1-300; exit 1; }
(cd web && timeout 4000 bun scripts/rv-entry.tmp.ts "$1" "${2:--}" "${3:--}" $4) 2>&1 | tee -a $B/ui-entry-$(git rev-parse --short=8 HEAD).log
mkdir -p $B/shots && cp /tmp/rv-ui3/*.png $B/shots/ 2>/dev/null
