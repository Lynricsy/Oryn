#!/usr/bin/env bash
# run.sh <stop|nostop|frozen> <desktop|touch>：v0.3.4 上归档后从页面停机，断开连接再恢复，积压不能放出来
set -euo pipefail
D=$HEAVY/stop034
cleanup() { git checkout -q internal; rm -f internal/server/tmp_*_test.go internal/threads/tmp_probe.go web/scripts/zz-stopui.ts; }
cleanup; trap cleanup EXIT
git apply "$D/hooks.patch"
for f in tmp_stuck_test.go tmp_trace_test.go tmp_stopui_test.go; do cp "$D/$f.txt" internal/server/$f; done
cp "$D/tmp_probe.go.txt" internal/threads/tmp_probe.go
cp "$D/zz-stopui.ts" web/scripts/
export STUCK_OMP=$PWD/build/core/x64/omp STUCK_ACT=$1 STUCK_AT=kick STUCK_ADDR=127.0.0.1:18930 STUCK_STOPUI=$HEAVY_ROUND_DIR/sig/s PI_NATIVES_DIR=/tmp/pi-natives
mkdir -p "$HEAVY_ROUND_DIR/sig"
(cd web && timeout 900 bun scripts/zz-stopui.ts "$STUCK_STOPUI" "$1" "$2" "$HEAVY_ROUND_DIR") >"$HEAVY_ROUND_DIR/page.txt" 2>&1 & P=$!
r=0; go test -count=1 -v -timeout 14m -run '^TestTmpStuck$' ./internal/server >"$HEAVY_ROUND_DIR/test.txt" 2>&1 || r=$?
[ $r = 0 ] || kill $P 2>/dev/null || true
wait $P || true
grep -aE '^R |^--- |Error|_test.go:' "$HEAVY_ROUND_DIR/test.txt" | cut -c1-400 || true
cat "$HEAVY_ROUND_DIR/page.txt"; rm -rf "$HEAVY_ROUND_DIR/sig"
exit $r
