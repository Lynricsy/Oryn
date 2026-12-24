#!/usr/bin/env bash
# run.sh <情形:桌面或触屏>...：v0.3.4 上归档后从页面停机，断开连接再恢复，积压不能放出来
set -euo pipefail
D=$HEAVY/stop034
cleanup() { git checkout -q internal; rm -f internal/server/tmp_*_test.go internal/threads/tmp_probe.go web/scripts/zz-stopui.ts; }
cleanup; trap cleanup EXIT
git apply "$D/hooks.patch"
for f in tmp_stuck_test.go tmp_trace_test.go tmp_stopui_test.go; do cp "$D/$f.txt" internal/server/$f; done
cp "$D/tmp_probe.go.txt" internal/threads/tmp_probe.go
cp "$D/zz-stopui.ts" web/scripts/
export STUCK_OMP=$PWD/build/core/x64/omp STUCK_AT=kick PI_NATIVES_DIR=/tmp/pi-natives
go test -c -o /tmp/stop.test ./internal/server
bad=0
for c in "$@"; do
	act=${c%:*} dev=${c#*:} O=$HEAVY_ROUND_DIR/$act-$dev
	mkdir -p "$O/sig"
	export STUCK_ACT=$act STUCK_STOPUI=$O/sig/s STUCK_ADDR=127.0.0.1:18930
	(cd web && exec timeout 600 bun scripts/zz-stopui.ts "$O/sig/s" "$act" "$dev" "$O") >"$O/page.txt" 2>&1 & P=$!
	r=0; (cd internal/server && /tmp/stop.test -test.run '^TestTmpStuck$' -test.v -test.timeout 9m) >"$O/test.txt" 2>&1 || r=$?
	kill $P 2>/dev/null || true; wait $P 2>/dev/null || true
	echo "######## $act $dev 退出 $r"; [ $r = 0 ] || bad=1
	grep -aE '^R |^--- |Error|_test.go:' "$O/test.txt" | cut -c1-420 || true
	cut -c1-900 "$O/page.txt"; rm -rf "$O/sig"
done
exit $bad
